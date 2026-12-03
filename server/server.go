// Package server 管理 Minecraft 服务端：查询官方服务端下载、启动/停止、
// 同意 EULA、以及 Java 版服务器状态探测（Server List Ping 协议）。
package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"nexlauncher/config"
	"nexlauncher/dl"
	"nexlauncher/task"
	"nexlauncher/version"
)

// Status 是一次服务器探测结果。
type Status struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Online     bool   `json:"online"`
	LatencyMs  int64  `json:"latency_ms"`
	Version    string `json:"version,omitempty"`
	Protocol   int    `json:"protocol,omitempty"`
	PlayersOn  int    `json:"players_online"`
	PlayersMax int    `json:"players_max"`
	MOTD       string `json:"motd,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Ping 执行 Server List Ping（1.7+ 协议）。
func Ping(host string, port int, timeout time.Duration) (*Status, error) {
	if port == 0 {
		port = 25565
	}
	st := &Status{Host: host, Port: port}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	start := time.Now()
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		st.Error = "连接失败：" + err.Error()
		return st, nil
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	// handshake: 0x00, protocol(-1), host, port, next=1
	var hs bytes.Buffer
	writeVarint(&hs, 0)
	writeVarint(&hs, -1) // 用 -1（0xFFFFFFFF）让服务端回真实版本
	writeString(&hs, host)
	binary.Write(&hs, binary.BigEndian, uint16(port))
	hs.WriteByte(1)
	var packet bytes.Buffer
	writeVarint(&packet, int64(hs.Len()))
	packet.Write(hs.Bytes())
	if _, err := conn.Write(packet.Bytes()); err != nil {
		st.Error = "发送握手失败：" + err.Error()
		return st, nil
	}
	// request: 0x00 空包
	if _, err := conn.Write([]byte{0x01, 0x00}); err != nil {
		st.Error = "发送请求失败：" + err.Error()
		return st, nil
	}
	// response: varint 长度 + varint 包ID + varint JSON长度 + JSON
	br := bufio.NewReader(conn)
	pLen, err := readVarint(br)
	if err != nil {
		st.Error = "读取响应失败（可能不是 Minecraft Java 服务器）：" + err.Error()
		return st, nil
	}
	if pLen <= 0 || pLen > 1<<22 {
		st.Error = "响应长度异常"
		return st, nil
	}
	buf := make([]byte, pLen)
	if _, err := io.ReadFull(br, buf); err != nil {
		st.Error = "读取响应体失败：" + err.Error()
		return st, nil
	}
	r := bytes.NewReader(buf)
	if _, err := readVarint(r); err != nil { // 包 ID
		st.Error = "响应格式错误"
		return st, nil
	}
	jLen, err := readVarint(r)
	if err != nil || jLen <= 0 || int64(r.Len()) < jLen {
		st.Error = "响应格式错误"
		return st, nil
	}
	jb := make([]byte, jLen)
	r.Read(jb)
	var resp struct {
		Version struct {
			Name     string `json:"name"`
			Protocol int    `json:"protocol"`
		} `json:"version"`
		Players struct {
			Online int `json:"online"`
			Max    int `json:"max"`
		} `json:"players"`
		Description any `json:"description"`
	}
	if err := json.Unmarshal(jb, &resp); err != nil {
		st.Error = "解析状态 JSON 失败"
		return st, nil
	}
	st.Online = true
	st.LatencyMs = time.Since(start).Milliseconds()
	st.Version = resp.Version.Name
	st.Protocol = resp.Version.Protocol
	st.PlayersOn = resp.Players.Online
	st.PlayersMax = resp.Players.Max
	st.MOTD = flattenMotd(resp.Description)
	return st, nil
}

// flattenMotd 把字符串或 chat 组件树压平成纯文本。
func flattenMotd(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(stripColor(t))
	case map[string]any:
		var b strings.Builder
		if s, _ := t["text"].(string); s != "" {
			b.WriteString(s)
		}
		if extra, ok := t["extra"].([]any); ok {
			for _, e := range extra {
				b.WriteString(flattenMotd(e))
			}
		}
		return strings.TrimSpace(stripColor(b.String()))
	case []any:
		var b strings.Builder
		for _, e := range t {
			b.WriteString(flattenMotd(e))
		}
		return strings.TrimSpace(stripColor(b.String()))
	}
	return ""
}

func stripColor(s string) string {
	var b strings.Builder
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		if rs[i] == '§' && i+1 < len(rs) {
			i++
			continue
		}
		b.WriteRune(rs[i])
	}
	return b.String()
}

func writeVarint(w io.Writer, v int64) {
	var buf [5]byte
	n := binary.PutUvarint(buf[:], uint64(v))
	w.Write(buf[:n])
}

func readVarint(r io.ByteReader) (int64, error) {
	v, err := binary.ReadUvarint(r)
	return int64(v), err
}

func writeString(w io.Writer, s string) {
	writeVarint(w, int64(len(s)))
	io.WriteString(w, s)
}

// Download 下载官方服务端 jar。
func Download(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, id, dest string) (string, error) {
	if err := version.ValidateID(id); err != nil {
		return "", err
	}
	if dest == "" {
		dest = filepath.Join(env.DataDir, "servers", id)
	}
	jar := filepath.Join(dest, "server.jar")
	if dl.Verify(jar, "") && id != "" {
		tk.Logf("服务端已存在：%s", jar)
		return jar, nil
	}
	url, err := version.ServerURL(ctx, c, id)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return "", err
	}
	tk.Logf("下载 Minecraft %s 服务端…", id)
	if err := c.File(ctx, dl.Item{URL: url, Path: jar}, jar); err != nil {
		return "", fmt.Errorf("下载服务端失败：%w", err)
	}
	// eula.txt
	eula := filepath.Join(dest, "eula.txt")
	if _, err := os.Stat(eula); err != nil {
		content := "# 由 NexLauncher 生成。运行即代表你已阅读并同意 Minecraft EULA\n# https://account.mojang.com/documents/minecraft_eula\neula=false\n"
		_ = os.WriteFile(eula, []byte(content), 0o644)
		tk.Logf("已生成 eula.txt（需用户同意后才可开服）")
	}
	return jar, nil
}

// AcceptEULA 写入 eula=true（上层必须先获得用户明确同意）。
func AcceptEULA(dest string) error {
	return os.WriteFile(filepath.Join(dest, "eula.txt"),
		[]byte("eula=true\n"), 0o644)
}

// EULAReady 判断是否已同意 EULA。
func EULAReady(dest string) bool {
	b, err := os.ReadFile(filepath.Join(dest, "eula.txt"))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		kv := strings.SplitN(strings.TrimSpace(line), "=", 2)
		if len(kv) == 2 && kv[0] == "eula" && strings.EqualFold(kv[1], "true") {
			return true
		}
	}
	return false
}

// Run 启动服务端进程。
func Run(ctx context.Context, javaPath, dest string, ram int, onLine func(string)) (*exec.Cmd, error) {
	jar := filepath.Join(dest, "server.jar")
	if !fileOK(jar) {
		return nil, fmt.Errorf("找不到 %s", jar)
	}
	if !EULAReady(dest) {
		return nil, fmt.Errorf("尚未同意 EULA。请先向用户展示 eula 链接并得到明确同意，再调用 accept-eula")
	}
	if ram <= 0 {
		ram = 2048
	}
	cmd := exec.CommandContext(ctx, javaPath,
		"-Xmx"+strconv.Itoa(ram)+"m", "-Xms"+strconv.Itoa(min(ram, 512))+"m",
		"-jar", "server.jar", "nogui")
	cmd.Dir = dest
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	if onLine != nil {
		go func() {
			sc := newScanner(out)
			for sc.Scan() {
				onLine(strings.TrimSpace(sc.Text()))
			}
		}()
	}
	return cmd, nil
}

// InstallAndPrepare 完整链路：确认版本已装（服务端 jar 独立下载）→ 返回目录。
func InstallAndPrepare(ctx context.Context, env *config.Env, c *dl.Client, tk *task.Task, id, name string, ram int) (string, error) {
	dest := filepath.Join(env.DataDir, "servers", name)
	jar, err := Download(ctx, env, c, tk, id, dest)
	if err != nil {
		return "", err
	}
	tk.Logf("服务端就绪：%s（默认内存 %d MB，同意 EULA 后用 run 启动）", jar, ram)
	return dest, nil
}

func fileOK(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Size() > 0
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
