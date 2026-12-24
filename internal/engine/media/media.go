// Package media downloads finite, unencrypted HLS and MPEG-DASH presentations.
// Manifests are interpreted here, never by an external media tool.
package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"

	"downplus/internal/engine"
	"downplus/internal/limiter"
	"downplus/internal/task"
)

const (
	maxManifest = 4 << 20
	maxURL      = 16 << 10
	maxSegments = 100000
	maxPlanSize = 32 << 20
	maxOptions  = 2048
)

// Format is one selectable combination. The ID identifies all three tracks;
// no URL, signed query string, or local path is needed to select it.
type Format struct {
	ID        string `json:"id"`
	Quality   string `json:"quality"`
	Extension string `json:"extension"`
	Audio     string `json:"audio"`
	Subtitle  string `json:"subtitle"`
}

type Engine struct {
	client  *http.Client
	command func(context.Context, ...string) (*exec.Cmd, error)
	running sync.Map
}

var _ engine.Engine = (*Engine)(nil)

func New(client *http.Client) *Engine {
	if client == nil {
		client = http.DefaultClient
	}
	// Keep the supplied transport, proxy and redirect policy. Reject redirects
	// with credentials or non-HTTP schemes before dispatching the next request.
	c := *client
	previous := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if _, err := task.ParseURL(req.URL.String()); err != nil || len(req.URL.String()) > maxURL || len(via) >= 10 {
			return invalid("媒体重定向地址无效或次数过多")
		}
		// A redirect to another CDN must not disclose the source query or
		// treat its ETag as a validator for a different representation.
		req.Header.Del("Referer")
		req.Header.Del("If-Range")
		if previous != nil {
			return previous(req, via)
		}
		return nil
	}
	return &Engine{client: &c, command: ffmpeg}
}

func (*Engine) Name() string { return "media" }
func (*Engine) Capabilities() engine.Capabilities {
	return engine.Capabilities{Resume: true, Segmented: true, Verification: true, SpeedLimit: true}
}
func (*Engine) Prepare(ctx context.Context, t task.Task) (engine.PreparedTask, error) {
	if _, err := task.ParseURL(t.URL); err != nil {
		return engine.PreparedTask{}, invalid("请提供 HTTP 或 HTTPS 媒体清单地址")
	}
	return engine.PreparedTask{Task: t}, ctx.Err()
}

func invalid(message string) error  { return engine.ProblemFor("media", message) }
func conflict(message string) error { return engine.ProblemFor("conflict", message) }
func protected() error {
	return engine.ProblemFor("protected", "不支持加密或受 DRM 保护的媒体，未请求密钥或下载分片")
}
func live() error {
	return invalid("仅支持已结束的点播清单，暂不支持直播或动态清单")
}
func tooLarge() error { return invalid("媒体清单、分片数量或可选轨道组合超出限制") }
func digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func resolve(base *url.URL, ref string) (*url.URL, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || len(ref) > maxURL || strings.ContainsAny(ref, "\\\r\n\x00") {
		return nil, invalid("媒体资源地址无效")
	}
	u, err := base.Parse(ref)
	if err != nil || len(u.String()) > maxURL || u.User != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, invalid("清单只能引用不含登录信息的 HTTP 或 HTTPS 地址")
	}
	u.Fragment = ""
	return u, nil
}

// Length == 0 denotes a whole resource; all other ranges are half-open.
type segment struct {
	uri           string
	start, length int64
}

type track struct {
	kind, demux, key, label, language string
	playlist                          string // unresolved HLS child
	quality                           string
	bandwidth, height                 int64
	parts                             []segment
	layout                            string // additional timeline identity
	defaultTrack                      bool
}

func container(u *url.URL, mime, kind string) string {
	switch {
	case strings.Contains(mime, "mp4"), strings.Contains(mime, "iso.segment"):
		return "mov"
	case strings.Contains(mime, "webm"):
		return "matroska"
	case strings.Contains(mime, "vtt"):
		return "webvtt"
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".mp4", ".m4a", ".m4s", ".m4v", ".cmfa", ".cmfv":
		return "mov"
	case ".webm":
		return "matroska"
	case ".mkv":
		return "mkv"
	case ".aac":
		return "aac"
	case ".mp3":
		return "mp3"
	case ".vtt", ".webvtt":
		return "webvtt"
	}
	if kind == "subtitle" {
		return "webvtt"
	}
	return "mpegts"
}

func extension(demux, kind string) string {
	switch demux {
	case "mov":
		if kind == "audio" {
			return "m4a"
		}
		return "mp4"
	case "matroska":
		return "webm"
	case "mkv":
		return "mkv"
	case "aac", "mp3":
		return demux
	}
	return "ts"
}

func quality(width, height, rate int64) string {
	var fields []string
	if height > 0 {
		res := fmt.Sprintf("%dp", height)
		if width > 0 {
			res += fmt.Sprintf(" (%dx%d)", width, height)
		}
		fields = append(fields, res)
	}
	if rate > 0 {
		fields = append(fields, strconv.FormatInt(max(1, rate/1000), 10)+" kb/s")
	}
	if len(fields) == 0 {
		return "原画"
	}
	return strings.Join(fields, " · ")
}

type option struct {
	Format
	main, audio, sub *track
}

type catalog struct {
	options     []option
	count, size int
}

// Bound both the count and expanded URL bytes: a short DASH template can
// otherwise expand a tiny XML document into gigabytes of request strings.
func (c *catalog) add(t *track, s segment) error {
	c.count++
	c.size += len(s.uri)
	if c.count > maxSegments || c.size > maxPlanSize {
		return tooLarge()
	}
	t.parts = append(t.parts, s)
	return nil
}

func (c *catalog) combine(protocol string, primary *track, audios, subs []*track) error {
	if len(audios) == 0 {
		audios = []*track{nil}
	}
	// No subtitles is always a valid choice. Put default-language audio first.
	sort.SliceStable(audios, func(i, j int) bool { return audios[i].defaultTrack && !audios[j].defaultTrack })
	for _, a := range audios {
		for _, sub := range append([]*track{nil}, subs...) {
			if len(c.options) >= maxOptions {
				return tooLarge()
			}
			f := Format{Quality: primary.quality, Extension: extension(primary.demux, primary.kind)}
			id := primary.key
			if primary.kind == "audio" {
				f.Audio = primary.label
			}
			if a != nil {
				f.Audio = a.label
				id += "\x00a:" + a.key
			}
			if sub != nil {
				f.Subtitle = sub.label
				id += "\x00s:" + sub.key
			}
			if a != nil && (a.playlist != "" || len(a.parts) > 0) || sub != nil {
				f.Extension = "mp4"
				if primary.demux == "matroska" || primary.demux == "mkv" {
					f.Extension = "mkv"
				}
			}
			f.ID = protocol + "-" + digest(id)[:24]
			c.options = append(c.options, option{f, primary, a, sub})
		}
	}
	return nil
}

func (c *catalog) choose(t task.Task) (option, error) {
	for _, x := range c.options {
		if t.MediaFormat != "" && x.ID != t.MediaFormat {
			continue
		}
		if t.MediaAudio != "" && x.Audio != t.MediaAudio && (x.audio == nil || x.audio.language != t.MediaAudio) {
			continue
		}
		if t.MediaSubtitle != "" && x.Subtitle != t.MediaSubtitle && (x.sub == nil || x.sub.language != t.MediaSubtitle) {
			continue
		}
		return x, nil
	}
	return option{}, invalid("所选清晰度、音轨或字幕已不可用，请重新解析媒体清单")
}

type transfer struct {
	ctx    context.Context
	client *http.Client
	limits limiter.Pair
}

func (x *transfer) catalog(raw string) (*catalog, error) {
	data, base, err := x.manifest(raw)
	if err != nil {
		return nil, err
	}
	c := new(catalog)
	if strings.HasPrefix(data, "#EXTM3U") {
		err = c.hls(data, base, "video")
	} else {
		err = c.dash(data, base)
	}
	if err != nil {
		return nil, err
	}
	if len(c.options) == 0 {
		return nil, invalid("清单内没有可下载的音视频轨道")
	}
	sort.SliceStable(c.options, func(i, j int) bool {
		a, b := c.options[i].main, c.options[j].main
		if a.height != b.height {
			return a.height > b.height
		}
		return a.bandwidth > b.bandwidth
	})
	return c, x.ctx.Err()
}

// Inspect reads the top-level presentation only. In particular, listing a
// master does not contact every third-party rendition or fetch media bytes.
func (e *Engine) Inspect(ctx context.Context, raw string) ([]Format, error) {
	x := transfer{ctx: ctx, client: e.client}
	c, err := x.catalog(raw)
	if err != nil {
		return nil, err
	}
	out := make([]Format, len(c.options))
	for i, opt := range c.options {
		out[i] = opt.Format
	}
	return out, nil
}

func (x *transfer) selectTracks(t task.Task) ([]*track, error) {
	c, err := x.catalog(t.URL)
	if err != nil {
		return nil, err
	}
	choice, err := c.choose(t)
	if err != nil {
		return nil, err
	}
	var out []*track
	for _, tr := range []*track{choice.main, choice.audio, choice.sub} {
		if tr == nil {
			continue
		}
		if tr.playlist != "" {
			data, base, err := x.manifest(tr.playlist)
			if err != nil {
				return nil, err
			}
			child := new(catalog)
			if err = child.hls(data, base, tr.kind); err != nil {
				return nil, err
			}
			if len(child.options) != 1 || child.options[0].main.playlist != "" {
				return nil, invalid("不支持嵌套主清单")
			}
			leaf := child.options[0].main
			tr.parts, tr.demux, tr.layout = leaf.parts, leaf.demux, leaf.layout
		}
		if len(tr.parts) > 0 {
			out = append(out, tr)
		}
	}
	return out, nil
}
