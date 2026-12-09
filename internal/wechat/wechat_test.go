package wechat

import (
	"encoding/json"
	"testing"
)

func TestMessageText(t *testing.T) {
	raw := `{
		"from_user_id": "u1",
		"message_type": 1,
		"item_list": [
			{"type": 1, "text_item": {"text": "第一行"}},
			{"type": 2},
			{"type": 1, "text_item": {"text": "第二行"}}
		],
		"context_token": "ctx"
	}`
	var m Message
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got := m.Text(); got != "第一行\n第二行" {
		t.Fatalf("Text() = %q", got)
	}
	if m.FromUserID != "u1" || m.ContextToken != "ctx" {
		t.Fatalf("字段解析错误: %+v", m)
	}
}

func TestMessageTextEmpty(t *testing.T) {
	m := &Message{ItemList: []Item{{Type: 2}}}
	if got := m.Text(); got != "" {
		t.Fatalf("非文本消息应返回空串，得到 %q", got)
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("abcdef", 3); got != "abc…" {
		t.Fatalf("truncate = %q", got)
	}
	if got := truncate("ab", 3); got != "ab" {
		t.Fatalf("truncate 不应截断短串，得到 %q", got)
	}
}
