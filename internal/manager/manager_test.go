package manager

import (
	"context"
	"strings"
	"testing"
	"time"
)

// fakeHerdr 用固定响应替换真实 herdr 调用，并记录命令。
func fakeHerdr(t *testing.T, status, screen string) (*Herdr, *[][]string) {
	t.Helper()
	var calls [][]string
	h := New("w1:p1", "")
	h.QuietWindow = 0
	h.sleep = func(ctx context.Context, d time.Duration) bool { return true }
	h.run = func(ctx context.Context, args ...string) ([]byte, error) {
		calls = append(calls, args)
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "agent get"):
			return []byte(`{"result":{"agent":{"agent_status":"` + status + `"}}}`), nil
		case strings.Contains(joined, "pane read"):
			return []byte(screen), nil
		case strings.Contains(joined, "agent prompt"):
			return []byte(`{"ok":true}`), nil
		}
		return nil, nil
	}
	return h, &calls
}

func TestStatusParses(t *testing.T) {
	h, _ := fakeHerdr(t, "working", "")
	got, err := h.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if got != "working" {
		t.Fatalf("Status = %q", got)
	}
}

func TestReadyOnlyWhenIdleAndQuiet(t *testing.T) {
	for _, tc := range []struct {
		status string
		want   bool
	}{
		{"idle", true},
		{"done", true},
		{"working", false},
		{"blocked", false},
	} {
		h, _ := fakeHerdr(t, tc.status, "screen")
		got, err := h.Ready(context.Background())
		if err != nil {
			t.Fatalf("Ready(%s): %v", tc.status, err)
		}
		if got != tc.want {
			t.Fatalf("Ready(%s) = %v, want %v", tc.status, got, tc.want)
		}
	}
}

func TestInjectUsesAgentPrompt(t *testing.T) {
	h, calls := fakeHerdr(t, "idle", "")
	if err := h.Inject(context.Background(), "你好"); err != nil {
		t.Fatalf("Inject: %v", err)
	}
	last := (*calls)[len(*calls)-1]
	if strings.Join(last, " ") != "agent prompt w1:p1 你好" {
		t.Fatalf("注入命令不对: %v", last)
	}
}

func TestSessionFlagPrepended(t *testing.T) {
	h, calls := fakeHerdr(t, "idle", "")
	h.Session = "work"
	if _, err := h.Status(context.Background()); err != nil {
		t.Fatalf("Status: %v", err)
	}
	first := (*calls)[0]
	if first[0] != "--session" || first[1] != "work" {
		t.Fatalf("--session 未前置: %v", first)
	}
}
