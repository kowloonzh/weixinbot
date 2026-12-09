package config

import (
	"os"
	"path/filepath"
	"testing"
)

// writeAccount 在临时目录写一份最小可用的 account.json。
func writeAccount(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "account.json")
	body := `{"baseUrl":"https://example.test","token":"tok","accountId":"a1","userId":"u1"}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProfilePathsAreIsolated(t *testing.T) {
	acct := writeAccount(t)
	t.Setenv("WEIXINBOT_ACCOUNT_FILE", acct)
	t.Setenv("WEIXINBOT_MANAGER_PANE", "w1:p1")

	t.Setenv("WEIXINBOT_PROFILE", "")
	base, err := Load()
	if err != nil {
		t.Fatalf("Load(default): %v", err)
	}
	if base.Profile != "default" {
		t.Fatalf("默认 profile = %q", base.Profile)
	}

	t.Setenv("WEIXINBOT_PROFILE", "work")
	work, err := Load()
	if err != nil {
		t.Fatalf("Load(work): %v", err)
	}
	if work.Profile != "work" {
		t.Fatalf("profile = %q", work.Profile)
	}
	if work.StateDir == base.StateDir {
		t.Fatalf("不同 profile 的状态目录不应相同：%s", work.StateDir)
	}
	if filepath.Base(work.StateDir) != "work" {
		t.Fatalf("work 的状态目录应以 profile 结尾：%s", work.StateDir)
	}
	if work.CtlSock == base.CtlSock {
		t.Fatalf("不同 profile 的 socket 不应相同")
	}
}

func TestDefaultPaneLabelFromAccount(t *testing.T) {
	for _, tc := range []struct{ account, want string }{
		{"123ceecc9975@im.bot", "wx-123ceecc9975"},
		{"abc.def@im.wechat", "wx-abcdef"},
		{"", "wx-default"},
	} {
		if got := defaultPaneLabel(tc.account, "default"); got != tc.want {
			t.Fatalf("defaultPaneLabel(%q) = %q, want %q", tc.account, got, tc.want)
		}
	}
}

func TestAutoPaneWhenNoManagerPane(t *testing.T) {
	acct := writeAccount(t)
	t.Setenv("WEIXINBOT_ACCOUNT_FILE", acct)
	t.Setenv("WEIXINBOT_MANAGER_PANE", "")
	t.Setenv("WEIXINBOT_PANE_LABEL", "")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("没配 pane 时应自动派生标签，而不是报错: %v", err)
	}
	if cfg.PaneLabel == "" {
		t.Fatal("应自动生成 PaneLabel")
	}
	if cfg.AgentCmd != "codex" {
		t.Fatalf("默认 agent 命令 = %q", cfg.AgentCmd)
	}
}

func TestAccountFileOverride(t *testing.T) {
	t.Setenv("WEIXINBOT_MANAGER_PANE", "w1:p1")
	t.Setenv("WEIXINBOT_ACCOUNT_FILE", filepath.Join(t.TempDir(), "nope.json"))
	if _, err := Load(); err == nil {
		t.Fatal("凭据文件不存在时应当报错")
	}
}
