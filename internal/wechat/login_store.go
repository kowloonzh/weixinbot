package wechat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Account 是登录后保存的凭据。
type Account struct {
	BaseURL   string `json:"baseUrl"`
	Token     string `json:"token"`
	AccountID string `json:"accountId"`
	UserID    string `json:"userId,omitempty"`
	SavedAt   string `json:"savedAt,omitempty"`
}

// SaveAccount 把凭据写到 path（0600，自动建目录）。
func SaveAccount(path string, a *Account) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if a.SavedAt == "" {
		a.SavedAt = time.Now().UTC().Format(time.RFC3339)
	}
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
