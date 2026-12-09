// Package retain 维护「只保留最近一段时间」的日志文件。
//
// 思路：日志按行带标准时间戳，
// 定期把过期的行裁掉。裁剪用临时文件 + rename，因此持有旧文件句柄的
// 进程还能继续写 —— File 包装成 io.Writer，裁剪后自动重新打开新文件。
package retain

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const layout = "2006/01/02 15:04:05"

// File 是一个会自我轮换的日志文件，可直接传给 log.New。
type File struct {
	mu   sync.Mutex
	path string
	f    *os.File
}

// Open 打开（或创建）日志文件，追加写。
func Open(path string) (*File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &File{path: path, f: f}, nil
}

// Write 实现 io.Writer。句柄可能因为裁剪被关掉，这里按需重开。
func (f *File) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.f == nil {
		nf, err := os.OpenFile(f.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return 0, err
		}
		f.f = nf
	}
	return f.f.Write(p)
}

// Close 关闭文件句柄。
func (f *File) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.f == nil {
		return nil
	}
	err := f.f.Close()
	f.f = nil
	return err
}

// Trim 丢掉 keep 之前的内容。now 由调用方传入，便于测试。
func (f *File) Trim(keep time.Duration, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	src, err := os.Open(f.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer src.Close()

	cutoff := now.Add(-keep)
	sc := bufio.NewScanner(src)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	tmp := f.path + ".trim"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(out)

	var started bool
	var lastTime time.Time
	for sc.Scan() {
		line := sc.Text()
		if t, ok := parseLine(line); ok {
			lastTime = t
			if !started && !t.Before(cutoff) {
				started = true
			}
		}
		// 没有时间戳的行跟随上一条的判定；裁剪点之前的整段都不要。
		if started || (!lastTime.IsZero() && !lastTime.Before(cutoff)) {
			if _, err := w.WriteString(line + "\n"); err != nil {
				out.Close()
				os.Remove(tmp)
				return err
			}
		}
	}
	if err := sc.Err(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := w.Flush(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}

	if err := os.Rename(tmp, f.path); err != nil {
		os.Remove(tmp)
		return err
	}
	// 旧句柄指向已被替换的 inode，关掉让下一次 Write 重开。
	if f.f != nil {
		_ = f.f.Close()
		f.f = nil
	}
	return nil
}

func parseLine(line string) (time.Time, bool) {
	if len(line) < len(layout) {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(layout, line[:len(layout)], time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// TrimLoop 每 interval 裁剪一次，直到 ctx 取消。
func (f *File) TrimLoop(ctxDone <-chan struct{}, keep, interval time.Duration, onErr func(error)) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctxDone:
			return
		case <-t.C:
			if err := f.Trim(keep, time.Now()); err != nil && onErr != nil {
				onErr(fmt.Errorf("裁剪日志失败: %w", err))
			}
		}
	}
}
