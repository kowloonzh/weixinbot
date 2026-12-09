// Package config 读取 weixinbot 的运行配置。
//
// 凭据默认读 ~/.config/weixinbot/account.json（由 weixinbot login 写入）；
// 其余参数用环境变量覆盖，install.sh 会生成 ~/.config/weixinbot/<profile>.env。
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Account 是 account.json 的结构（只取用得到的字段）。
type Account struct {
	BaseURL   string `json:"baseUrl"`
	Token     string `json:"token"`
	AccountID string `json:"accountId"`
	UserID    string `json:"userId"`
}

// Config 是运行配置。
//
// 只做单聊：不区分发送者，谁发消息就回给谁；主动发消息时发给配置的私聊对象。
//
// 支持多实例：用 WEIXINBOT_PROFILE 区分，每个 profile 有自己的状态目录、
// ctl socket 和 systemd 实例，因而可以同时对接多个微信账号。
type Config struct {
	// Profile 是实例名（默认 default）。
	Profile string

	// 微信通道
	BaseURL   string
	Token     string
	AccountID string

	// herdr
	//
	// ManagerPane 非空时直接用它（不自动建）；为空则按 PaneLabel 找已有 tab，
	// 找不到就用 AgentCmd 新建一个。
	ManagerPane string
	PaneLabel   string
	AgentCmd    string
	AgentCwd    string
	Session     string
	QuietWindow time.Duration

	// 轮询
	PollTimeout time.Duration

	// Peer 是这条私聊的对方（user id）。
	// bot 主动发消息时默认发给他；留空则退化为「最后一个联系人」。
	Peer string

	// RulesFile 是给 agent 读的规则文件；自动建 pane 后会把它的内容/路径注入一次。
	// 留空则不注入。
	RulesFile string
	// MessagePrefix 是注入给 agent 的消息前缀，用来区分「微信来的」和「终端里说的」。
	MessagePrefix string

	// 存储
	StateDir string
	CtlSock  string
	LogFile  string
	// LogKeep 是日志保留时长，超过的会被裁剪掉。
	LogKeep time.Duration
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// Load 读取配置并做最小校验。
func Load() (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	profile := env("WEIXINBOT_PROFILE", "default")
	accountFile := env("WEIXINBOT_ACCOUNT_FILE", defaultAccountFile(home))
	acct, err := readAccount(accountFile)
	if err != nil {
		return nil, fmt.Errorf("读取微信凭据失败（%s）: %w", accountFile, err)
	}

	// 每个 profile 一个状态目录：默认实例沿用旧路径，其余加子目录。
	stateDirDefault := filepath.Join(home, ".local", "state", "weixinbot")
	if profile != "default" {
		stateDirDefault = filepath.Join(stateDirDefault, profile)
	}
	stateDir := env("WEIXINBOT_STATE_DIR", stateDirDefault)

	cfg := &Config{
		Profile:       profile,
		BaseURL:       acct.BaseURL,
		Token:         acct.Token,
		AccountID:     acct.AccountID,
		ManagerPane:   env("WEIXINBOT_MANAGER_PANE", ""),
		PaneLabel:     env("WEIXINBOT_PANE_LABEL", defaultPaneLabel(acct.AccountID, profile)),
		AgentCmd:      env("WEIXINBOT_AGENT_CMD", "codex"),
		AgentCwd:      env("WEIXINBOT_AGENT_CWD", filepath.Join(home, "workspace", "weixin")),
		Session:       env("WEIXINBOT_SESSION", ""),
		QuietWindow:   time.Duration(envInt("WEIXINBOT_QUIET_MS", 3000)) * time.Millisecond,
		PollTimeout:   time.Duration(envInt("WEIXINBOT_POLL_TIMEOUT_MS", 35000)) * time.Millisecond,
		Peer:          env("WEIXINBOT_PEER", ""),
		RulesFile:     env("WEIXINBOT_RULES_FILE", filepath.Join(home, ".config", "weixinbot", "AGENT.md")),
		MessagePrefix: env("WEIXINBOT_MESSAGE_PREFIX", "[微信] "),
		StateDir:      stateDir,
		CtlSock:       env("WEIXINBOT_CTL_SOCK", filepath.Join(stateDir, "ctl.sock")),
		LogFile:       env("WEIXINBOT_LOG_FILE", filepath.Join(stateDir, "weixinbot.log")),
	}
	if cfg.BaseURL == "" || cfg.Token == "" {
		return nil, fmt.Errorf("%s 里缺少 baseUrl 或 token", accountFile)
	}
	if cfg.ManagerPane == "" && cfg.PaneLabel == "" {
		return nil, fmt.Errorf("既没给 WEIXINBOT_MANAGER_PANE 也没法生成 tab 标签")
	}
	return cfg, nil
}

// DefaultAccountFile 返回登录凭据的默认路径（给 login 命令用）。
func DefaultAccountFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "account.json"
	}
	return defaultAccountFile(home)
}

// defaultAccountFile 返回凭据路径：环境变量优先，否则 ~/.config/weixinbot/account.json。
func defaultAccountFile(home string) string {
	if v := os.Getenv("WEIXINBOT_ACCOUNT_FILE"); v != "" {
		return v
	}
	return filepath.Join(home, ".config", "weixinbot", "account.json")
}

// defaultPaneLabel 用微信账号派生 tab 标签，形如 wx-123ceecc9975。
// 账号是 123ceecc9975@im.bot 这类格式；取 @ 前面那段，非字母数字字符一律去掉。
func defaultPaneLabel(accountID, profile string) string {
	src := accountID
	if i := strings.IndexByte(src, '@'); i > 0 {
		src = src[:i]
	}
	var b strings.Builder
	for _, r := range src {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	label := b.String()
	if label == "" {
		label = profile
	}
	return "wx-" + label
}

func readAccount(path string) (*Account, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var a Account
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("解析 account.json 失败: %w", err)
	}
	return &a, nil
}
