package desktopapp

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"downplus/internal/plugins"
	"downplus/internal/task"
)

type Format struct {
	ID        string `json:"id"`
	Quality   string `json:"quality"`
	Extension string `json:"extension"`
	Audio     string `json:"audio,omitempty"`
	Subtitle  string `json:"subtitle,omitempty"`
	URL       string `json:"url,omitempty"`
	Size      int64  `json:"size,omitempty"`
}
type Resolution struct {
	Kind     string            `json:"kind"`
	Name     string            `json:"name"`
	Size     int64             `json:"size"`
	Torrent  *task.TorrentInfo `json:"torrent,omitempty"`
	Inputs   []task.Input      `json:"inputs,omitempty"`
	Formats  []Format          `json:"formats,omitempty"`
	PluginID string            `json:"pluginId,omitempty"`
}

// Resolve never creates a task. Account details are accepted only by the
// separate keyring operation. The user can review the name, format and source.
func (d *Desktop) Resolve(parent context.Context, raw string) (Resolution, error) {
	raw = strings.TrimSpace(raw)
	out := Resolution{Size: -1}
	lower := strings.ToLower(raw)
	limit := 45 * time.Second
	if strings.HasPrefix(lower, "ed2k://") {
		limit = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	u, err := task.ParseSource(raw)
	if strings.HasPrefix(lower, "ed2k://") || strings.HasPrefix(lower, "s3://") || strings.HasPrefix(lower, "webdavs://") || err == nil && (u.Scheme == "http" || u.Scheme == "https") && strings.EqualFold(path.Ext(u.Path), ".meta4") {
		out.Kind = "links"
		out.Inputs, err = d.Sources.Resolve(ctx, raw)
		return out, err
	}
	if err != nil {
		return out, err
	}
	raw = u.String()
	out.Kind = task.Protocol(raw)
	t, err := task.New(task.Input{URL: raw, Directory: d.DataDir})
	if err != nil {
		return out, err
	}
	out.Name = t.Name
	switch out.Kind {
	case "bt":
		info, err := d.BT.Inspect(ctx, raw)
		if err != nil {
			return out, err
		}
		out.Torrent = info
		out.Name = info.Name
		out.Size = 0
		for _, f := range info.Files {
			out.Size += f.Size
		}
	case "media":
		formats, err := d.Media.Inspect(ctx, raw)
		if err != nil {
			return out, err
		}
		for _, f := range formats {
			out.Formats = append(out.Formats, Format{ID: f.ID, Quality: f.Quality, Extension: f.Extension, Audio: f.Audio, Subtitle: f.Subtitle})
		}
		if len(out.Formats) > 0 && out.Formats[0].Extension != "" {
			out.Name = strings.TrimSuffix(out.Name, path.Ext(out.Name)) + "." + out.Formats[0].Extension
		}
	case "http":
		result, err := d.Plugins.Resolve(ctx, raw)
		if err == nil {
			out.Kind = "plugin"
			out.Name = result.Title
			out.PluginID = result.PluginID
			for i, f := range result.Formats {
				if !d.Plugins.AllowsDownload(result.PluginID, f.URL) {
					return Resolution{}, plugins.ErrDenied
				}
				out.Formats = append(out.Formats, Format{ID: fmt.Sprint(i), URL: f.URL, Quality: f.Quality, Extension: f.Extension, Size: f.Size})
			}
			if len(out.Formats) == 0 {
				return Resolution{}, plugins.ErrNoMatch
			}
			return out, nil
		}
		if !errors.Is(err, plugins.ErrNoMatch) {
			return out, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, raw, nil)
		if err != nil {
			return out, errors.New("无效的 HTTP 地址")
		}
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := d.Client.Do(req)
		if err != nil {
			return out, errors.New("读取文件信息失败，仍可以直接新建下载")
		}
		defer resp.Body.Close()
		if resp.StatusCode == 405 || resp.StatusCode == 501 {
			return out, nil
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return out, fmt.Errorf("读取文件信息失败（HTTP %d）", resp.StatusCode)
		}
		out.Size = resp.ContentLength
		if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
			if named, err := task.New(task.Input{URL: raw, Name: params["filename"], Directory: d.DataDir}); err == nil {
				out.Name = named.Name
			}
		}
	}
	return out, nil
}
