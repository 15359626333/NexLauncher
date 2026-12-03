package version

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"nexlauncher/dl"
)

// LibPath 把 maven 坐标转成仓库相对路径。
func LibPath(name string) string {
	parts := splitName(name)
	if parts == nil {
		return ""
	}
	group, artifact, version := parts[0], parts[1], parts[2]
	classifier := ""
	if len(parts) > 3 {
		classifier = "-" + parts[3]
	}
	return fmt.Sprintf("%s/%s/%s/%s-%s%s.jar", group, artifact, version, artifact, version, classifier)
}

// NativePath 返回平台 native 包在仓库中的相对路径。
func NativePath(name, nativeName string) string {
	parts := splitName(name)
	if parts == nil {
		return ""
	}
	group, artifact, version := parts[0], parts[1], parts[2]
	return fmt.Sprintf("%s/%s/%s/%s-%s-%s.jar", group, artifact, version, artifact, version, nativeName)
}

func splitName(name string) []string {
	arr := splitColons(name)
	if len(arr) < 3 || len(arr) > 4 {
		return nil
	}
	arr[0] = replaceDots(arr[0])
	return arr
}

func splitColons(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ':' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

func replaceDots(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			out = append(out, '/')
		} else {
			out = append(out, s[i])
		}
	}
	return string(out)
}

// OSName 返回 Mojang 规则使用的系统名。
func OSName() string { return runtimeOS() }

func runtimeOS() string {
	switch runtime.GOOS {
	case "windows":
		return "windows"
	case "darwin":
		return "osx"
	}
	return "linux"
}

// Downloadable 是版本包内部的下载条目。
type Downloadable struct {
	URL    string
	URLs   []string
	SHA1   string
	Size   int64
	Path   string
	RelDir string // 相对哪个根：data（默认）
}

// ToItems 转换为下载器条目。
func (d Downloadable) ToItems() dl.Item {
	return dl.Item{URL: d.URL, URLs: d.URLs, SHA1: d.SHA1, Size: d.Size, Path: d.Path}
}

// ItemsToDL 批量转换。
func ItemsToDL(ds []Downloadable) []dl.Item {
	out := make([]dl.Item, 0, len(ds))
	for _, d := range ds {
		out = append(out, d.ToItems())
	}
	return out
}

// dedup 按目标路径去重。
func dedup(in []Downloadable) []Downloadable {
	seen := map[string]bool{}
	out := make([]Downloadable, 0, len(in))
	for _, d := range in {
		if d.Path == "" || (d.URL == "" && len(d.URLs) == 0) || seen[d.Path] {
			continue
		}
		seen[d.Path] = true
		out = append(out, d)
	}
	return out
}

// LibraryItems 汇总该版本需要下载的库文件（含当前平台 native 包）。
func (v *Version) LibraryItems() []Downloadable {
	var out []Downloadable
	for _, l := range v.Libraries {
		if !l.Applies(runtimeOS()) {
			continue
		}
		base := strings.TrimSuffix(l.URL, "/")
		if base == "" {
			base = "https://libraries.minecraft.net"
		}
		// 优先使用清单显式给出的 artifact
		if l.Download != nil && l.Download.URL != "" {
			rel := l.Download.Path
			if rel == "" {
				rel = LibPath(l.Name)
			}
			if rel != "" {
				out = append(out, Downloadable{
					URL: l.Download.URL, SHA1: l.Download.SHA1, Size: l.Download.Size,
					Path: "libraries/" + filepath.ToSlash(rel),
				})
			}
		} else if p := LibPath(l.Name); p != "" {
			out = append(out, Downloadable{URL: base + "/" + p, Path: "libraries/" + p})
		}
		if n := l.NativeName(); n != "" {
			if p := NativePath(l.Name, n); p != "" {
				out = append(out, Downloadable{URL: base + "/" + p, Path: "libraries/" + p})
			}
		}
	}
	return dedup(out)
}

// NativeName 返回当前平台的 native 包名（已展开 ${arch}）。
func (l Library) NativeName() string {
	if len(l.Native) == 0 {
		return ""
	}
	n, ok := l.Native[runtime.GOOS]
	if !ok {
		return ""
	}
	return strings.ReplaceAll(n, "${arch}", arch())
}

func arch() string {
	if runtime.GOARCH == "arm64" {
		return "arm64"
	}
	return "64"
}
