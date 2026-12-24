package task

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

type Status string

const (
	Queued      Status = "queued"
	Connecting  Status = "connecting"
	Downloading Status = "downloading"
	Pausing     Status = "pausing"
	Paused      Status = "paused"
	Failed      Status = "failed"
	Verifying   Status = "verifying"
	RetryWait   Status = "retry_wait"
	NeedsAction Status = "needs_action"
	Completed   Status = "completed"
	Cancelled   Status = "cancelled"
	Scheduled   Status = "scheduled"
	Processing  Status = "processing"
	Seeding     Status = "seeding"
)

type Policy string

const (
	Smart   Policy = "smart"
	Strict  Policy = "strict"
	Relaxed Policy = "relaxed"
)

func (p Policy) Valid() bool { return p == Smart || p == Strict || p == Relaxed }

const (
	BlockSize int64 = 4 << 20
	// Automatic HTTP downloads and other protocols keep the original ceiling.
	DefaultMaxConnections = 8
	MaxHTTPConnections    = 64
)

// Block describes a durable prefix of one fixed logical block, not a network request.
type Block struct {
	Index  int64
	Length int64
	Hash   [32]byte
}

func (b Block) Start() int64 { return b.Index * BlockSize }
func (b Block) End() int64   { return b.Start() + b.Length }

// Resource records the accepted representation. Changing the transport URL does not change it.
type Resource struct {
	Source    string // hash of accepted input URL; never log signed URLs
	Effective string // final URL after redirects
	ETag      string
	Modified  string
	SHA256    string // whole representation digests, not a range's Content-Digest
	SHA512    string
}

type Checkpoint struct {
	Resource      Resource
	ModTime       int64
	PartialPath   string
	Interrupted   bool  // unclean shutdown after the last durable checkpoint
	Conflict      bool  // require content checks even after changing policy
	MismatchStart int64 // replay a conflicting random sample on the next attempt
	MismatchLen   int64
	Sealed        bool   // EOF received, coverage and optional trusted checksums verified
	Sparse        bool   // segmented writes may leave zero-filled holes after interruption
	Media         string `json:",omitempty"`
	BTPieces      []byte `json:",omitempty"`
}
type Input struct {
	URL            string      `json:"url"`
	Name           string      `json:"name"`
	Directory      string      `json:"directory"`
	ExpectedSHA256 string      `json:"expectedSHA256"`
	ExpectedSHA512 string      `json:"expectedSHA512"`
	Policy         Policy      `json:"policy"`
	SpeedLimit     int64       `json:"speedLimit"`     // bytes per second; 0 means unlimited
	MaxConnections int         `json:"maxConnections"` // 0 lets the engine choose
	StartPaused    bool        `json:"startPaused,omitempty"`
	StartAt        int64       `json:"startAt,omitempty"`
	Priority       int         `json:"priority,omitempty"`
	Mirrors        []string    `json:"mirrors,omitempty"`
	SourceURL      string      `json:"sourceUrl,omitempty"`
	PluginID       string      `json:"pluginId,omitempty"`
	Username       string      `json:"username,omitempty"`
	HostKey        string      `json:"hostKey,omitempty"`
	SelectedFiles  []int       `json:"selectedFiles,omitempty"`
	FilePriorities map[int]int `json:"filePriorities,omitempty"`
	Seed           bool        `json:"seed,omitempty"`
	SeedRatio      float64     `json:"seedRatio,omitempty"`
	UploadLimit    int64       `json:"uploadLimit,omitempty"`
	MediaFormat    string      `json:"mediaFormat,omitempty"`
	MediaAudio     string      `json:"mediaAudio,omitempty"`
	MediaSubtitle  string      `json:"mediaSubtitle,omitempty"`
	HTTP3          bool        `json:"http3,omitempty"`
	SameOriginOnly bool        `json:"sameOriginOnly,omitempty"` // applied to automatically enqueued feed items
}

type Route string

const (
	Direct      Route = "direct"
	SystemProxy Route = "system"
	EnvProxy    Route = "environment"
)

type RetryInfo struct {
	Attempt int    `json:"attempt"`
	Limit   int    `json:"limit"`
	At      int64  `json:"at"`
	Reason  string `json:"reason"`
}
type Task struct {
	Input
	ID          string       `json:"id"`
	CreatedAt   int64        `json:"createdAt"`
	Revision    int64        `json:"revision"`
	Status      Status       `json:"status"`
	Route       Route        `json:"route,omitempty"`
	Retry       *RetryInfo   `json:"retry,omitempty"`
	Error       string       `json:"error"`
	Speed       int64        `json:"speed"`
	Connections int          `json:"connections"` // active payload requests, not probes
	Segmented   bool         `json:"segmented"`   // this attempt used multiple ranges
	Trashed     bool         `json:"trashed,omitempty"`
	BT          *TorrentInfo `json:"bt,omitempty"`
	UploadSpeed int64        `json:"uploadSpeed,omitempty"`
	Uploaded    int64        `json:"uploaded,omitempty"`
	Downloaded  int64        `json:"downloaded"`
	Total       int64        `json:"total"` // -1 means unknown, 0 is a real empty file.
	SHA256      string       `json:"sha256"`
	SHA512      string       `json:"sha512"`
	Issue       string       `json:"issue"`
	Checkpoint  Checkpoint   `json:"-"`
}

func (t Task) Path() string { return filepath.Join(t.Directory, t.Name) }
func (t Task) Partial() string {
	if t.Checkpoint.PartialPath != "" {
		return t.Checkpoint.PartialPath
	}
	return t.Path() + "." + t.ID + ".downplus"
}

func ParseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return nil, errors.New("请输入不含账号和密码的 HTTP 或 HTTPS 链接")
	}
	u.Fragment = ""
	return u, nil
}

var ErrInvalidSpeedLimit = errors.New("限速应为 0（不限速）或 1 KiB/s 到 10 GiB/s")

func ValidSpeedLimit(v int64) bool { return v == 0 || v >= 1024 && v <= 10<<30 }

func New(in Input) (Task, error) {
	if !ValidSpeedLimit(in.SpeedLimit) {
		return Task{}, ErrInvalidSpeedLimit
	}
	if in.Policy == "" {
		in.Policy = Smart
	}
	if !in.Policy.Valid() {
		return Task{}, errors.New("无效的续传模式")
	}
	u, err := ParseSource(in.URL)
	if err != nil {
		return Task{}, err
	}
	in.URL = u.String()
	if err := in.validateSourceOptions(); err != nil {
		return Task{}, err
	}
	if !filepath.IsAbs(in.Directory) {
		return Task{}, errors.New("请选择下载目录")
	}
	in.Directory = filepath.Clean(in.Directory)
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		in.Name = sourceName(u)
	}
	if !validName(in.Name) {
		return Task{}, errors.New("文件名无效，请使用简短的文件名且不要包含路径或特殊字符")
	}
	in.ExpectedSHA256 = strings.ToLower(strings.TrimSpace(in.ExpectedSHA256))
	if in.ExpectedSHA256 != "" {
		if b, err := hex.DecodeString(in.ExpectedSHA256); err != nil || len(b) != 32 {
			return Task{}, errors.New("SHA-256 应为 64 位十六进制字符")
		}
	}
	in.ExpectedSHA512 = strings.ToLower(strings.TrimSpace(in.ExpectedSHA512))
	if in.ExpectedSHA512 != "" {
		if b, err := hex.DecodeString(in.ExpectedSHA512); err != nil || len(b) != 64 {
			return Task{}, errors.New("SHA-512 应为 128 位十六进制字符")
		}
	}
	return Task{Input: in, ID: rand.Text(), Status: Queued, Revision: 1, CreatedAt: time.Now().UnixMilli(), Total: -1}, nil
}

func validName(name string) bool {
	return name != "" && len(name) <= 210 && !strings.HasSuffix(name, ".") &&
		!strings.HasSuffix(name, " ") && filepath.IsLocal(name) &&
		!strings.ContainsAny(name, `<>:"/\|?*`) && strings.IndexFunc(name, unicode.IsControl) == -1
}
