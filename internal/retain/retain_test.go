package retain

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTrimKeepsRecentLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.log")
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.Local)
	content := strings.Join([]string{
		"2026/12/09 07:00:00 很旧的日志",
		"2026/12/09 07:00:01 旧日志续行",
		"2026/12/09 09:30:00 一小时内的日志",
		"2026/12/09 09:30:01 无时间戳的续行",
		"2026/12/09 09:59:00 最新",
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	f, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Trim(2*time.Hour, now); err != nil {
		t.Fatalf("Trim: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(got)
	if strings.Contains(s, "很旧的日志") || strings.Contains(s, "旧日志续行") {
		t.Fatalf("过期内容没删干净:\n%s", s)
	}
	if !strings.Contains(s, "一小时内的日志") || !strings.Contains(s, "无时间戳的续行") || !strings.Contains(s, "最新") {
		t.Fatalf("保留内容不完整:\n%s", s)
	}
}

func TestWriteAfterTrimReopens(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "y.log")
	f, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write([]byte("2026/12/09 07:00:00 a\n")); err != nil {
		t.Fatal(err)
	}
	if err := f.Trim(time.Hour, time.Date(2026, 12, 9, 10, 0, 0, 0, time.Local)); err != nil {
		t.Fatal(err)
	}
	// 句柄已被替换，Write 应自动重开而不是写到已删除的 inode
	if _, err := f.Write([]byte("2026/12/09 09:59:00 b\n")); err != nil {
		t.Fatalf("裁剪后写入失败: %v", err)
	}
	got, _ := os.ReadFile(path)
	if !strings.Contains(string(got), "b") {
		t.Fatalf("裁剪后的写入丢了:\n%s", string(got))
	}
	if strings.Contains(string(got), "a") {
		t.Fatalf("过期行没被裁掉:\n%s", string(got))
	}
}

func TestTrimMissingFileIsNoop(t *testing.T) {
	f := &File{path: filepath.Join(t.TempDir(), "none.log")}
	if err := f.Trim(time.Hour, time.Now()); err != nil {
		t.Fatalf("文件不存在时不应报错: %v", err)
	}
}
