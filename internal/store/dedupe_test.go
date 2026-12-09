package store

import (
	"testing"
	"time"
)

func TestSeenOrMarkPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, "state.json")
	if err != nil {
		t.Fatal(err)
	}
	if s.SeenOrMark("k1", time.Hour) {
		t.Fatal("第一次不应算已见")
	}
	if !s.SeenOrMark("k1", time.Hour) {
		t.Fatal("同一进程内第二次应算已见")
	}

	// 模拟重启
	s2, err := Open(dir, "state.json")
	if err != nil {
		t.Fatal(err)
	}
	if !s2.SeenOrMark("k1", time.Hour) {
		t.Fatal("重启后仍应记得已处理过")
	}
	if s2.SeenOrMark("k2", time.Hour) {
		t.Fatal("新消息不应算已见")
	}
}

func TestSeenOrMarkExpires(t *testing.T) {
	s, err := Open(t.TempDir(), "state.json")
	if err != nil {
		t.Fatal(err)
	}
	s.SeenOrMark("old", time.Nanosecond)
	time.Sleep(2 * time.Millisecond)
	if s.SeenOrMark("old", time.Nanosecond) {
		t.Fatal("超过 ttl 的记录应被清掉")
	}
}
