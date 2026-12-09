package wechat

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultBaseURL 是微信机器人通道的默认入口。
const DefaultBaseURL = "https://ilinkai.weixin.qq.com"

// BOT_TYPE 与官方实现一致。
const BOT_TYPE = "3"

// QRCode 是登录二维码信息。
type QRCode struct {
	// Qrcode 是轮询状态用的 key。
	Qrcode string
	// Content 是二维码内容（一个链接），扫码或直接打开都行。
	Content string
}

// QRStatus 是扫码状态。
type QRStatus struct {
	Status   string // wait | scaned | expired | confirmed
	BotToken string
	BaseURL  string
	BotID    string
	UserID   string
}

func getJSON(ctx context.Context, rawURL string, timeout time.Duration, extra map[string]string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "weixinbot/1.0")
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return data, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(data), 200))
	}
	return data, nil
}

// FetchLoginQRCode 申请登录二维码。baseURL 为空时用默认入口。
func FetchLoginQRCode(ctx context.Context, baseURL string) (*QRCode, error) {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	u := strings.TrimRight(baseURL, "/") + "/ilink/bot/get_bot_qrcode?bot_type=" + BOT_TYPE
	data, err := getJSON(ctx, u, 20*time.Second, nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Qrcode     string `json:"qrcode"`
		ImgContent string `json:"qrcode_img_content"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("解析二维码响应失败: %w: %s", err, truncate(string(data), 200))
	}
	if resp.Qrcode == "" {
		return nil, fmt.Errorf("服务端没有返回二维码: %s", truncate(string(data), 200))
	}
	return &QRCode{Qrcode: resp.Qrcode, Content: resp.ImgContent}, nil
}

// PollLoginStatus 查一次扫码状态。服务端会挂起连接，所以超时按 wait 处理。
func PollLoginStatus(ctx context.Context, baseURL, qrcode string) (*QRStatus, error) {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	u := strings.TrimRight(baseURL, "/") + "/ilink/bot/get_qrcode_status?qrcode=" + url.QueryEscape(qrcode)
	data, err := getJSON(ctx, u, 35*time.Second, map[string]string{"iLink-App-ClientVersion": "1"})
	if err != nil {
		if ctx.Err() != nil {
			return &QRStatus{Status: "wait"}, nil
		}
		// 长轮询超时也当作 wait
		if strings.Contains(err.Error(), "context deadline exceeded") || strings.Contains(err.Error(), "Client.Timeout") {
			return &QRStatus{Status: "wait"}, nil
		}
		return nil, err
	}
	var resp struct {
		Status   string `json:"status"`
		BotToken string `json:"bot_token"`
		BaseURL  string `json:"baseurl"`
		BotID    string `json:"ilink_bot_id"`
		UserID   string `json:"ilink_user_id"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("解析扫码状态失败: %w: %s", err, truncate(string(data), 200))
	}
	if resp.Status == "" {
		resp.Status = "wait"
	}
	return &QRStatus{
		Status: resp.Status, BotToken: resp.BotToken,
		BaseURL: resp.BaseURL, BotID: resp.BotID, UserID: resp.UserID,
	}, nil
}
