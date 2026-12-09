// Package store 持久化运行状态：长轮询的 sync buffer、各会话的 context token。
//
// 只存很小的一份 JSON，写入用临时文件 + rename，避免中途崩溃写坏。
package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// State 是需要跨重启保留的状态。
type State struct {
	// SyncBuf 是 getupdates 的游标，丢了会重复收到旧消息。
	SyncBuf string `json:"sync_buf"`
	// ContextTokens 按发送者保存最近一次会话 token，用于主动发消息。
	ContextTokens map[string]string `json:"context_tokens"`
	// Recent 是最近处理过的消息 key → 处理时间（unix 毫秒），用于跨重启去重。
	Recent map[string]int64 `json:"recent"`
	// LastSender 是最后一个发消息的人。bot 只做单聊，主动发消息（weixinbot-ctl send）
	// 就发给这个人。
	LastSender string `json:"last_sender"`
}

// Store 是 State 的内存 + 磁盘视图。
type Store struct {
	mu   sync.Mutex
	path string
	st   State
}

// Open 加载（或初始化）状态文件。
func Open(dir, name string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{path: filepath.Join(dir, name)}
	s.st = State{ContextTokens: map[string]string{}, Recent: map[string]int64{}}
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, &s.st); err != nil {
		// 状态坏了不至于让整个 bot 起不来：当作空状态继续。
		s.st = State{ContextTokens: map[string]string{}, Recent: map[string]int64{}}
		return s, nil
	}
	if s.st.ContextTokens == nil {
		s.st.ContextTokens = map[string]string{}
	}
	return s, nil
}

// SyncBuf 返回当前游标。
func (s *Store) SyncBuf() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.SyncBuf
}

// SetSyncBuf 更新游标并落盘。
func (s *Store) SetSyncBuf(buf string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if buf == "" || buf == s.st.SyncBuf {
		return nil
	}
	s.st.SyncBuf = buf
	return s.saveLocked()
}

// SetContextToken 记住某个发送者的会话 token。
func (s *Store) SetContextToken(userID, token string) error {
	if userID == "" || token == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.ContextTokens[userID] == token {
		return nil
	}
	s.st.ContextTokens[userID] = token
	return s.saveLocked()
}

// SeenOrMark 判断消息是否处理过；没处理过就标记为已处理。
//
// 去重必须持久化：长轮询游标回退或进程重启时，通道会重放旧消息，
// 只靠内存去重会重复注入 agent。超过 ttl 的记录会被清掉。
func (s *Store) SeenOrMark(key string, ttl time.Duration) bool {
	if key == "" {
		return false
	}
	now := time.Now()
	cutoff := now.Add(-ttl).UnixMilli()

	s.mu.Lock()
	defer s.mu.Unlock()
	if at, ok := s.st.Recent[key]; ok && at >= cutoff {
		return true
	}
	s.st.Recent[key] = now.UnixMilli()
	for k, at := range s.st.Recent {
		if at < cutoff {
			delete(s.st.Recent, k)
		}
	}
	if err := s.saveLocked(); err != nil {
		// 落盘失败不影响本次处理，只是下次可能重复
		return false
	}
	return false
}

// LastSender 返回最后一个发消息的人（可能为空）。
func (s *Store) LastSender() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.LastSender
}

// SetLastSender 记住最后一个发消息的人。
func (s *Store) SetLastSender(userID string) error {
	if userID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.LastSender == userID {
		return nil
	}
	s.st.LastSender = userID
	return s.saveLocked()
}

// ContextToken 返回某个发送者的会话 token（可能为空）。
func (s *Store) ContextToken(userID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.ContextTokens[userID]
}

func (s *Store) saveLocked() error {
	data, err := json.MarshalIndent(s.st, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
