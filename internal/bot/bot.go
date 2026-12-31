// Package bot 把微信消息排队送进 herdr 里常驻的 agent，并把 agent 的回话发回微信。
//
// 职责边界：
//   - bot 只判断「什么时候、把什么文字」注入 agent；
//   - agent 需要主动说话时调用 weixinbot-ctl send，请求经 Unix socket 回到 bot。
package bot

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"weixinbot/internal/config"
	"weixinbot/internal/ctl"
	"weixinbot/internal/manager"
	"weixinbot/internal/retain"
	"weixinbot/internal/store"
	"weixinbot/internal/wechat"
)

const (
	queueSize = 64
	// seenTTL 是跨重启去重的保留窗口：比通道的正常重放窗口长即可。
	seenTTL           = 30 * time.Minute
	injectDeadline    = 10 * time.Minute
	readyPollEvery    = 2 * time.Second
	agentReadyTimeout = 90 * time.Second
)

type agentManager interface {
	Target() string
	SetTarget(target string)
	Status(ctx context.Context) (string, error)
	Ready(ctx context.Context) (bool, error)
	Inject(ctx context.Context, text string) error
	FindPaneByTabLabel(ctx context.Context, label string) (manager.Pane, bool, error)
	CreateTab(ctx context.Context, cwd, label string) (string, error)
	RunInPane(ctx context.Context, paneID, command string) error
	WaitAgentReady(ctx context.Context, paneID string, timeout time.Duration) error
}

var _ agentManager = (*manager.Herdr)(nil)

type job struct {
	text     string
	senderID string
}

// Bot 是网关主体。
type Bot struct {
	cfg     *config.Config
	wx      *wechat.Client
	mgr     agentManager
	st      *store.Store
	log     *log.Logger
	logFile *retain.File
	q       chan job

	injectDeadline    time.Duration
	readyPollEvery    time.Duration
	agentReadyTimeout time.Duration

	// 「正在输入」指示的缓存与状态
	typingMu      sync.Mutex
	typingTickets map[string]typingEntry
	typingActive  map[string]bool
}

type typingEntry struct {
	ticket string
	at     time.Time
}

// New 组装 Bot。
func New(cfg *config.Config) (*Bot, error) {
	st, err := store.Open(cfg.StateDir, "state.json")
	if err != nil {
		return nil, fmt.Errorf("打开状态文件失败: %w", err)
	}
	logger, logFile, err := newLogger(cfg.LogFile)
	if err != nil {
		return nil, err
	}
	return &Bot{
		cfg:               cfg,
		wx:                wechat.New(cfg.BaseURL, cfg.Token),
		mgr:               manager.New(cfg.ManagerPane, cfg.Session),
		st:                st,
		log:               logger,
		q:                 make(chan job, queueSize),
		logFile:           logFile,
		injectDeadline:    injectDeadline,
		readyPollEvery:    readyPollEvery,
		agentReadyTimeout: agentReadyTimeout,
		typingTickets:     map[string]typingEntry{},
		typingActive:      map[string]bool{},
	}, nil
}

// newLogger 返回日志器和（可选的）可裁剪文件，后者由 Run 启动裁剪协程。
func newLogger(path string) (*log.Logger, *retain.File, error) {
	if path == "" {
		return log.New(os.Stderr, "", log.LstdFlags), nil, nil
	}
	f, err := retain.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("打开日志文件失败: %w", err)
	}
	return log.New(f, "", log.LstdFlags), f, nil
}

// Run 阻塞运行：ctl 服务 + 注入 worker + 长轮询。
func (b *Bot) Run(ctx context.Context) error {
	b.log.Printf("启动：profile=%s base=%s（单聊模式）", b.cfg.Profile, b.cfg.BaseURL)

	// 目标 pane：显式指定就用；否则按账号派生标签，找已有 tab，找不到就新建并拉起 agent。
	if err := b.ensureTarget(ctx); err != nil {
		return err
	}
	if st, err := b.mgr.Status(ctx); err != nil {
		b.log.Printf("警告：读取 agent 状态失败：%v", err)
	} else {
		b.log.Printf("目标 agent %s 当前状态：%s", b.mgr.Target(), st)
	}

	// 每次启动都把规则交代一遍：agent 会话可能是复用的，上次不一定读过规则。
	// 否则它只会把结果打在终端里，微信那边永远收不到回复。
	b.injectRules(ctx)

	go func() {
		if err := ctl.Serve(ctx, b.cfg.CtlSock, b.handleCtl); err != nil && ctx.Err() == nil {
			b.log.Printf("ctl 服务退出：%v", err)
		}
	}()
	go b.worker(ctx)
	if b.logFile != nil && b.cfg.LogKeep > 0 {
		// 启动时先裁一次，之后每小时一次
		if err := b.logFile.Trim(b.cfg.LogKeep, time.Now()); err != nil {
			b.log.Printf("启动时裁剪日志失败：%v", err)
		}
		go b.logFile.TrimLoop(ctx.Done(), b.cfg.LogKeep, time.Hour, func(err error) {
			b.log.Printf("%v", err)
		})
	}
	return b.pollLoop(ctx)
}

// ensureTarget 决定把消息注入哪个 pane：
//  1. 配了 WEIXINBOT_MANAGER_PANE：直接用，不建；
//  2. 否则按 tab 标签（默认由微信账号派生，如 wx-123ceecc9975）找已有 tab：
//     有 agent 就复用，有 tab 没 agent 就在里面起 agent；
//  3. 都没有就新建 tab 并起 agent。
func (b *Bot) ensureTarget(ctx context.Context) error {
	if b.cfg.ManagerPane != "" {
		b.mgr.SetTarget(b.cfg.ManagerPane)
		b.log.Printf("使用指定 pane：%s", b.mgr.Target())
		return nil
	}
	label := b.cfg.PaneLabel
	b.log.Printf("按标签查找 agent pane：%s", label)

	pane, found, err := b.mgr.FindPaneByTabLabel(ctx, label)
	if err != nil {
		return fmt.Errorf("查找已有 pane 失败: %w", err)
	}
	if found && pane.Agent != "" {
		b.mgr.SetTarget(pane.PaneID)
		b.log.Printf("复用已有 pane %s（agent=%s），不新建 tab", pane.PaneID, pane.Agent)
		return nil
	}

	if !found {
		paneID, err := b.mgr.CreateTab(ctx, b.cfg.AgentCwd, label)
		if err != nil {
			return fmt.Errorf("新建 herdr tab 失败: %w", err)
		}
		b.log.Printf("已新建 tab「%s」，根 pane %s", label, paneID)
		pane = manager.Pane{PaneID: paneID}
	} else {
		b.log.Printf("标签为「%s」的 tab 已存在但没有 agent，复用 pane %s", label, pane.PaneID)
	}

	b.mgr.SetTarget(pane.PaneID)
	b.log.Printf("在 pane %s 里启动 agent：%s（cwd=%s）", pane.PaneID, b.cfg.AgentCmd, b.cfg.AgentCwd)
	if err := b.mgr.RunInPane(ctx, pane.PaneID, b.cfg.AgentCmd); err != nil {
		return fmt.Errorf("启动 agent 失败: %w", err)
	}
	timeout := b.agentReadyTimeout
	if timeout <= 0 {
		timeout = agentReadyTimeout
	}
	if err := b.mgr.WaitAgentReady(ctx, pane.PaneID, timeout); err != nil {
		return fmt.Errorf("agent 没能就绪: %w", err)
	}
	b.log.Printf("agent 已就绪")
	return nil
}

// recoverTarget 在自动模式下发现目标 agent/pane 不存在时重新定位或拉起，并重新交代规则。
func (b *Bot) recoverTarget(ctx context.Context) error {
	b.log.Printf("检测到目标 agent（%s）不存在，尝试自动重新拉起…", b.mgr.Target())
	if err := b.ensureTarget(ctx); err != nil {
		return err
	}
	b.injectRules(ctx)
	return nil
}

// injectRules 把规则文件交代给 agent —— 新建 pane 时只需要做一次，
// 否则 agent 不知道该用 weixinbot-ctl 回话（终端里打字对方看不到）。
func (b *Bot) injectRules(ctx context.Context) {
	if b.cfg.RulesFile == "" {
		return
	}
	if _, err := os.Stat(b.cfg.RulesFile); err != nil {
		b.log.Printf("规则文件不可用（%s）：%v", b.cfg.RulesFile, err)
		return
	}
	msg := fmt.Sprintf(
		"请先阅读规则文件 %s 并严格遵守。要点：用户的消息会以 %q 开头注入给你；"+
			"你的回复必须用 `weixinbot-ctl send \"...\"` 发到微信，终端里直接打印的文字对方看不到。"+
			"读完后回复一句「已了解规则」即可，不要做别的。",
		b.cfg.RulesFile, b.cfg.MessagePrefix)
	if err := b.mgr.Inject(ctx, msg); err != nil {
		b.log.Printf("注入规则失败：%v", err)
		return
	}
	b.log.Printf("已把规则文件交代给 agent：%s", b.cfg.RulesFile)
}

// pollLoop 长轮询微信通道。errcode -14 表示 sync session 过期，重置游标重连。
func (b *Bot) pollLoop(ctx context.Context) error {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return nil
		}
		buf := b.st.SyncBuf()
		resp, err := b.wx.GetUpdates(ctx, buf, b.cfg.PollTimeout)
		if err != nil {
			if resp != nil && resp.Errcode == wechat.SyncSessionTimeout {
				b.log.Printf("sync session 过期，重置游标重连")
				_ = b.st.SetSyncBuf("")
				continue
			}
			b.log.Printf("getupdates 失败：%v（%s 后重试）", err, backoff)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		if resp.UpdBuf != "" {
			if err := b.st.SetSyncBuf(resp.UpdBuf); err != nil {
				b.log.Printf("保存游标失败：%v", err)
			}
		}
		for i := range resp.Msgs {
			b.handleMessage(ctx, &resp.Msgs[i])
		}
	}
}

func (b *Bot) handleMessage(ctx context.Context, msg *wechat.Message) {
	if msg.MessageType != wechat.MsgTypeUser {
		return // 自己发的回显
	}
	sender := msg.FromUserID
	if sender == "" {
		return
	}
	// 只做单聊：不按发送者过滤，谁发就回谁；顺手记住「最后一个联系人」。
	if msg.ContextToken != "" {
		_ = b.st.SetContextToken(sender, msg.ContextToken)
	}
	if err := b.st.SetLastSender(sender); err != nil {
		b.log.Printf("保存最后联系人失败：%v", err)
	}
	text := msg.Text()
	if text == "" {
		return
	}
	if b.st.SeenOrMark(msgKey(msg, text), seenTTL) {
		b.log.Printf("重复消息，跳过")
		return
	}
	b.log.Printf("收到消息（%d 字）：%s", len([]rune(text)), oneLine(text, 60))

	select {
	case b.q <- job{text: text, senderID: sender}:
	default:
		b.log.Printf("队列已满，丢弃消息")
		b.notify(ctx, "队列已满，这条消息没有送给 agent，请稍后重发。")
	}
}

// worker 串行地把队列里的消息注入 agent：一次只送一条，等 agent 空闲再送。
func (b *Bot) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-b.q:
			b.inject(ctx, j)
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (b *Bot) inject(ctx context.Context, j job) {
	recovered := false
	pollEvery := b.readyPollEvery
	if pollEvery <= 0 {
		pollEvery = readyPollEvery
	}
	for {
		if !b.waitReady(ctx, &recovered) {
			return
		}

		b.startTyping(ctx, j.senderID)

		if err := b.mgr.Inject(ctx, b.cfg.MessagePrefix+j.text); err != nil {
			b.stopTyping(ctx, j.senderID)
			if b.cfg.ManagerPane == "" && errors.Is(err, manager.ErrAgentNotFound) && !recovered {
				recovered = true
				if recErr := b.recoverTarget(ctx); recErr != nil {
					b.log.Printf("自动重新拉起 agent 失败：%v", recErr)
					b.notify(ctx, "agent 已退出，自动重新拉起失败："+recErr.Error())
					return
				}
				if !sleepCtx(ctx, pollEvery) {
					return
				}
				continue
			}
			b.log.Printf("注入失败：%v", err)
			b.notify(ctx, "消息注入 agent 失败："+err.Error())
			return
		}
		b.log.Printf("已注入 agent")
		return
	}
}

func (b *Bot) waitReady(ctx context.Context, recovered *bool) bool {
	b.log.Printf("等待 agent 空闲…")
	dl := b.injectDeadline
	if dl <= 0 {
		dl = injectDeadline
	}
	pollEvery := b.readyPollEvery
	if pollEvery <= 0 {
		pollEvery = readyPollEvery
	}
	deadline := time.Now().Add(dl)
	for {
		if ctx.Err() != nil {
			return false
		}
		ok, err := b.mgr.Ready(ctx)
		if err != nil {
			if b.cfg.ManagerPane == "" && errors.Is(err, manager.ErrAgentNotFound) {
				if !*recovered {
					*recovered = true
					if recErr := b.recoverTarget(ctx); recErr != nil {
						b.log.Printf("自动重新拉起 agent 失败：%v", recErr)
						b.notify(ctx, "agent 已退出，自动重新拉起失败："+recErr.Error())
						return false
					}
					deadline = time.Now().Add(dl)
					if !sleepCtx(ctx, pollEvery) {
						return false
					}
					continue
				}
				b.log.Printf("agent 重新拉起后仍不可用，放弃注入：%v", err)
				b.notify(ctx, "agent 重新拉起后仍不可用，请检查 herdr 终端。")
				return false
			}
			b.log.Printf("检查 agent 空闲状态失败：%v", err)
		} else if ok {
			return true
		}
		if time.Now().After(deadline) {
			b.log.Printf("等待 agent 超时，放弃注入")
			b.notify(ctx, "agent 一直没空闲，这条消息没能送进去，请稍后重发。")
			return false
		}
		if !sleepCtx(ctx, pollEvery) {
			return false
		}
	}
}

func (b *Bot) handleCtl(ctx context.Context, req ctl.Request) ctl.Response {
	switch req.Cmd {
	case "send":
		text := strings.TrimSpace(req.Text)
		if text == "" {
			return ctl.Response{OK: false, Error: "text 不能为空"}
		}
		to, err := b.resolveRecipient(req.To)
		if err != nil {
			return ctl.Response{OK: false, Error: err.Error()}
		}
		if err := b.sendTo(ctx, to, text); err != nil {
			b.log.Printf("ctl send 失败（to=%s）：%v", short(to), err)
			return ctl.Response{OK: false, Error: err.Error()}
		}
		b.log.Printf("ctl send 成功（to=%s, %d 字）", short(to), len([]rune(text)))
		return ctl.Response{OK: true, Data: "发送到 " + to}
	case "bootstrap":
		b.injectRules(ctx)
		return ctl.Response{OK: true, Data: "已注入规则"}
	case "status":
		status, err := b.mgr.Status(ctx)
		if err != nil {
			status = "unknown(" + err.Error() + ")"
		}
		return ctl.Response{OK: true, Data: fmt.Sprintf("agent=%s queue=%d/%d", status, len(b.q), cap(b.q))}
	default:
		return ctl.Response{OK: false, Error: "未知命令: " + req.Cmd}
	}
}

// resolveRecipient 决定这条主动消息发给谁：
// 显式指定 > 配置的默认收件人 > 最后一个联系人。
func (b *Bot) resolveRecipient(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if b.cfg.Peer != "" {
		return b.cfg.Peer, nil
	}
	if last := b.st.LastSender(); last != "" {
		return last, nil
	}
	return "", fmt.Errorf("不知道发给谁：请在微信里先给 bot 发一条消息，或设置 WEIXINBOT_PEER / 用 -to 指定")
}

// sendTo 发消息给指定用户。context token 取自该用户最近一次消息（没有就留空）。
func (b *Bot) sendTo(ctx context.Context, to, text string) error {
	if b.wx == nil {
		return nil
	}
	if err := b.wx.SendText(ctx, to, b.st.ContextToken(to), text); err != nil {
		return err
	}
	b.stopTyping(ctx, to)
	return nil
}

// send 是内部通知：发给最后一个联系人。
func (b *Bot) send(ctx context.Context, text string) error {
	to, err := b.resolveRecipient("")
	if err != nil {
		return err
	}
	return b.sendTo(ctx, to, text)
}

func (b *Bot) notify(ctx context.Context, text string) {
	if err := b.send(ctx, text); err != nil {
		b.log.Printf("发送通知失败：%v", err)
	}
}

func msgKey(msg *wechat.Message, text string) string {
	if msg.ClientID != "" {
		return "cid:" + msg.ClientID
	}
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%s", msg.FromUserID, msg.CreateTimeMs, text)))
	return "sum:" + hex.EncodeToString(sum[:12])
}

func short(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[:12] + "…"
}

func oneLine(s string, n int) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ------------------------------------------------------------------ 正在输入

const (
	typingTicketTTL = time.Hour       // typing ticket 复用一小时
	typingMaxShow   = 5 * time.Minute // 最多显示这么久，防止 agent 卡住时一直「正在输入」
)

// startTyping 显示「对方正在输入…」。尽力而为：失败只记日志，不影响消息流。
func (b *Bot) startTyping(ctx context.Context, userID string) {
	if userID == "" || b.wx == nil {
		return
	}
	ticket := b.typingTicket(ctx, userID)
	if ticket == "" {
		return
	}
	if err := b.wx.SendTyping(ctx, userID, ticket, wechat.TypingStart); err != nil {
		b.log.Printf("发送「正在输入」失败：%v", err)
		return
	}
	b.typingMu.Lock()
	b.typingActive[userID] = true
	b.typingMu.Unlock()

	// 兜底：agent 一直不回也要把指示收掉
	go func() {
		select {
		case <-ctx.Done():
		case <-time.After(typingMaxShow):
		}
		b.stopTyping(context.Background(), userID)
	}()
}

// stopTyping 取消「正在输入」。没开启过就不做任何事。
func (b *Bot) stopTyping(ctx context.Context, userID string) {
	b.typingMu.Lock()
	active := b.typingActive[userID]
	delete(b.typingActive, userID)
	b.typingMu.Unlock()
	if !active {
		return
	}
	ticket := b.typingTicket(ctx, userID)
	if ticket == "" {
		return
	}
	if err := b.wx.SendTyping(ctx, userID, ticket, wechat.TypingCancel); err != nil {
		b.log.Printf("取消「正在输入」失败：%v", err)
	}
}

// typingTicket 取（并缓存）typing ticket。
func (b *Bot) typingTicket(ctx context.Context, userID string) string {
	b.typingMu.Lock()
	if e, ok := b.typingTickets[userID]; ok && time.Since(e.at) < typingTicketTTL && e.ticket != "" {
		b.typingMu.Unlock()
		return e.ticket
	}
	b.typingMu.Unlock()

	ticket, err := b.wx.TypingTicket(ctx, userID, b.st.ContextToken(userID))
	if err != nil {
		b.log.Printf("获取 typing ticket 失败：%v", err)
		return ""
	}
	if ticket == "" {
		return ""
	}
	b.typingMu.Lock()
	b.typingTickets[userID] = typingEntry{ticket: ticket, at: time.Now()}
	b.typingMu.Unlock()
	return ticket
}
