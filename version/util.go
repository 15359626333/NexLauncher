package version

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ValidateID 校验版本 ID，防止路径穿越与非法字符。
func ValidateID(id string) error {
	if id == "" || len(id) > 64 {
		return errEmptyID
	}
	if strings.ContainsAny(id, `/\`) || strings.HasPrefix(id, ".") {
		return errBadID(id)
	}
	if id != filepath.Base(filepath.FromSlash(id)) {
		return errBadID(id)
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '-' || r == '_' || r == '+':
		default:
			return errBadID(id)
		}
	}
	return nil
}

func errBadID(id string) error { return &idError{id} }

type idError struct{ id string }

func (e *idError) Error() string { return "版本 ID 不合法：" + e.id }

var errEmptyID = &idError{"(空)"}

// LoadVersion 读取并解析版本 JSON。
func LoadVersion(path string) (*Version, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var v Version
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	if v.ID == "" {
		v.ID = strings.TrimSuffix(filepath.Base(path), ".json")
	}
	return &v, nil
}

// SaveVersion 写回版本 JSON。
func SaveVersion(path string, v *Version) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// fileExists 判断文件存在且非空。
func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Size() > 0
}

// dirNames 返回目录下的一级子目录名（已排序）。
func dirNames(root string) []string {
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// SortedIDs 稳定排序版本 ID。
func SortedIDs(ids []string) []string {
	out := append([]string(nil), ids...)
	sort.Strings(out)
	return out
}

// ReadJSONFile 读取 JSON 文件到 out。
func ReadJSONFile(path string, out any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}
