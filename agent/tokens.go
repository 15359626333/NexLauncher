// Package agent 提供 AI 接入层：软件内签发带权限范围（scope）的访问令牌，
// AI 客户端凭令牌调用本机 HTTP 接口驱动启动器。
//
// 安全设计：
//   - 令牌原文只在创建那一次返回，磁盘仅存 SHA-256 哈希
//   - 只监听 127.0.0.1，绝不绑定公网地址
//   - 每个接口都要校验 scope，不足返回 403
//   - 任何接口都不返回账号访问令牌（一律脱敏）
//   - 每个令牌独立限流，防止脚本失控刷接口
package agent

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"nexlauncher/config"
)

// Scope 是一个权限范围标识。
type Scope string

// 支持的权限范围（从安全到危险递增）。
const (
	ScopeRead     Scope = "read"     // 只读：状态、版本列表、任务、模组列表、日志
	ScopeInstall  Scope = "install"  // 下载与安装：游戏版本、Java、加载器、模组
	ScopeLaunch   Scope = "launch"   // 启动/结束游戏、生成启动命令
	ScopeAccount  Scope = "account"  // 管理账号（新增离线、切换、发起登录）
	ScopeConfig   Scope = "config"   // 修改设置项
	ScopeDelete   Scope = "delete"   // 删除：卸载版本、删除模组文件
	ScopeToken    Scope = "token"    // 预留：不允许通过远程接口签发令牌
)

// AllScopes 是可授予的全部范围。
var AllScopes = []Scope{ScopeRead, ScopeInstall, ScopeLaunch, ScopeAccount, ScopeConfig, ScopeDelete}

// ScopeInfo 是面向 AI 说明每个范围含义的结构。
type ScopeInfo struct {
	Scope       Scope  `json:"scope"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Risky       bool   `json:"risky"`
}

// ScopeDocs 返回各范围的说明，供 /capabilities 输出。
func ScopeDocs() []ScopeInfo {
	return []ScopeInfo{
		{ScopeRead, "只读", "查询状态、版本列表、本地已装、任务进度、模组列表、游戏日志", false},
		{ScopeInstall, "下载安装", "安装游戏版本、Java 运行时、模组加载器、下载模组（会写入磁盘并联网）", false},
		{ScopeLaunch, "启动控制", "启动游戏、结束游戏进程、生成启动命令预览", true},
		{ScopeAccount, "账号管理", "添加离线账号、切换当前账号、发起微软登录（仍需人在浏览器完成）", true},
		{ScopeConfig, "配置修改", "修改下载源、并发数、内存、Java 路径、实例目录等设置", true},
		{ScopeDelete, "删除", "卸载游戏版本、删除模组文件（不可逆）", true},
	}
}

// Preset 是常用组合。
var Preset = map[string][]Scope{
	"readonly":  {ScopeRead},
	"manage":    {ScopeRead, ScopeInstall},
	"full-play": {ScopeRead, ScopeInstall, ScopeLaunch, ScopeAccount},
	"admin":     {ScopeRead, ScopeInstall, ScopeLaunch, ScopeAccount, ScopeConfig, ScopeDelete},
}

// PresetNames 返回预置名（排序）。
func PresetNames() []string {
	var out []string
	for k := range Preset {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Token 是一条已签发的访问令牌。
type Token struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Scopes   []Scope   `json:"scopes"`
	KeyHash  string    `json:"key_hash"`
	Prefix   string    `json:"prefix"` // 前 12 位，用于界面辨识
	Created  time.Time `json:"created"`
	Expires  time.Time `json:"expires,omitempty"`
	Revoked  bool      `json:"revoked"`
	LastUse  time.Time `json:"last_use,omitempty"`
	UseCount int       `json:"use_count"`
	Note     string    `json:"note,omitempty"`
}

// Store 是令牌仓库（data/agent-tokens.json）。
type Store struct {
	path  string
	mu    sync.Mutex
	Tokens []*Token `json:"tokens"`
	// Port 是 AI 接口监听端口；0 表示随机端口
	Port int `json:"port"`
	// Enabled 关闭时不启动 AI 接口
	Enabled bool `json:"enabled"`
}

// OpenStore 读取或初始化令牌仓库。
func OpenStore(env *config.Env) *Store {
	s := &Store{path: filepath.Join(env.DataDir, "agent-tokens.json")}
	b, err := os.ReadFile(s.path)
	if err == nil {
		_ = json.Unmarshal(b, s)
	}
	if s.Port == 0 {
		s.Port = DefaultPort
	}
	if s.Tokens == nil {
		s.Tokens = []*Token{}
	}
	return s
}

// DefaultPort 是 AI 接口的默认端口。
const DefaultPort = 38484

// Save 持久化令牌仓库（权限 0600）。
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Issue 签发新令牌，返回令牌对象与明文 key（明文仅此一次可见）。
func (s *Store) Issue(name string, scopes []Scope, validDays int) (*Token, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "AI 访问令牌"
	}
	if len(name) > 40 {
		return nil, "", fmt.Errorf("令牌名称过长（最多 40 字符）")
	}
	sc, err := NormalizeScopes(scopes)
	if err != nil {
		return nil, "", err
	}
	key, err := newKey()
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256([]byte(key))
	t := &Token{
		ID:      config.NewID(),
		Name:    name,
		Scopes:  sc,
		KeyHash: hex.EncodeToString(sum[:]),
		Prefix:  safePrefix(key),
		Created: time.Now(),
	}
	if validDays > 0 {
		t.Expires = time.Now().AddDate(0, 0, validDays)
	}
	s.mu.Lock()
	s.Tokens = append(s.Tokens, t)
	s.mu.Unlock()
	return t, key, nil
}

// NormalizeScopes 校验并补全 scope（授予 delete/config 时自动带上 read）。
func NormalizeScopes(in []Scope) ([]Scope, error) {
	if len(in) == 0 {
		return nil, fmt.Errorf("至少需要一个权限范围")
	}
	set := map[Scope]bool{}
	for _, s := range in {
		s = Scope(strings.ToLower(strings.TrimSpace(string(s))))
		if s == "all" || s == "*" {
			set[ScopeRead] = true
			continue
		}
		found := false
		for _, v := range AllScopes {
			if v == s {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("未知权限范围 %q（可用：%s）", s, joinScopes(AllScopes))
		}
		set[s] = true
	}
	// 任何写操作都依赖读接口
	if len(set) > 0 {
		set[ScopeRead] = true
	}
	out := make([]Scope, 0, len(set))
	for _, v := range AllScopes {
		if set[v] {
			out = append(out, v)
		}
	}
	return out, nil
}

func joinScopes(in []Scope) string {
	s := make([]string, 0, len(in))
	for _, x := range in {
		s = append(s, string(x))
	}
	return strings.Join(s, ", ")
}

// Allow 判断令牌是否具备某权限。
func (t *Token) Allow(want Scope) bool {
	if t == nil || t.Revoked {
		return false
	}
	if !t.Expires.IsZero() && time.Now().After(t.Expires) {
		return false
	}
	for _, s := range t.Scopes {
		if s == want {
			return true
		}
	}
	return false
}

// Expired 判断是否过期。
func (t *Token) Expired() bool {
	return !t.Expires.IsZero() && time.Now().After(t.Expires)
}

// Live 判断令牌是否可用。
func (t *Token) Live() bool { return t != nil && !t.Revoked && !t.Expired() }

// HasAny 判断是否至少有一条可用令牌。
func (s *Store) HasAny() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.Tokens {
		if t.Live() {
			return true
		}
	}
	return false
}

// List 返回令牌（已脱敏，不含哈希）。
func (s *Store) List() []*Token {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Token, 0, len(s.Tokens))
	for _, t := range s.Tokens {
		cp := *t
		cp.KeyHash = ""
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out
}

// Revoke 撤销令牌。
func (s *Store) Revoke(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.Tokens {
		if t.ID == id {
			t.Revoked = true
			return nil
		}
	}
	return fmt.Errorf("找不到令牌 %s", id)
}

// Delete 彻底移除令牌记录。
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, t := range s.Tokens {
		if t.ID == id {
			s.Tokens = append(s.Tokens[:i], s.Tokens[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("找不到令牌 %s", id)
}

// Rename 修改令牌名称与备注。
func (s *Store) Rename(id, name, note string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.Tokens {
		if t.ID == id {
			if strings.TrimSpace(name) != "" {
				t.Name = strings.TrimSpace(name)
			}
			t.Note = strings.TrimSpace(note)
			return nil
		}
	}
	return fmt.Errorf("找不到令牌 %s", id)
}

// Resize 调整令牌的权限范围。
func (s *Store) Resize(id string, scopes []Scope) error {
	sc, err := NormalizeScopes(scopes)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.Tokens {
		if t.ID == id {
			t.Scopes = sc
			return nil
		}
	}
	return fmt.Errorf("找不到令牌 %s", id)
}

// Find 按 ID 查找（脱敏副本）。
func (s *Store) Find(id string) (*Token, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.Tokens {
		if t.ID == id {
			cp := *t
			cp.KeyHash = ""
			return &cp, true
		}
	}
	return nil, false
}

// Authenticate 校验明文 key，成功返回令牌并记录使用次数。
func (s *Store) Authenticate(key string) (*Token, bool) {
	key = strings.TrimSpace(key)
	if len(key) < 20 {
		return nil, false
	}
	sum := sha256.Sum256([]byte(key))
	got := hex.EncodeToString(sum[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.Tokens {
		if t.Revoked || t.Expired() || t.KeyHash == "" {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(t.KeyHash)) == 1 {
			t.UseCount++
			t.LastUse = time.Now()
			return t, true
		}
	}
	return nil, false
}

// Touch 定期落盘使用计数。
func (s *Store) Touch() { _ = s.Save() }

func newKey() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成随机令牌失败：%w", err)
	}
	return "nex_" + base64.RawURLEncoding.EncodeToString(b), nil
}

func safePrefix(k string) string {
	if len(k) <= 12 {
		return k
	}
	return k[:12] + "…"
}
