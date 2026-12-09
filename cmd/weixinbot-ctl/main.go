// Command weixinbot-ctl 是给 agent 用的控制命令：把消息发回微信。
//
// 例：
//
//	weixinbot-ctl send "查完了：结果是……"
//	weixinbot-ctl status
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"weixinbot/internal/ctl"
)

func main() {
	var (
		profile = flag.String("profile", envOr("WEIXINBOT_PROFILE", "default"), "实例名（多实例时用）")
		sock    = flag.String("sock", "", "bot 的 ctl socket 路径（默认按 profile 推导）")
		timeout = flag.Duration("timeout", 20*time.Second, "请求超时")
		to      = flag.String("to", "", "收件人 user id（默认：配置的私聊对象 / 最后一个联系人）")
	)
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, `weixinbot-ctl — 把消息发回微信

用法:
  weixinbot-ctl send "要发送的文字"          # 发给配置的私聊对象
  weixinbot-ctl send -to <user_id> "..."    # 主动发给指定的人
  weixinbot-ctl status                      # 查看 agent 状态和队列长度
  weixinbot-ctl bootstrap                   # 重新把规则文件交代给 agent
  weixinbot-ctl -profile work send "..."    # 多实例：指定操作哪个 profile

旗标:
`)
		flag.PrintDefaults()
	}
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
		os.Exit(2)
	}

	var req ctl.Request
	switch args[0] {
	case "send":
		text := ""
		if len(args) > 1 {
			text = joinArgs(args[1:])
		}
		if text == "" {
			fmt.Fprintln(os.Stderr, "send 需要一个参数：要发送的文字（建议加引号）")
			os.Exit(2)
		}
		req = ctl.Request{Cmd: "send", Text: text, To: *to}
	case "status":
		req = ctl.Request{Cmd: "status"}
	case "bootstrap":
		req = ctl.Request{Cmd: "bootstrap"}
	default:
		fmt.Fprintf(os.Stderr, "未知命令: %s\n", args[0])
		os.Exit(2)
	}

	target := *sock
	if target == "" {
		target = defaultSock(*profile)
	}
	resp, err := ctl.Send(target, req, *timeout)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if !resp.OK {
		fmt.Fprintln(os.Stderr, "失败:", resp.Error)
		os.Exit(1)
	}
	if resp.Data != "" {
		fmt.Println(resp.Data)
	} else {
		fmt.Println("ok")
	}
}

// defaultSock 与 internal/config 的推导保持一致：默认实例用旧路径，其余加 profile 子目录。
func defaultSock(profile string) string {
	if v := os.Getenv("WEIXINBOT_CTL_SOCK"); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	dir := filepath.Join(home, ".local", "state", "weixinbot")
	if profile != "" && profile != "default" {
		dir = filepath.Join(dir, profile)
	}
	return filepath.Join(dir, "ctl.sock")
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func joinArgs(args []string) string {
	out := ""
	for i, a := range args {
		if i > 0 {
			out += " "
		}
		out += a
	}
	return out
}
