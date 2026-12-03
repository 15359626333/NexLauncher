package version

import (
	"runtime"
	"strings"
)

// Version 是 Mojang 版本 JSON（versions/<id>/<id>.json）。
type Version struct {
	ID                 string                    `json:"id"`
	Type               string                    `json:"type"`
	MainClass          string                    `json:"mainClass"`
	Assets             string                    `json:"assets"`
	JavaVersion        JavaVersion               `json:"javaVersion"`
	JavaVersions       map[string]JavaRuntimeRef `json:"javaVersions,omitempty"`
	Downloads          Downloads                 `json:"downloads"`
	AssetIndex         Artifact                  `json:"assetIndex"`
	Libraries          []Library                 `json:"libraries"`
	InheritsFrom       string                    `json:"inheritsFrom"`
	Jar                string                    `json:"jar"`
	Arguments          *Arguments                `json:"arguments"`
	MinecraftArguments string                    `json:"minecraftArguments"` // 1.12 及更早
	URL                string                    `json:"url"`
}

// JavaVersion 记录所需 Java 组件。
type JavaVersion struct {
	Component    string `json:"component"`
	MajorVersion int    `json:"majorVersion"`
}

// JavaRuntimeRef 是清单里某个 Java 大版本的运行时地址。
type JavaRuntimeRef struct {
	MajorVersion int               `json:"majorVersion"`
	URL          string            `json:"url"`
	SHA1         string            `json:"sha1"`
	Size         int               `json:"size"`
	Runtime      map[string]Artifact `json:"runtime,omitempty"`
}

// Downloads 是版本自带下载项。
type Downloads struct {
	Client Artifact `json:"client"`
	Server Artifact `json:"server"`
}

// Artifact 是带校验信息的下载条目。
type Artifact struct {
	URL  string `json:"url"`
	SHA1 string `json:"sha1"`
	Size int64  `json:"size"`
	Path string `json:"path,omitempty"`
}

// Arguments 是 1.13+ 的游戏/JVM 参数。
type Arguments struct {
	Game []any `json:"game"`
	Jvm  []any `json:"jvm"`
}

// Library 是一条库依赖。
type Library struct {
	Name          string            `json:"name"`
	URL           string            `json:"url"`
	Download      *Artifact         `json:"downloads,omitempty"`
	Native        map[string]string `json:"native,omitempty"`
	NativeExtract *struct {
		Exclude []string `json:"exclude"`
	} `json:"nativeExtract,omitempty"`
	Rules []Rule `json:"rules,omitempty"`
}

// Rule 是库或参数的适用性规则。
type Rule struct {
	Action   string   `json:"action"`
	OS       *OSRule  `json:"os,omitempty"`
	Features map[string]bool `json:"features,omitempty"`
}

// OSRule 是规则里的系统限定。
type OSRule struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Arch    string `json:"arch"`
}

// Applies 判断该库在当前操作系统下是否需要。
// 语义与 Mojang 启动器一致：无规则视为可用；命中 allow 才允许，命中 disallow 立即排除。
func (l Library) Applies(osName string) bool {
	if len(l.Rules) == 0 {
		return true
	}
	allowed := false
	for _, r := range l.Rules {
		if !r.matches(osName) {
			continue
		}
		switch r.Action {
		case "allow":
			allowed = true
		case "disallow":
			return false
		}
	}
	return allowed
}

func (r Rule) matches(osName string) bool {
	if r.OS == nil || r.OS.Name == "" || r.OS.Name == osName {
		return true
	}
	return false
}

// RulesAllow 判断一组带规则的参数在当前平台是否生效。
func RulesAllow(rules []Rule) bool {
	allowed := false
	for _, r := range rules {
		if !r.matches(runtimeOS()) {
			continue
		}
		switch r.Action {
		case "allow":
			allowed = true
		case "disallow":
			return false
		}
	}
	return allowed
}

// MajorJava 返回该版本需要的 Java 大版本。
func (v *Version) MajorJava() int {
	if v.JavaVersion.MajorVersion > 0 {
		return v.JavaVersion.MajorVersion
	}
	switch v.JavaVersion.Component {
	case "java-runtime-gamma", "java-runtime-omega":
		return 21
	case "java-runtime-delta":
		return 17
	case "java-runtime-beta":
		return 16
	case "java-runtime-alpha":
		return 8
	}
	// 按发布年代粗略兜底
	return 17
}

// AssetIndexPath 是资产索引相对数据目录的路径。
func (v *Version) AssetIndexPath() string { return "assets/indexes/" + v.Assets + ".json" }

// ClientJarName 返回客户端 jar 文件名。
func (v *Version) ClientJarName(id string) string {
	if v.Jar != "" {
		return v.Jar + ".jar"
	}
	return id + ".jar"
}

// BaseURL 是库文件的默认仓库根。
func (l Library) BaseURL() string {
	if l.URL == "" {
		return "https://libraries.minecraft.net"
	}
	return strings.TrimSuffix(l.URL, "/")
}

var _ = runtime.GOOS
