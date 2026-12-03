// Package auth 提供微软正式登录（设备码流程）与离线账号。
package auth

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"nexlauncher/config"
)

// 默认使用社区公开的启动器客户端 ID，可在设置里替换为自己的 Azure 应用。
const defaultClientID = "9082a568-a8fb-456f-bc95-64bf9a8a70d4"

var endpoints = struct {
	DeviceCode string
	Token      string
	XBL        string
	XSTS       string
	MCLogin    string
	MCAuth     string
	Profile    string
	Entitlement string
}{
	DeviceCode:  "https://login.microsoftonline.com/consumers/oauth2/v2.0/devicecode",
	Token:       "https://login.microsoftonline.com/consumers/oauth2/v2.0/token",
	XBL:         "https://user.auth.xboxlive.com/user/authenticate",
	XSTS:        "https://xsts.auth.xboxlive.com/xsts/authorize",
	MCLogin:     "https://api.minecraftservices.com/authentication/login_with_xbox",
	MCAuth:      "https://api.minecraftservices.com/minecraft/entitlements",
	Profile:     "https://api.minecraftservices.com/minecraft/profile",
	Entitlement: "https://api.minecraftservices.com/entitlements/mcstore",
}

// Device 是一次设备码登录会话。
type Device struct {
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
	DeviceCode      string `json:"device_code"`

	clientID string
	hc       *http.Client
}

// BeginDevice 申请设备码。
func BeginDevice(ctx context.Context, clientID string) (*Device, error) {
	if clientID == "" {
		clientID = defaultClientID
	}
	form := url.Values{"client_id": {clientID}, "scope": {"XboxLive.signin offline_access"}}
	resp, err := postForm(ctx, http.DefaultClient, endpoints.DeviceCode, form)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, fmt.Errorf("申请设备码失败 HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var d Device
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return nil, err
	}
	d.clientID = clientID
	d.hc = &http.Client{Timeout: 30 * time.Second}
	if d.Interval <= 0 {
		d.Interval = 5
	}
	return &d, nil
}

// Wait 轮询直到用户在浏览器完成授权，返回完整账号。
func (d *Device) Wait(ctx context.Context) (*config.Account, error) {
	deadline := time.Now().Add(time.Duration(d.ExpiresIn) * time.Second)
	if d.ExpiresIn <= 0 {
		deadline = time.Now().Add(15 * time.Minute)
	}
	for {
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("设备码已过期，请重新发起登录")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(d.Interval) * time.Second):
		}
		form := url.Values{
			"grant_type":   {"urn:ietf:params:oauth:grant-type:device_code"},
			"client_id":    {d.clientID},
			"device_code":  {d.DeviceCode},
		}
		resp, err := postForm(ctx, d.hc, endpoints.Token, form)
		if err != nil {
			return nil, err
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		var tr map[string]any
		_ = json.Unmarshal(b, &tr)
		if resp.StatusCode != http.StatusOK {
			if e, _ := tr["error"].(string); e == "authorization_pending" || e == "slow_down" {
				continue
			}
			return nil, fmt.Errorf("登录被拒绝：%s", strings.TrimSpace(string(b)))
		}
		at, _ := tr["access_token"].(string)
		rt, _ := tr["refresh_token"].(string)
		if at == "" {
			return nil, fmt.Errorf("未返回 access_token")
		}
		return MicrosoftAccount(ctx, d.hc, at, rt)
	}
}

// QuickCheck 单次检查设备码授权状态（供界面轮询，不阻塞等待）。
// 返回 (nil, nil) 表示仍在等待用户授权。
func (d *Device) QuickCheck(ctx context.Context) (*config.Account, error) {
	form := url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"client_id":   {d.clientID},
		"device_code": {d.DeviceCode},
	}
	hc := d.hc
	if hc == nil {
		hc = &http.Client{Timeout: 8 * time.Second}
		d.hc = hc
	}
	resp, err := postForm(ctx, hc, endpoints.Token, form)
	if err != nil {
		return nil, err
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	var tr map[string]any
	_ = json.Unmarshal(b, &tr)
	if resp.StatusCode != http.StatusOK {
		e, _ := tr["error"].(string)
		if e == "authorization_pending" || e == "slow_down" {
			return nil, nil
		}
		return nil, fmt.Errorf("登录失败：%s", friendlyErr(e, b))
	}
	at, _ := tr["access_token"].(string)
	rt, _ := tr["refresh_token"].(string)
	if at == "" {
		return nil, fmt.Errorf("未返回 access_token")
	}
	return MicrosoftAccount(ctx, hc, at, rt)
}

func friendlyErr(code string, body []byte) string {
	switch code {
	case "access_denied":
		return "你在浏览器中取消了授权"
	case "expired_token", "code_expired":
		return "设备码已过期，请重新发起登录"
	case "":
		return strings.TrimSpace(string(body))
	}
	return code
}

// MicrosoftAccount 用 MS token 换 Minecraft token 与档案。
func MicrosoftAccount(ctx context.Context, hc *http.Client, access, refresh string) (*config.Account, error) {
	xbl, err := xblToken(ctx, hc, access)
	if err != nil {
		return nil, err
	}
	xui, uhs, err := xstsToken(ctx, hc, xbl)
	if err != nil {
		return nil, err
	}
	mc, err := mcToken(ctx, hc, uhs, xui)
	if err != nil {
		return nil, err
	}
	name, uid, err := mcProfile(ctx, hc, mc)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	return &config.Account{
		ID:        config.NewID(),
		Type:      "microsoft",
		Name:      name,
		Token:     mc,
		Refresh:   refresh,
		UUID:      uid,
		ExpiresAt: now + 86400,
	}, nil
}

func xblToken(ctx context.Context, hc *http.Client, access string) (string, error) {
	body := map[string]any{
		"Properties": map[string]string{"AuthMethod": "RPS", "SiteName": "user.auth.xboxlive.com", "RpsTicket": "d=" + access},
		"RelyingParty": "http://auth.xboxlive.com",
		"TokenType":    "JWT",
	}
	var out struct {
		Token   string `json:"Token"`
		Display struct {
			XUI []struct {
				UHSCardId string `json:"uhs"`
			} `json:"xui"`
		} `json:"DisplayClaims"`
	}
	if err := postJSON(ctx, hc, endpoints.XBL, body, &out); err != nil {
		return "", fmt.Errorf("Xbox Live 认证失败：%w", err)
	}
	return out.Token, nil
}

func xstsToken(ctx context.Context, hc *http.Client, xbl string) (string, string, error) {
	body := map[string]any{
		"Properties":   map[string]any{"SandboxId": "RETAIL", "UserTokens": []string{xbl}},
		"RelyingParty": "rp://api.minecraftservices.com/",
		"TokenType":    "JWT",
	}
	var out struct {
		Token   string `json:"Token"`
		Error   string `json:"XErr"`
		Display struct {
			XUI []struct {
				UHSCardId string `json:"uhs"`
			} `json:"xui"`
		} `json:"DisplayClaims"`
	}
	if err := postJSON(ctx, hc, endpoints.XSTS, body, &out); err != nil {
		return "", "", fmt.Errorf("XSTS 授权失败：%w", err)
	}
	if out.Token == "" {
		switch out.Error {
		case "2148916233":
			return "", "", fmt.Errorf("该微软账号没有 Xbox 档案，请先在 xbox.com 完成注册")
		case "2148916236":
			return "", "", fmt.Errorf("该账号因年龄限制无法使用 Xbox 服务，请调整家庭设置")
		}
		return "", "", fmt.Errorf("XSTS 返回空 token")
	}
	uhs := ""
	if len(out.Display.XUI) > 0 {
		uhs = out.Display.XUI[0].UHSCardId
	}
	return out.Token, uhs, nil
}

func mcToken(ctx context.Context, hc *http.Client, uhs, xui string) (string, error) {
	body := map[string]string{"identityToken": fmt.Sprintf("XBL3.0 x=%s;%s", uhs, xui)}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := postJSON(ctx, hc, endpoints.MCLogin, body, &out); err != nil {
		return "", fmt.Errorf("Minecraft 登录失败：%w", err)
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("Minecraft 未返回 access_token")
	}
	return out.AccessToken, nil
}

func mcProfile(ctx context.Context, hc *http.Client, mc string) (string, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoints.Profile, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+mc)
	resp, err := hc.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound {
			return "", "", fmt.Errorf("该账号未购买 Minecraft 正式版")
		}
		return "", "", fmt.Errorf("获取档案失败 HTTP %d", resp.StatusCode)
	}
	var p struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return "", "", err
	}
	if p.Name == "" {
		return "", "", fmt.Errorf("档案为空")
	}
	return p.Name, formatUUID(p.ID), nil
}

// HasEntitlement 检查是否购买正式版。
func HasEntitlement(ctx context.Context, hc *http.Client, mc string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoints.Entitlement, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+mc)
	resp, err := hc.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var out struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out)
	for _, it := range out.Items {
		if it.Name == "minecraftJava" {
			return true, nil
		}
	}
	return len(out.Items) > 0, nil
}

// Offline 生成离线账号（本地游玩/离线服务器）。
func Offline(name string) (*config.Account, error) {
	name = strings.TrimSpace(name)
	if len(name) < 1 || len(name) > 16 {
		return nil, fmt.Errorf("游戏名长度需为 1-16 个字符")
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_') {
			return nil, fmt.Errorf("游戏名只能包含字母、数字与下划线")
		}
	}
	return &config.Account{
		ID:   config.NewID(),
		Type: "offline",
		Name: name,
		UUID: OfflineUUID(name),
	}, nil
}

// OfflineUUID 复刻 Mojang 的离线 UUID 算法（md5(offlinename:<name>) 转 version 3）。
func OfflineUUID(name string) string {
	sum := md5.Sum([]byte("OfflinePlayer:" + name))
	sum[6] = (sum[6] & 0x0f) | 0x30
	sum[8] = (sum[8] & 0x3f) | 0x80
	h := fmt.Sprintf("%032x", sum)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func formatUUID(s string) string {
	s = strings.ReplaceAll(s, "-", "")
	if len(s) != 32 {
		return s
	}
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
}

func postForm(ctx context.Context, hc *http.Client, u string, form url.Values) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "NexLauncher/1.0")
	return hc.Do(req)
}

func postJSON(ctx context.Context, hc *http.Client, u string, body any, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(string(b)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "NexLauncher/1.0")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return json.Unmarshal(data, out)
}
