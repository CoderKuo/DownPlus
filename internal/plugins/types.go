// Package plugins manages signed DownPlus extensions. It never runs JavaScript
// in the application process or exposes a desktop binding to plugin code.
package plugins

import "errors"

var (
	ErrNoMatch   = errors.New("没有匹配的已启用解析插件")
	ErrDenied    = errors.New("未授权的插件操作")
	ErrSignature = errors.New("插件签名、摘要或信任公钥无效")
	ErrPackage   = errors.New("无效或过大的插件包")
	ErrVersion   = errors.New("插件更新必须使用更高的版本号")
	ErrRuntime   = errors.New("插件执行失败或返回了无效结果")
	ErrLimit     = errors.New("插件超出资源限制")
	ErrBusy      = errors.New("插件并发已达上限")
	ErrClosed    = errors.New("插件服务已关闭")
)

const (
	maxPackage = 2 << 20
	maxSource  = 256 << 10
	maxOutput  = 256 << 10
	maxKV      = 32 << 10
	maxPlugins = 64
	maxFormats = 64
	maxURL     = 8192
)

type Permissions struct {
	Network  []string `json:"network"`
	Storage  bool     `json:"storage"`
	Refresh  bool     `json:"refresh"`
	Settings bool     `json:"settings"`
	Task     bool     `json:"task"`
	UI       bool     `json:"ui"`
}

type Manifest struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Version     string      `json:"version"`
	Description string      `json:"description"`
	APIVersion  int         `json:"apiVersion"`
	Author      string      `json:"author"`
	Type        string      `json:"type"`
	Entry       string      `json:"entry"`
	Matches     []string    `json:"matches"`
	Permissions Permissions `json:"permissions"`
	Enabled     bool        `json:"enabled"`
	Builtin     bool        `json:"builtin"`
}

type Format struct {
	URL       string `json:"url"`
	Quality   string `json:"quality"`
	Extension string `json:"extension"`
	Size      int64  `json:"size"`
}

type Result struct {
	PluginID string   `json:"pluginId"`
	Title    string   `json:"title"`
	Type     string   `json:"type,omitempty"`
	Author   string   `json:"author,omitempty"`
	Cover    string   `json:"cover,omitempty"`
	Formats  []Format `json:"formats"`
	Effects
}

// File never carries a local directory, handle, or file contents.
type File struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type Action struct {
	Name     string `json:"name"`
	Category string `json:"category,omitempty"`
	Effects
}

type Event struct {
	Kind   string `json:"kind"`
	Title  string `json:"title,omitempty"`
	Source string `json:"source,omitempty"`
	File   *File  `json:"file,omitempty"`
}

// Effects are declarative proposals for host review. No implicit enqueue,
// notification, filesystem write, WebView script or CSS is ever performed.
type Effects struct {
	Tasks    []Format          `json:"tasks,omitempty"`
	Messages []string          `json:"messages,omitempty"`
	Colors   map[string]string `json:"colors,omitempty"`
}
