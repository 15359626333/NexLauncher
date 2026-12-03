// Package saves 负责存档的查看、备份与回滚。
//
// 存档位于实例目录的 saves/<世界名>/。本模块用 zip 快照实现：
// 备份 = 打包世界目录；回滚 = 从快照解包覆盖（回滚前先自动存一份当前状态）。
package saves

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"nexlauncher/config"
)

// Info 是一个存档的摘要。
type Info struct {
	Name       string `json:"name"`
	Folder     string `json:"folder"`
	Seed       string `json:"seed,omitempty"`
	LastPlayed int64  `json:"last_played"`
	GameVer    string `json:"game_version,omitempty"`
	HardCore   bool   `json:"hardcore"`
	Bytes      int64  `json:"bytes"`
	SizeText   string `json:"size"`
}

// Backup 是一份快照记录。
type Backup struct {
	ID      string `json:"id"`
	World   string `json:"world"`
	File    string `json:"file"`
	Bytes   int64  `json:"bytes"`
	Created int64  `json:"created"`
	Note    string `json:"note,omitempty"`
}

// Dir 是实例的存档根目录。
func Dir(gameDir string) string { return filepath.Join(gameDir, "saves") }

// BackupDir 是快照存放目录。
func BackupDir(env *config.Env, inst string) string {
	return filepath.Join(env.DataDir, "backups", sanitize(inst))
}

// List 列出实例下的存档。
func List(gameDir string) ([]Info, error) {
	root := Dir(gameDir)
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil, nil // 还没进过游戏，没有存档属正常
	}
	var out []Info
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(root, e.Name())
		level := filepath.Join(p, "level.dat")
		if _, err := os.Stat(level); err != nil {
			continue
		}
		info := Info{Name: e.Name(), Folder: e.Name()}
		if st, err := os.Stat(level); err == nil {
			info.LastPlayed = st.ModTime().Unix()
		}
		info.Bytes = dirSize(p)
		info.SizeText = human(info.Bytes)
		if lv, err := readLevelMeta(level); err == nil {
			if lv.Name != "" {
				info.Name = lv.Name
			}
			info.Seed = lv.Seed
			info.GameVer = lv.Version
			info.HardCore = lv.HardCore
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastPlayed > out[j].LastPlayed })
	return out, nil
}

// meta 是 level.dat 里能安全提取的字段（不解析 NBT，只做字符串级探测 + 文件时间）。
type meta struct {
	Name     string
	Seed     string
	Version  string
	HardCore bool
}

// readLevelMeta 从 level.dat 提取可读字符串信息。
//
// level.dat 是 gzip 压缩的 NBT。这里只读 WorldGenSettings/LevelName 的
// 近似值，失败不影响列表展示。
func readLevelMeta(path string) (*meta, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzipReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	b, err := io.ReadAll(io.LimitReader(gz, 1<<20))
	if err != nil {
		return nil, err
	}
	m := &meta{}
	// LevelName: TAG_String(8) + 长度 + 内容
	if i := bytesIndex(b, []byte("LevelName")); i >= 0 && i+11 < len(b) {
		if b[i+9] == 8 { // 紧跟字符串类型标记
			n := int(b[i+10])<<8 | int(b[i+11])
			if n > 0 && i+12+n <= len(b) {
				m.Name = sanitizeUTF8(b[i+12 : i+12+n])
			}
		}
	}
	if i := bytesIndex(b, []byte("VersionName")); i >= 0 {
		// 跳过类型与长度不定，取后续可打印串
		m.Version = printableAfter(b, i+11, 24)
	}
	if bytesIndex(b, []byte("hardcore")) >= 0 {
		m.HardCore = true
	}
	if i := bytesIndex(b, []byte("seed")); i >= 0 && i+9 < len(b) && b[i+9] == 6 { // TAG_Long
		var v int64
		for k := 0; k < 8; k++ {
			v = v<<8 | int64(b[i+10+k])
		}
		if v != 0 {
			m.Seed = fmt.Sprint(v)
		}
	}
	return m, nil
}

func bytesIndex(h []byte, n []byte) int {
	for i := 0; i+len(n) <= len(h); i++ {
		ok := true
		for j := range n {
			if h[i+j] != n[j] {
				ok = false
				break
			}
		}
		if ok {
			return i
		}
	}
	return -1
}

func sanitizeUTF8(b []byte) string {
	s := string(b)
	var out strings.Builder
	for _, r := range s {
		if r == 0 || r == '\ufffd' {
			continue
		}
		out.WriteRune(r)
	}
	return strings.TrimSpace(out.String())
}

func printableAfter(b []byte, from, max int) string {
	end := from
	for end < len(b) && end-from < max {
		c := b[end]
		if c >= 32 && c < 127 {
			end++
			continue
		}
		break
	}
	return string(b[from:end])
}

// Backups 列出某存档的快照（新在前）。
func Backups(env *config.Env, gameDir, world string) ([]Backup, error) {
	dir := BackupDir(env, filepath.Base(gameDir))
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	var out []Backup
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".zip") {
			continue
		}
		name := e.Name()
		if world != "" && !strings.HasPrefix(name, sanitize(world)+"-") {
			continue
		}
		st, err := e.Info()
		if err != nil {
			continue
		}
		b := Backup{ID: strings.TrimSuffix(name, ".zip"), File: filepath.Join(dir, name), Bytes: st.Size(), Created: st.ModTime().Unix()}
		b.World = strings.SplitN(b.ID, "-", 2)[0]
		// 读同名 .json 元数据
		if mb, err := os.ReadFile(filepath.Join(dir, b.ID+".json")); err == nil {
			_ = json.Unmarshal(mb, &b)
			b.File = filepath.Join(dir, name)
		}
		if b.Bytes == 0 {
			b.Bytes = st.Size()
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out, nil
}

// Create 备份一个存档，返回快照。
func Create(env *config.Env, gameDir, world, note string) (*Backup, error) {
	w, err := resolveWorld(gameDir, world)
	if err != nil {
		return nil, err
	}
	dir := BackupDir(env, filepath.Base(gameDir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	stamp := time.Now().Format("20060102-150405")
	id := fmt.Sprintf("%s-%s", sanitize(filepath.Base(w)), stamp)
	zipPath := filepath.Join(dir, id+".zip")
	tmp := zipPath + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return nil, err
	}
	zw := zip.NewWriter(f)
	if err := zipTree(zw, w, filepath.Base(w)); err != nil {
		zw.Close()
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	if err := zw.Close(); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return nil, err
	}
	if err := os.Rename(tmp, zipPath); err != nil {
		return nil, err
	}
	st, _ := os.Stat(zipPath)
	b := &Backup{ID: id, World: filepath.Base(w), File: zipPath, Created: time.Now().Unix(), Note: note}
	if st != nil {
		b.Bytes = st.Size()
	}
	mb, _ := json.MarshalIndent(b, "", "  ")
	_ = os.WriteFile(filepath.Join(dir, id+".json"), mb, 0o644)
	return b, nil
}

// Restore 回滚到指定快照。为安全起见，回滚前先把当前状态另存一份。
func Restore(env *config.Env, gameDir, world, backupID string) (autoSaved string, err error) {
	w, err := resolveWorld(gameDir, world)
	if err != nil {
		return "", err
	}
	bs, err := Backups(env, gameDir, world)
	if err != nil {
		return "", err
	}
	var pick *Backup
	for i := range bs {
		if bs[i].ID == backupID {
			pick = &bs[i]
			break
		}
	}
	if pick == nil {
		return "", fmt.Errorf("找不到快照 %s（用 backups 命令查看可用 ID）", backupID)
	}
	if _, err := os.Stat(pick.File); err != nil {
		return "", fmt.Errorf("快照文件已丢失：%s", pick.File)
	}
	// 先自动保存当前
	if cur, e := Create(env, gameDir, world, "回滚前自动备份"); e == nil {
		autoSaved = cur.ID
	}
	if err := os.RemoveAll(w); err != nil {
		return autoSaved, fmt.Errorf("清理旧存档失败：%w", err)
	}
	if err := unzipTo(pick.File, Dir(gameDir)); err != nil {
		return autoSaved, fmt.Errorf("解包快照失败：%w", err)
	}
	return autoSaved, nil
}

// DeleteBackup 删除快照（含元数据）。
func DeleteBackup(env *config.Env, gameDir, backupID string) error {
	dir := BackupDir(env, filepath.Base(gameDir))
	z := filepath.Join(dir, backupID+".zip")
	if _, err := os.Stat(z); err != nil {
		return fmt.Errorf("找不到快照 %s", backupID)
	}
	_ = os.Remove(filepath.Join(dir, backupID+".json"))
	return os.Remove(z)
}

// resolveWorld 支持传文件夹名或显示名。
func resolveWorld(gameDir, world string) (string, error) {
	root := Dir(gameDir)
	if world == "" {
		return "", fmt.Errorf("请指定存档名")
	}
	direct := filepath.Join(root, world)
	if st, err := os.Stat(direct); err == nil && st.IsDir() {
		return direct, nil
	}
	list, _ := List(gameDir)
	var hits []string
	for _, i := range list {
		if strings.EqualFold(i.Name, world) || strings.Contains(strings.ToLower(i.Name), strings.ToLower(world)) {
			hits = append(hits, filepath.Join(root, i.Folder))
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return "", fmt.Errorf("找不到存档 %q", world)
	default:
		return "", fmt.Errorf("存档名 %q 匹配到 %d 个，请用文件夹名精确指定", world, len(hits))
	}
}

func zipTree(zw *zip.Writer, root, prefix string) error {
	return filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // 个别文件读不了就跳过，不阻塞整体备份
		}
		rel, e := filepath.Rel(root, p)
		if e != nil {
			return e
		}
		name := filepath.ToSlash(filepath.Join(prefix, rel))
		if d.IsDir() {
			return nil
		}
		st, e := d.Info()
		if e != nil {
			return e
		}
		h, e := zip.FileInfoHeader(st)
		if e != nil {
			return e
		}
		h.Name = name
		h.Method = zip.Deflate
		w, e := zw.CreateHeader(h)
		if e != nil {
			return e
		}
		f, e := os.Open(p)
		if e != nil {
			return e
		}
		defer f.Close()
		_, e = io.Copy(w, f)
		return e
	})
}

func unzipTo(zipPath, base string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		name := filepath.ToSlash(f.Name)
		dest := filepath.Join(base, filepath.FromSlash(name))
		if !inside(base, dest) {
			return fmt.Errorf("快照含非法路径：%s", name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		w, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(w, io.LimitReader(rc, 1<<30))
		w.Close()
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func inside(base, target string) bool {
	b, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	t, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	return t == b || strings.HasPrefix(t, b+string(os.PathSeparator))
}

func sanitize(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "world"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if len(out) > 48 {
		out = out[:48]
	}
	if out == "" {
		return "world"
	}
	return out
}

func dirSize(root string) int64 {
	var t int64
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if st, e := d.Info(); e == nil {
			t += st.Size()
		}
		return nil
	})
	return t
}

func human(b int64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(b)/(1<<20))
	default:
		return fmt.Sprintf("%.0f KB", float64(b)/1024)
	}
}
