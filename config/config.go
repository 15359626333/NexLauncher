// Package config 负责 NexLauncher 的数据目录与设置持久化。
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

const DirMarker = ".nexlauncher-portable"

// Config 是启动器的全部运行期配置（settings.json）。
type Config struct {
	MaxWorkers     int               `json:"max_workers"`
	DownloadSource string            `json:"download_source"` // official | bmclapi
	MicrosoftClientID string         `json:"microsoft_client_id"`
	Instance       string            `json:"instance"`
	DefaultRAM     int               ` json:"default_ram"`
	JavaPath       string            `json:"java_path"`
	GameDir        string            `json:"game_dir"`
	ExtraJvmArgs   string            `json:"extra_jvm_args"`
	Accounts       []Account         `json:"accounts"`
	CurrentAccount string            `json:"current_account"`
}

// Account 支持微软正式账号与离线账号。
type Account struct {
	ID        string `json:"id"`
	Type      string `json:"type"` // microsoft | offline
	Name      string `json:"name"`
	Password  string `json:"password,omitempty"`
	Token     string `json:"token,omitempty"`
	Refresh   string `json:"refresh,omitempty"`
	UUID      string `json:"uuid,omitempty"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
}

// Valid 判断账号令牌是否仍可用。
func (a *Account) Valid() bool {
	if a.Type == "offline" {
		return a.Name != ""
	}
	return a.Token != "" && a.ExpiresAt > time.Now().Unix()
}

// Env 描述启动器的运行环境（数据目录、缓存目录）。
type Env struct {
	DataDir  string
	Versions string
	Cache    string
	Logs     string
	Config   *Config
	Portable bool
}

// Discover 定位数据目录：exe 同级存在便携标记时使用便携模式，否则用 %APPDATA%/NexLauncher。
func Discover() *Env {
	exe, err := os.Executable()
	if err != nil {
		exe, _ = os.Getwd()
	}
	dir := filepath.Dir(exe)
	portable := false
	if st, err := os.Stat(filepath.Join(dir, DirMarker)); err == nil && !st.IsDir() {
		portable = true
	}
	data := filepath.Join(dir, ".nexlauncher")
	if !portable {
		if base, err := os.UserConfigDir(); err == nil {
			data = filepath.Join(base, "NexLauncher")
		} else if home, err := os.UserHomeDir(); err == nil {
			data = filepath.Join(home, ".nexlauncher")
		}
	}
	env := &Env{
		DataDir:  data,
		Versions: filepath.Join(data, "versions"),
		Cache:    filepath.Join(data, "cache"),
		Logs:     filepath.Join(data, "logs"),
		Portable: portable,
	}
	_ = os.MkdirAll(env.Versions, 0o755)
	_ = os.MkdirAll(env.Cache, 0o755)
	_ = os.MkdirAll(env.Logs, 0o755)
	env.Config = env.Load()
	return env
}

func (e *Env) settingsPath() string { return filepath.Join(e.DataDir, "settings.json") }

// Load 读取设置，缺失或损坏时返回默认值。
func (e *Env) Load() *Config {
	c := Default()
	b, err := os.ReadFile(e.settingsPath())
	if err != nil {
		return c
	}
	_ = json.Unmarshal(b, c)
	if c.MaxWorkers <= 0 {
		c.MaxWorkers = 8
	}
	if c.DefaultRAM <= 0 {
		c.DefaultRAM = 4096
	}
	if c.DownloadSource == "" {
		c.DownloadSource = "official"
	}
	return c
}

// Save 写回设置。
func (e *Env) Save() error {
	b, _ := json.MarshalIndent(e.Config, "", "  ")
	return os.WriteFile(e.settingsPath(), b, 0o644)
}

// Default 返回默认配置。
func Default() *Config {
	return &Config{
		MaxWorkers:     8,
		DownloadSource: "official",
		DefaultRAM:     4096,
	}
}

// VersionDir 是某个游戏版本的安装目录。
func (e *Env) VersionDir(id string) string { return filepath.Join(e.Versions, id) }

// InstanceDir 是游戏实例目录。
func (e *Env) InstanceDir() string {
	if e.Config.Instance != "" {
		return e.Config.Instance
	}
	return filepath.Join(e.DataDir, "games", "default")
}

// NewID 生成短随机 ID，用于任务与账号。
func NewID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "000000000000"
	}
	return hex.EncodeToString(b)
}
