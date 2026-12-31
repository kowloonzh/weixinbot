// Package manager 负责把消息送进 herdr 里常驻的 agent pane。
//
// bot 只决定「什么时候、把什么文字」送进去；agent 侧通过 weixinbot-ctl 回调 bot
// 发消息，两边用 Unix socket 解耦。
package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// ErrAgentNotFound 表示目标 herdr agent 或 pane 已不存在（如进程退出或 tab 被关闭）。
var ErrAgentNotFound = errors.New("agent not found")

// Herdr 通过 herdr CLI 的 agent API 操作 pane 里的 agent。
type Herdr struct {
	mu sync.RWMutex
	// target 是 herdr agent target（pane id，如 w1:p1B7）。
	target string
	// Session 非空时给每条命令加 --session。
	Session string
	// QuietWindow 是判定「人没在输入」所需的画面静止时长。
	QuietWindow time.Duration

	run   func(ctx context.Context, args ...string) ([]byte, error)
	sleep func(ctx context.Context, d time.Duration) bool
}

// New 创建 adapter。
func New(target, session string) *Herdr {
	return &Herdr{
		target:      target,
		Session:     session,
		QuietWindow: 3 * time.Second,
		run:         runHerdr,
		sleep:       sleepCtx,
	}
}

// Target 返回当前目标 pane id（并发安全）。
func (h *Herdr) Target() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.target
}

// SetTarget 更新目标 pane id（并发安全）。
func (h *Herdr) SetTarget(target string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.target = target
}

func runHerdr(ctx context.Context, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "herdr", args...).CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("herdr %s: %w: %s", strings.Join(args, " "), err, truncate(string(out), 300))
	}
	return out, nil
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (h *Herdr) herdr(ctx context.Context, args ...string) ([]byte, error) {
	if h.Session != "" {
		args = append([]string{"--session", h.Session}, args...)
	}
	return h.run(ctx, args...)
}

func classifyHerdrErr(out []byte, err error) error {
	if err == nil || errors.Is(err, ErrAgentNotFound) {
		return err
	}
	var resp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(out, &resp) == nil {
		if resp.Error.Code == "agent_not_found" || resp.Error.Code == "pane_not_found" {
			return fmt.Errorf("%w: %w", ErrAgentNotFound, err)
		}
		return err
	}
	s := string(out)
	if strings.Contains(s, `"code":"agent_not_found"`) || strings.Contains(s, `"code":"pane_not_found"`) {
		return fmt.Errorf("%w: %w", ErrAgentNotFound, err)
	}
	return err
}

// Status 返回 herdr 的 agent_status：idle/working/blocked/done/unknown。
func (h *Herdr) Status(ctx context.Context) (string, error) {
	out, err := h.herdr(ctx, "agent", "get", h.Target())
	if err != nil {
		return "", classifyHerdrErr(out, err)
	}
	var resp struct {
		Result struct {
			Agent struct {
				Status string `json:"agent_status"`
			} `json:"agent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", fmt.Errorf("解析 herdr agent get 失败: %w", err)
	}
	return resp.Result.Agent.Status, nil
}

// Screen 读取 pane 当前可见画面，用于判断人是否正在输入。
func (h *Herdr) Screen(ctx context.Context) (string, error) {
	out, err := h.herdr(ctx, "pane", "read", h.Target(), "--source", "visible")
	if err != nil {
		return string(out), classifyHerdrErr(out, err)
	}
	return string(out), nil
}

// Ready 判断现在能否注入：agent 空闲/完成，且画面在 QuietWindow 内没有变化。
// 画面在变而状态仍空闲，基本只可能是人在输入框里打字。
func (h *Herdr) Ready(ctx context.Context) (bool, error) {
	status, err := h.Status(ctx)
	if err != nil {
		return false, err
	}
	if status != "idle" && status != "done" {
		return false, nil
	}
	before, err := h.Screen(ctx)
	if err != nil {
		return false, err
	}
	if !h.sleep(ctx, h.QuietWindow) {
		return false, ctx.Err()
	}
	after, err := h.Screen(ctx)
	if err != nil {
		return false, err
	}
	if before != after {
		return false, nil
	}
	status, err = h.Status(ctx)
	if err != nil {
		return false, err
	}
	return status == "idle" || status == "done", nil
}

// Inject 用 herdr agent prompt 提交一条消息（bracketed paste + 回车）。
func (h *Herdr) Inject(ctx context.Context, text string) error {
	out, err := h.herdr(ctx, "agent", "prompt", h.Target(), text)
	return classifyHerdrErr(out, err)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// Pane 是 herdr pane 的最小信息。
type Pane struct {
	PaneID string
	TabID  string
	Agent  string
	Status string
}

// Tab 是 herdr tab 的最小信息。
type Tab struct {
	TabID string
	Label string
}

// ListPanes 列出所有 pane。
func (h *Herdr) ListPanes(ctx context.Context) ([]Pane, error) {
	out, err := h.herdr(ctx, "pane", "list")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Result struct {
			Panes []struct {
				PaneID      string `json:"pane_id"`
				TabID       string `json:"tab_id"`
				Agent       string `json:"agent"`
				AgentStatus string `json:"agent_status"`
			} `json:"panes"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("解析 herdr pane list 失败: %w", err)
	}
	panes := make([]Pane, 0, len(resp.Result.Panes))
	for _, p := range resp.Result.Panes {
		panes = append(panes, Pane{PaneID: p.PaneID, TabID: p.TabID, Agent: p.Agent, Status: p.AgentStatus})
	}
	return panes, nil
}

// ListTabs 列出所有 tab。
func (h *Herdr) ListTabs(ctx context.Context) ([]Tab, error) {
	out, err := h.herdr(ctx, "tab", "list")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Result struct {
			Tabs []struct {
				TabID string `json:"tab_id"`
				Label string `json:"label"`
			} `json:"tabs"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return nil, fmt.Errorf("解析 herdr tab list 失败: %w", err)
	}
	tabs := make([]Tab, 0, len(resp.Result.Tabs))
	for _, t := range resp.Result.Tabs {
		tabs = append(tabs, Tab{TabID: t.TabID, Label: t.Label})
	}
	return tabs, nil
}

// CreateTab 新建一个不抢焦点的 tab，返回其根 pane id。
func (h *Herdr) CreateTab(ctx context.Context, cwd, label string) (string, error) {
	out, err := h.herdr(ctx, "tab", "create", "--cwd", cwd, "--label", label, "--no-focus")
	if err != nil {
		return "", err
	}
	var resp struct {
		Result struct {
			RootPane struct {
				PaneID string `json:"pane_id"`
			} `json:"root_pane"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", fmt.Errorf("解析 herdr tab create 失败: %w", err)
	}
	if resp.Result.RootPane.PaneID == "" {
		return "", fmt.Errorf("herdr tab create 没返回 pane id: %s", truncate(string(out), 200))
	}
	return resp.Result.RootPane.PaneID, nil
}

// RunInPane 把命令敲进 pane 的 shell（等价于人在里面输入后回车）。
func (h *Herdr) RunInPane(ctx context.Context, paneID, command string) error {
	_, err := h.herdr(ctx, "pane", "run", paneID, command)
	return err
}

// FindPaneByTabLabel 按 tab 标签找已有的 pane。返回 pane 与其 agent 状态。
func (h *Herdr) FindPaneByTabLabel(ctx context.Context, label string) (Pane, bool, error) {
	tabs, err := h.ListTabs(ctx)
	if err != nil {
		return Pane{}, false, err
	}
	var tabID string
	for _, t := range tabs {
		if t.Label == label {
			tabID = t.TabID
			break
		}
	}
	if tabID == "" {
		return Pane{}, false, nil
	}
	panes, err := h.ListPanes(ctx)
	if err != nil {
		return Pane{}, false, err
	}
	var fallback Pane
	hasFallback := false
	for _, p := range panes {
		if p.TabID != tabID {
			continue
		}
		if p.Agent != "" {
			return p, true, nil
		}
		if !hasFallback {
			fallback = p
			hasFallback = true
		}
	}
	if hasFallback {
		return fallback, true, nil
	}
	return Pane{}, false, nil
}

// WaitAgentReady 等 pane 里出现 agent 并进入 idle/done。超时返回错误。
func (h *Herdr) WaitAgentReady(ctx context.Context, paneID string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		panes, err := h.ListPanes(ctx)
		if err == nil {
			for _, p := range panes {
				if p.PaneID == paneID && p.Agent != "" && (p.Status == "idle" || p.Status == "done") {
					return nil
				}
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待 pane %s 的 agent 就绪超时（%s）", paneID, timeout)
		}
		if !h.sleep(ctx, 2*time.Second) {
			return ctx.Err()
		}
	}
}
