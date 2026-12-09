// Command weixinbot 是微信 ↔ herdr agent 的网关。
//
// 它长轮询微信机器人通道，把私聊消息注入 herdr 里常驻的 agent pane；
// agent 通过 weixinbot-ctl send 回消息。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"weixinbot/internal/bot"
	"weixinbot/internal/config"
	"weixinbot/internal/wechat"
)

func main() {
	// 子命令：login
	if len(os.Args) > 1 && os.Args[1] == "login" {
		runLogin(os.Args[2:])
		return
	}

	var (
		checkOnly = flag.Bool("check", false, "只检查配置和微信通道连通性，然后退出")
		showHelp  = flag.Bool("help", false, "显示帮助")
	)
	flag.Parse()

	if *showHelp {
		usage()
		return
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "配置错误:", err)
		profile := os.Getenv("WEIXINBOT_PROFILE")
		if profile == "" {
			profile = "default"
		}
		fmt.Fprintf(os.Stderr, "提示：把配置写到 ~/.config/weixinbot/%s.env（模板见 deploy/env.example）\n", profile)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *checkOnly {
		check(ctx, cfg)
		return
	}

	b, err := bot.New(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "启动失败:", err)
		os.Exit(1)
	}
	if err := b.Run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "运行出错:", err)
		os.Exit(1)
	}
}

// check 做一次轻量自检：配置是否齐全、通道是否可达（只发一个短超时的 getupdates）。
func check(ctx context.Context, cfg *config.Config) {
	fmt.Printf("账号通道: %s\n", cfg.BaseURL)
	if cfg.ManagerPane != "" {
		fmt.Printf("agent:    指定 pane %s\n", cfg.ManagerPane)
	} else {
		fmt.Printf("agent:    自动（标签 %s，命令 %s）\n", cfg.PaneLabel, cfg.AgentCmd)
	}
	fmt.Printf("状态目录: %s\n", cfg.StateDir)

	// getupdates 是长轮询：没有新消息时服务端会一直挂着连接。
	// 所以「我们自己的超时」恰恰说明连上了；只有 DNS/连接失败才算不可达。
	c := wechat.New(cfg.BaseURL, cfg.Token)
	probeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	_, err := c.GetUpdates(probeCtx, "", 5*time.Second)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		fmt.Println("微信通道: ✗ 不可达 —", err)
		os.Exit(1)
	}
	fmt.Println("微信通道: ✓ 可达（长轮询已建立）")
}

// runLogin 扫码登录并把凭据写进 account.json。
func runLogin(args []string) {
	fs := flag.NewFlagSet("login", flag.ExitOnError)
	baseURL := fs.String("base-url", wechat.DefaultBaseURL, "通道入口")
	out := fs.String("out", config.DefaultAccountFile(), "凭据保存路径")
	timeout := fs.Duration("timeout", 8*time.Minute, "等待扫码的超时")
	_ = fs.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fmt.Println("正在获取微信登录二维码…")
	qr, err := wechat.FetchLoginQRCode(ctx, *baseURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, "获取二维码失败:", err)
		os.Exit(1)
	}

	fmt.Println()
	fmt.Println("用微信扫码，或直接打开下面的链接并在手机上确认：")
	fmt.Println()
	fmt.Println("  " + qr.Content)
	fmt.Println()
	fmt.Println("等待扫码…（Ctrl-C 取消）")

	deadline := time.Now().Add(*timeout)
	last := ""
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			fmt.Println()
			fmt.Println("已取消")
			os.Exit(1)
		}
		st, err := wechat.PollLoginStatus(ctx, *baseURL, qr.Qrcode)
		if err != nil {
			fmt.Fprintln(os.Stderr, "查询扫码状态失败:", err)
			time.Sleep(2 * time.Second)
			continue
		}
		switch st.Status {
		case "scaned":
			if last != "scaned" {
				fmt.Println()
				fmt.Println("已扫码，请在手机上点确认…")
				last = "scaned"
			}
		case "expired":
			fmt.Fprintln(os.Stderr, "二维码已过期，请重新执行 weixinbot login")
			os.Exit(1)
		case "confirmed":
			if st.BotToken == "" || st.BotID == "" {
				fmt.Fprintln(os.Stderr, "登录成功但服务端没返回凭据")
				os.Exit(1)
			}
			base := st.BaseURL
			if base == "" {
				base = *baseURL
			}
			acct := &wechat.Account{
				BaseURL:   base,
				Token:     st.BotToken,
				AccountID: st.BotID,
				UserID:    st.UserID,
			}
			if err := wechat.SaveAccount(*out, acct); err != nil {
				fmt.Fprintln(os.Stderr, "保存凭据失败:", err)
				os.Exit(1)
			}
			fmt.Println()
			fmt.Println("✅ 登录成功")
			fmt.Printf("  账号:   %s\n", acct.AccountID)
			fmt.Printf("  userId: %s\n", acct.UserID)
			fmt.Printf("  凭据:   %s\n", *out)
			return
		}
		time.Sleep(time.Second)
	}
	fmt.Fprintln(os.Stderr, "等待超时，请重新执行 weixinbot login")
	os.Exit(1)
}

func usage() {
	fmt.Print(`weixinbot — 微信私聊 ↔ herdr agent 网关

用法:
  weixinbot            启动网关（常驻）
  weixinbot login      扫码登录微信机器人，保存凭据
  weixinbot --check    只检查配置与微信通道连通性

配置（环境变量，见 deploy/env.example）:
  WEIXINBOT_ACCOUNT_FILE   微信凭据 JSON（默认 ~/.config/weixinbot/account.json）
  WEIXINBOT_MANAGER_PANE   直接指定 herdr pane_id（可选；不填则自动建 tab）
  WEIXINBOT_PANE_LABEL     自动模式的 tab 标签（默认 wx-<微信账号>）
  WEIXINBOT_AGENT_CMD      自动新建 pane 时启动的命令（默认 codex）
  WEIXINBOT_AGENT_CWD      自动新建 pane 的工作目录（默认 ~/workspace/weixin）
  WEIXINBOT_PEER           主动发消息的默认对象（默认发给最后一个联系人）
  WEIXINBOT_SESSION        herdr session 名（可选）
  WEIXINBOT_QUIET_MS       判定 agent 空闲的画面静止时长（默认 3000）
  WEIXINBOT_POLL_TIMEOUT_MS 长轮询超时（默认 35000）
  WEIXINBOT_STATE_DIR      状态目录（默认 ~/.local/state/weixinbot）
  WEIXINBOT_LOG_KEEP_HOURS 日志保留小时数（默认 72）
`)
}
