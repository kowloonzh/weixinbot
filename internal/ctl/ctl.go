// Package ctl 提供 agent → bot 的控制通道：Unix socket 上收发一行 JSON。
//
// 典型用法是 agent 在 pane 里执行：
//
//	weixinbot-ctl send "查完了，结果是……"
//
// bot 收到后通过微信通道发给最后的联系人。
package ctl

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Request 是 ctl 请求。
type Request struct {
	Cmd  string `json:"cmd"`            // send | status
	Text string `json:"text,omitempty"` // send 的正文
	// To 是收件人 user id。留空 = 最后一个联系人（或配置的默认接收人）。
	// 主动推送（对方还没说过话）时用它指定。
	To string `json:"to,omitempty"`
}

// Response 是 ctl 响应。
type Response struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	Data  string `json:"data,omitempty"`
}

// Handler 处理一条请求。
type Handler func(ctx context.Context, req Request) Response

// Serve 在 sock 上监听请求，阻塞直到 ctx 取消。sock 已存在会先删掉（上一次残留）。
func Serve(ctx context.Context, sock string, h Handler) error {
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		return err
	}
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return fmt.Errorf("监听 %s 失败: %w", sock, err)
	}
	defer func() {
		_ = ln.Close()
		_ = os.Remove(sock)
	}()
	_ = os.Chmod(sock, 0o600)

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go handleConn(ctx, conn, h)
	}
}

func handleConn(ctx context.Context, conn net.Conn, h Handler) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))

	var req Request
	if err := json.NewDecoder(bufio.NewReader(conn)).Decode(&req); err != nil {
		_ = json.NewEncoder(conn).Encode(Response{OK: false, Error: "解析请求失败: " + err.Error()})
		return
	}
	resp := h(ctx, req)
	_ = json.NewEncoder(conn).Encode(resp)
}

// Send 是客户端调用：连 sock，发一条请求，读回响应。
func Send(sock string, req Request, timeout time.Duration) (Response, error) {
	conn, err := net.DialTimeout("unix", sock, timeout)
	if err != nil {
		return Response{}, fmt.Errorf("连接 %s 失败（bot 没在运行？）: %w", sock, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return Response{}, err
	}
	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return Response{}, fmt.Errorf("读取响应失败: %w", err)
	}
	return resp, nil
}
