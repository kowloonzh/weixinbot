package ctl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServeAndSendRoundTrip(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "ctl.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	got := make(chan string, 1)
	go func() {
		_ = Serve(ctx, sock, func(_ context.Context, req Request) Response {
			if req.Cmd != "send" {
				return Response{OK: false, Error: "unknown"}
			}
			got <- req.Text
			return Response{OK: true}
		})
	}()

	// 等服务把 socket 建起来
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("socket 没建起来")
		}
		time.Sleep(20 * time.Millisecond)
	}

	resp, err := Send(sock, Request{Cmd: "send", Text: "你好"}, 3*time.Second)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if !resp.OK {
		t.Fatalf("响应不 OK: %+v", resp)
	}
	select {
	case text := <-got:
		if text != "你好" {
			t.Fatalf("服务收到的文本 = %q", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("服务没收到请求")
	}
}

func TestSendWithoutServer(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "nope.sock")
	_, err := Send(sock, Request{Cmd: "status"}, 300*time.Millisecond)
	if err == nil {
		t.Fatal("没有服务时应当报错")
	}
	if !strings.Contains(err.Error(), "bot 没在运行") {
		t.Fatalf("错误信息不够明确: %v", err)
	}
}
