package bot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"weixinbot/internal/config"
	"weixinbot/internal/ctl"
	"weixinbot/internal/manager"
	"weixinbot/internal/store"
	"weixinbot/internal/wechat"
)

type fakeManager struct {
	mu sync.Mutex

	target string
	calls  []string

	statusFn             func(ctx context.Context) (string, error)
	readyFn              func(ctx context.Context) (bool, error)
	injectFn             func(ctx context.Context, text string) error
	findPaneByTabLabelFn func(ctx context.Context, label string) (manager.Pane, bool, error)
	createTabFn          func(ctx context.Context, cwd, label string) (string, error)
	runInPaneFn          func(ctx context.Context, paneID, command string) error
	waitAgentReadyFn     func(ctx context.Context, paneID string, timeout time.Duration) error
}

func (f *fakeManager) Target() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.target
}

func (f *fakeManager) SetTarget(target string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.target = target
	f.calls = append(f.calls, "setTarget:"+target)
}

func (f *fakeManager) record(op string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, op)
}

func (f *fakeManager) snapshotCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	copy(out, f.calls)
	return out
}

func (f *fakeManager) countPrefix(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeManager) Status(ctx context.Context) (string, error) {
	if f.statusFn != nil {
		return f.statusFn(ctx)
	}
	return "idle", nil
}

func (f *fakeManager) Ready(ctx context.Context) (bool, error) {
	f.record("ready:" + f.Target())
	if f.readyFn != nil {
		return f.readyFn(ctx)
	}
	return true, nil
}

func (f *fakeManager) Inject(ctx context.Context, text string) error {
	f.record("inject:" + f.Target() + ":" + text)
	if f.injectFn != nil {
		return f.injectFn(ctx, text)
	}
	return nil
}

func (f *fakeManager) FindPaneByTabLabel(ctx context.Context, label string) (manager.Pane, bool, error) {
	f.record("findTab:" + label)
	if f.findPaneByTabLabelFn != nil {
		return f.findPaneByTabLabelFn(ctx, label)
	}
	return manager.Pane{}, false, nil
}

func (f *fakeManager) CreateTab(ctx context.Context, cwd, label string) (string, error) {
	f.record("createTab:" + label)
	if f.createTabFn != nil {
		return f.createTabFn(ctx, cwd, label)
	}
	return "w1:pNew", nil
}

func (f *fakeManager) RunInPane(ctx context.Context, paneID, command string) error {
	f.record("runInPane:" + paneID + ":" + command)
	if f.runInPaneFn != nil {
		return f.runInPaneFn(ctx, paneID, command)
	}
	return nil
}

func (f *fakeManager) WaitAgentReady(ctx context.Context, paneID string, timeout time.Duration) error {
	f.record("waitAgentReady:" + paneID)
	if f.waitAgentReadyFn != nil {
		return f.waitAgentReadyFn(ctx, paneID, timeout)
	}
	return nil
}

type fakeWechat struct {
	mu       sync.Mutex
	messages []string
	srv      *httptest.Server
}

func newFakeWechat(t *testing.T) *fakeWechat {
	t.Helper()
	fw := &fakeWechat{}
	fw.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ilink/bot/sendmessage":
			var payload struct {
				Msg struct {
					ItemList []struct {
						TextItem struct {
							Text string `json:"text"`
						} `json:"text_item"`
					} `json:"item_list"`
				} `json:"msg"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if len(payload.Msg.ItemList) > 0 {
				fw.mu.Lock()
				fw.messages = append(fw.messages, payload.Msg.ItemList[0].TextItem.Text)
				fw.mu.Unlock()
			}
			_, _ = w.Write([]byte(`{"ret":0,"errcode":0}`))
		case "/ilink/bot/getconfig":
			_, _ = w.Write([]byte(`{"ret":0,"typing_ticket":"ticket-1"}`))
		case "/ilink/bot/sendtyping":
			_, _ = w.Write([]byte(`{"ret":0,"errcode":0}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(fw.srv.Close)
	return fw
}

func (fw *fakeWechat) sent() []string {
	fw.mu.Lock()
	defer fw.mu.Unlock()
	out := make([]string, len(fw.messages))
	copy(out, fw.messages)
	return out
}

func newTestBot(t *testing.T, cfg *config.Config, mgr *fakeManager, fw *fakeWechat) *Bot {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir, "state.json")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := st.SetLastSender("user-1"); err != nil {
		t.Fatalf("SetLastSender: %v", err)
	}
	rulesFile := filepath.Join(dir, "AGENT.md")
	if err := os.WriteFile(rulesFile, []byte("test rules"), 0600); err != nil {
		t.Fatalf("write rules: %v", err)
	}
	if cfg.RulesFile == "" {
		cfg.RulesFile = rulesFile
	}
	if cfg.PaneLabel == "" {
		cfg.PaneLabel = "wx-test"
	}
	if cfg.AgentCmd == "" {
		cfg.AgentCmd = "codex"
	}
	if cfg.AgentCwd == "" {
		cfg.AgentCwd = dir
	}
	if cfg.MessagePrefix == "" {
		cfg.MessagePrefix = "[微信] "
	}
	return &Bot{
		cfg:               cfg,
		wx:                wechat.New(fw.srv.URL, "tok"),
		mgr:               mgr,
		st:                st,
		log:               log.New(io.Discard, "", 0),
		q:                 make(chan job, queueSize),
		injectDeadline:    80 * time.Millisecond,
		readyPollEvery:    5 * time.Millisecond,
		agentReadyTimeout: 50 * time.Millisecond,
		typingTickets:     map[string]typingEntry{},
		typingActive:      map[string]bool{},
	}
}

func TestInjectNormalNoRecovery(t *testing.T) {
	fw := newFakeWechat(t)
	mgr := &fakeManager{target: "w1:p1"}
	b := newTestBot(t, &config.Config{}, mgr, fw)

	b.inject(context.Background(), job{text: "你好", senderID: "user-1"})

	if got := mgr.countPrefix("runInPane:"); got != 0 {
		t.Fatalf("unexpected RunInPane calls: %d", got)
	}
	if got := mgr.countPrefix("createTab:"); got != 0 {
		t.Fatalf("unexpected CreateTab calls: %d", got)
	}
	if got := mgr.countPrefix("inject:w1:p1:[微信] 你好"); got != 1 {
		t.Fatalf("expected user message injected once, calls=%v", mgr.snapshotCalls())
	}
}

func TestInjectRecoversExistingTabWithoutAgent(t *testing.T) {
	fw := newFakeWechat(t)
	var readyCalls int
	mgr := &fakeManager{target: "w1:p1"}
	mgr.readyFn = func(ctx context.Context) (bool, error) {
		readyCalls++
		if readyCalls == 1 {
			return false, manager.ErrAgentNotFound
		}
		return true, nil
	}
	mgr.findPaneByTabLabelFn = func(ctx context.Context, label string) (manager.Pane, bool, error) {
		return manager.Pane{PaneID: "w1:p1", TabID: "w1:t1", Agent: ""}, true, nil
	}
	b := newTestBot(t, &config.Config{}, mgr, fw)

	b.inject(context.Background(), job{text: "hello", senderID: "user-1"})

	calls := mgr.snapshotCalls()
	if mgr.countPrefix("createTab:") != 0 {
		t.Fatalf("should reuse existing tab, calls=%v", calls)
	}
	idxRun := indexPrefix(calls, "runInPane:w1:p1:codex")
	idxWait := indexPrefix(calls, "waitAgentReady:w1:p1")
	idxRules := indexContains(calls, "请先阅读规则文件")
	idxMsg := indexPrefix(calls, "inject:w1:p1:[微信] hello")
	if idxRun < 0 || idxWait <= idxRun || idxRules <= idxWait || idxMsg <= idxRules {
		t.Fatalf("unexpected call order: run=%d wait=%d rules=%d msg=%d calls=%v", idxRun, idxWait, idxRules, idxMsg, calls)
	}
}

func TestInjectRecoversWhenTabMissing(t *testing.T) {
	fw := newFakeWechat(t)
	var readyCalls int
	mgr := &fakeManager{target: "w1:pOld"}
	mgr.readyFn = func(ctx context.Context) (bool, error) {
		readyCalls++
		if readyCalls == 1 {
			return false, manager.ErrAgentNotFound
		}
		return true, nil
	}
	mgr.findPaneByTabLabelFn = func(ctx context.Context, label string) (manager.Pane, bool, error) {
		return manager.Pane{}, false, nil
	}
	mgr.createTabFn = func(ctx context.Context, cwd, label string) (string, error) {
		return "w1:pNew", nil
	}
	b := newTestBot(t, &config.Config{}, mgr, fw)

	b.inject(context.Background(), job{text: "hi", senderID: "user-1"})

	calls := mgr.snapshotCalls()
	if mgr.Target() != "w1:pNew" {
		t.Fatalf("target=%q, want w1:pNew", mgr.Target())
	}
	idxCreate := indexPrefix(calls, "createTab:wx-test")
	idxRun := indexPrefix(calls, "runInPane:w1:pNew:codex")
	idxWait := indexPrefix(calls, "waitAgentReady:w1:pNew")
	idxRules := indexContains(calls, "请先阅读规则文件")
	idxMsg := indexPrefix(calls, "inject:w1:pNew:[微信] hi")
	if idxCreate < 0 || idxRun <= idxCreate || idxWait <= idxRun || idxRules <= idxWait || idxMsg <= idxRules {
		t.Fatalf("unexpected call order: create=%d run=%d wait=%d rules=%d msg=%d calls=%v", idxCreate, idxRun, idxWait, idxRules, idxMsg, calls)
	}
}

func TestInjectReusesOtherRunningAgentInSameTab(t *testing.T) {
	fw := newFakeWechat(t)
	var readyCalls int
	mgr := &fakeManager{target: "w1:pDead"}
	mgr.readyFn = func(ctx context.Context) (bool, error) {
		readyCalls++
		if readyCalls == 1 {
			return false, manager.ErrAgentNotFound
		}
		return true, nil
	}
	mgr.findPaneByTabLabelFn = func(ctx context.Context, label string) (manager.Pane, bool, error) {
		return manager.Pane{PaneID: "w1:pAlive", TabID: "w1:t1", Agent: "codex"}, true, nil
	}
	b := newTestBot(t, &config.Config{}, mgr, fw)

	b.inject(context.Background(), job{text: "ping", senderID: "user-1"})

	calls := mgr.snapshotCalls()
	if mgr.Target() != "w1:pAlive" {
		t.Fatalf("target=%q, want w1:pAlive", mgr.Target())
	}
	if mgr.countPrefix("runInPane:") != 0 {
		t.Fatalf("should not run agent when tab already has one, calls=%v", calls)
	}
	idxRules := indexContains(calls, "inject:w1:pAlive:请先阅读规则文件")
	idxMsg := indexPrefix(calls, "inject:w1:pAlive:[微信] ping")
	if idxRules < 0 || idxMsg <= idxRules {
		t.Fatalf("expected rules then message on w1:pAlive, calls=%v", calls)
	}
}

func TestInjectExplicitManagerPaneDoesNotRecover(t *testing.T) {
	fw := newFakeWechat(t)
	mgr := &fakeManager{target: "w1:pFixed"}
	mgr.readyFn = func(ctx context.Context) (bool, error) {
		return false, manager.ErrAgentNotFound
	}
	b := newTestBot(t, &config.Config{ManagerPane: "w1:pFixed"}, mgr, fw)

	b.inject(context.Background(), job{text: "nope", senderID: "user-1"})

	if mgr.countPrefix("runInPane:") != 0 || mgr.countPrefix("createTab:") != 0 || mgr.countPrefix("findTab:") != 0 {
		t.Fatalf("explicit ManagerPane must not auto-recover, calls=%v", mgr.snapshotCalls())
	}
	if len(fw.sent()) == 0 {
		t.Fatal("expected timeout notification")
	}
}

func TestInjectNonNotFoundErrorDoesNotRecover(t *testing.T) {
	fw := newFakeWechat(t)
	mgr := &fakeManager{target: "w1:p1"}
	mgr.readyFn = func(ctx context.Context) (bool, error) {
		return false, errors.New("server_not_running")
	}
	b := newTestBot(t, &config.Config{}, mgr, fw)

	b.inject(context.Background(), job{text: "wait", senderID: "user-1"})

	if mgr.countPrefix("runInPane:") != 0 || mgr.countPrefix("createTab:") != 0 || mgr.countPrefix("findTab:") != 0 {
		t.Fatalf("non-ErrAgentNotFound must not auto-recover, calls=%v", mgr.snapshotCalls())
	}
	if len(fw.sent()) == 0 {
		t.Fatal("expected timeout notification")
	}
}

func TestInjectRecoveryFailureStopsAfterOneAttempt(t *testing.T) {
	fw := newFakeWechat(t)
	mgr := &fakeManager{target: "w1:p1"}
	mgr.readyFn = func(ctx context.Context) (bool, error) {
		return false, manager.ErrAgentNotFound
	}
	mgr.findPaneByTabLabelFn = func(ctx context.Context, label string) (manager.Pane, bool, error) {
		return manager.Pane{PaneID: "w1:p1", TabID: "w1:t1", Agent: ""}, true, nil
	}
	mgr.waitAgentReadyFn = func(ctx context.Context, paneID string, timeout time.Duration) error {
		return errors.New("ready timeout")
	}
	b := newTestBot(t, &config.Config{}, mgr, fw)

	b.inject(context.Background(), job{text: "fail", senderID: "user-1"})

	if got := mgr.countPrefix("runInPane:"); got != 1 {
		t.Fatalf("RunInPane calls=%d, want 1", got)
	}
	sent := fw.sent()
	if len(sent) != 1 || !strings.Contains(sent[0], "自动重新拉起失败") {
		t.Fatalf("unexpected notifications: %v", sent)
	}
}

func TestInjectRaceOnInjectRecoversOnceAndRetries(t *testing.T) {
	fw := newFakeWechat(t)
	var userInjectAttempts int
	mgr := &fakeManager{target: "w1:p1"}
	mgr.findPaneByTabLabelFn = func(ctx context.Context, label string) (manager.Pane, bool, error) {
		return manager.Pane{PaneID: "w1:p2", TabID: "w1:t1", Agent: ""}, true, nil
	}
	mgr.injectFn = func(ctx context.Context, text string) error {
		if strings.HasPrefix(text, "[微信] ") {
			userInjectAttempts++
			if userInjectAttempts == 1 {
				return manager.ErrAgentNotFound
			}
		}
		return nil
	}
	b := newTestBot(t, &config.Config{}, mgr, fw)

	b.inject(context.Background(), job{text: "race", senderID: "user-1"})

	if userInjectAttempts != 2 {
		t.Fatalf("userInjectAttempts=%d, want 2", userInjectAttempts)
	}
	if got := mgr.countPrefix("runInPane:w1:p2:codex"); got != 1 {
		t.Fatalf("expected one recovery RunInPane, calls=%v", mgr.snapshotCalls())
	}
	if len(fw.sent()) != 0 {
		t.Fatalf("unexpected error notification: %v", fw.sent())
	}
}

func TestConcurrentStatusAndRecoverNoRace(t *testing.T) {
	fw := newFakeWechat(t)
	mgr := manager.New("w1:pOld", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Exercise Herdr.Target / SetTarget concurrently under -race without shelling out.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			mgr.SetTarget("w1:pNew")
			mgr.SetTarget("w1:pOld")
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = mgr.Target()
		}
	}()
	wg.Wait()

	// Also exercise inject recovery while handleCtl status runs concurrently on fakeManager.
	fm := &fakeManager{target: "w1:p1"}
	var readyCalls int
	var rmu sync.Mutex
	fm.readyFn = func(ctx context.Context) (bool, error) {
		rmu.Lock()
		readyCalls++
		n := readyCalls
		rmu.Unlock()
		if n == 1 {
			return false, manager.ErrAgentNotFound
		}
		return true, nil
	}
	fm.findPaneByTabLabelFn = func(ctx context.Context, label string) (manager.Pane, bool, error) {
		return manager.Pane{PaneID: "w1:p2", TabID: "w1:t1", Agent: "codex"}, true, nil
	}
	b := newTestBot(t, &config.Config{}, fm, fw)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			_ = b.handleCtl(ctx, ctl.Request{Cmd: "status"})
		}
	}()
	b.inject(ctx, job{text: "concurrent", senderID: "user-1"})
	<-done
}

func indexPrefix(items []string, prefix string) int {
	for i, s := range items {
		if strings.HasPrefix(s, prefix) {
			return i
		}
	}
	return -1
}

func indexContains(items []string, sub string) int {
	for i, s := range items {
		if strings.Contains(s, sub) {
			return i
		}
	}
	return -1
}
