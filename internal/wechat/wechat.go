// Package wechat 实现微信「机器人通道」的最小客户端。
//
// 协议来自微信对话开放平台 ilink 通道：
//
//	POST {baseURL}/ilink/bot/getupdates   长轮询取消息
//	POST {baseURL}/ilink/bot/sendmessage  发送消息
//
// 鉴权头：AuthorizationType: ilink_bot_token、Authorization: Bearer <token>、
// X-WECHAT-UIN（随机 uint32 的十进制字符串再做 base64）。
package wechat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// 通道版本号，与官方实现保持一致。
const ChannelVersion = "0.3.0"

// 消息类型。
const (
	MsgTypeUser = 1 // 用户发来的
	MsgTypeBot  = 2 // 机器人自己发的
)

// 消息状态：2 = 完成。
const MsgStateFinish = 2

// item 类型：1 = 文本。
const MsgItemText = 1

// errcode -14 表示长轮询的 sync session 过期，重置 buffer 重连即可。
const SyncSessionTimeout = -14

// Item 是消息里的一项内容，目前只处理文本。
type Item struct {
	Type     int `json:"type,omitempty"`
	TextItem *struct {
		Text string `json:"text,omitempty"`
	} `json:"text_item,omitempty"`
}

// Message 是通道传来的一条消息。
type Message struct {
	FromUserID   string `json:"from_user_id,omitempty"`
	ToUserID     string `json:"to_user_id,omitempty"`
	ClientID     string `json:"client_id,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	MessageType  int    `json:"message_type,omitempty"`
	MessageState int    `json:"message_state,omitempty"`
	ItemList     []Item `json:"item_list,omitempty"`
	ContextToken string `json:"context_token,omitempty"`
	CreateTimeMs int64  `json:"create_time_ms,omitempty"`
}

// Text 返回消息里的纯文本（多项文本会拼接，非文本项忽略）。
func (m *Message) Text() string {
	var b strings.Builder
	for _, it := range m.ItemList {
		if it.Type == MsgItemText && it.TextItem != nil {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(it.TextItem.Text)
		}
	}
	return strings.TrimSpace(b.String())
}

// Updates 是 getupdates 的响应。
type Updates struct {
	Ret      int       `json:"ret,omitempty"`
	Errcode  int       `json:"errcode,omitempty"`
	Errmsg   string    `json:"errmsg,omitempty"`
	Msgs     []Message `json:"msgs,omitempty"`
	UpdBuf   string    `json:"get_updates_buf,omitempty"`
	RawExtra string    `json:"-"`
}

// Client 是通道 HTTP 客户端。
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

// New 创建客户端。baseURL 形如 https://ilinkai.weixin.qq.com（结尾斜杠可有可无）。
func New(baseURL, token string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		HTTP:    &http.Client{Timeout: 60 * time.Second},
	}
}

func randomUIN() string {
	var n uint32
	_ = binary.Read(rand.Reader, binary.BigEndian, &n)
	return base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%d", n)))
}

func (c *Client) post(ctx context.Context, endpoint string, payload any, timeout time.Duration) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, c.BaseURL+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("AuthorizationType", "ilink_bot_token")
	req.Header.Set("X-WECHAT-UIN", randomUIN())
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return data, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(data), 300))
	}
	return data, nil
}

// GetUpdates 长轮询。buf 是上次返回的 get_updates_buf，首次传空。
// timeout 建议 35s 左右；到点没消息时服务端返回空 msgs 和原 buf。
func (c *Client) GetUpdates(ctx context.Context, buf string, timeout time.Duration) (*Updates, error) {
	payload := map[string]any{
		"get_updates_buf": buf,
		"base_info":       map[string]string{"channel_version": ChannelVersion},
	}
	data, err := c.post(ctx, "/ilink/bot/getupdates", payload, timeout+10*time.Second)
	if err != nil {
		return nil, err
	}
	var resp Updates
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("解析 getupdates 响应失败: %w: %s", err, truncate(string(data), 300))
	}
	if resp.UpdBuf == "" {
		resp.UpdBuf = buf
	}
	if resp.Errcode != 0 {
		return &resp, fmt.Errorf("getupdates errcode=%d errmsg=%s", resp.Errcode, resp.Errmsg)
	}
	return &resp, nil
}

// SendText 发送一条文本消息。contextToken 取自收到的那条消息（用于回复同一会话）。
func (c *Client) SendText(ctx context.Context, toUserID, contextToken, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	payload := map[string]any{
		"msg": map[string]any{
			"from_user_id":  "",
			"to_user_id":    toUserID,
			"client_id":     newClientID(),
			"message_type":  MsgTypeBot,
			"message_state": MsgStateFinish,
			"item_list":     []map[string]any{{"type": MsgItemText, "text_item": map[string]string{"text": text}}},
			"context_token": contextToken,
		},
		"base_info": map[string]string{"channel_version": ChannelVersion},
	}
	data, err := c.post(ctx, "/ilink/bot/sendmessage", payload, 15*time.Second)
	if err != nil {
		return err
	}
	var resp struct {
		Ret     int    `json:"ret"`
		Errcode int    `json:"errcode"`
		Errmsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return fmt.Errorf("解析 sendmessage 响应失败: %w: %s", err, truncate(string(data), 300))
	}
	if resp.Errcode != 0 || resp.Ret != 0 {
		return fmt.Errorf("sendmessage 失败: ret=%d errcode=%d errmsg=%s", resp.Ret, resp.Errcode, resp.Errmsg)
	}
	return nil
}

func newClientID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x", b)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// 打字指示状态：1 = 正在输入，2 = 取消。
const (
	TypingStart  = 1
	TypingCancel = 2
)

// TypingTicket 取某个用户会话的 typing ticket（用于发「正在输入」）。
// ticket 有有效期，建议缓存一小时左右。
func (c *Client) TypingTicket(ctx context.Context, userID, contextToken string) (string, error) {
	payload := map[string]any{"ilink_user_id": userID}
	if contextToken != "" {
		payload["context_token"] = contextToken
	}
	data, err := c.post(ctx, "/ilink/bot/getconfig", payload, 10*time.Second)
	if err != nil {
		return "", err
	}
	var resp struct {
		Ret          int    `json:"ret"`
		TypingTicket string `json:"typing_ticket"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return "", fmt.Errorf("解析 getconfig 响应失败: %w", err)
	}
	if resp.Ret != 0 {
		return "", fmt.Errorf("getconfig ret=%d", resp.Ret)
	}
	return resp.TypingTicket, nil
}

// SendTyping 发/取消「正在输入」指示。失败只返回错误，调用方按尽力而为处理。
func (c *Client) SendTyping(ctx context.Context, userID, ticket string, status int) error {
	if ticket == "" {
		return nil
	}
	payload := map[string]any{
		"ilink_user_id": userID,
		"typing_ticket": ticket,
		"status":        status,
	}
	data, err := c.post(ctx, "/ilink/bot/sendtyping", payload, 10*time.Second)
	if err != nil {
		return err
	}
	var resp struct {
		Ret    int    `json:"ret"`
		Errmsg string `json:"errmsg"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return fmt.Errorf("解析 sendtyping 响应失败: %w", err)
	}
	if resp.Ret != 0 {
		return fmt.Errorf("sendtyping ret=%d errmsg=%s", resp.Ret, resp.Errmsg)
	}
	return nil
}
