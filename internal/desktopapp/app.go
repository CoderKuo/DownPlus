// Package desktopapp composes the local download protocols, approved plugins
// and feed polling. No package in this layer needs the desktop WebView.
package desktopapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"downplus/internal/core"
	"downplus/internal/engine"
	"downplus/internal/engine/bt"
	httpengine "downplus/internal/engine/http"
	"downplus/internal/engine/media"
	"downplus/internal/engine/remote"
	"downplus/internal/plugins"
	"downplus/internal/runtimeapp"
	"downplus/internal/sources"
	"downplus/internal/task"
)

type Desktop struct {
	*runtimeapp.App
	Plugins  *plugins.Manager
	Sources  *sources.Manager
	BT       *bt.Engine
	Media    *media.Engine
	net      *network
	stop     context.CancelFunc
	workers  sync.WaitGroup
	once     sync.Once
	closeErr error
}

func Open(dataDir, directory string, emit func(core.Delta)) (*Desktop, error) {
	if !filepath.IsAbs(dataDir) || !filepath.IsAbs(directory) {
		return nil, errors.New("应用和下载目录必须使用绝对路径")
	}
	for _, sub := range []string{"cache", "temp", "logs", "torrents"} {
		if err := os.MkdirAll(filepath.Join(dataDir, sub), 0700); err != nil {
			return nil, err
		}
	}
	pl, err := plugins.New(dataDir)
	if err != nil {
		return nil, err
	}
	n := newNetwork(pl.AllowsDownload)
	client := n.client(task.Task{})
	httpEng := &httpengine.Engine{Client: client}
	btEng := bt.New(dataDir)
	files := remote.New()
	mediaEng := media.New(client)
	protocols := engine.Router{
		"http": policyEngine{httpEng, n, false}, "media": policyEngine{mediaEng, n, true},
		"ftp": files, "ftps": files, "sftp": files, "bt": btEng,
	}
	app, err := runtimeapp.Open(dataDir, directory, client, protocols, emit)
	if err != nil {
		return nil, errors.Join(err, pl.Close(), n.close())
	}
	ctx, stop := context.WithCancel(app.Context())
	d := &Desktop{App: app, Plugins: pl, BT: btEng, Media: mediaEng, net: n, stop: stop}
	app.SetRefresh(d.refresh)
	d.Sources, err = sources.New(dataDir, client, func(in task.Input) error {
		in.SameOriginOnly = true
		return app.Create(in)
	})
	if err != nil {
		return nil, errors.Join(err, d.Close())
	}
	d.workers.Add(1)
	go func() { defer d.workers.Done(); d.Sources.Run(ctx) }()
	return d, nil
}

func (d *Desktop) Close() error {
	d.once.Do(func() {
		d.stop()
		d.workers.Wait()
		d.closeErr = errors.Join(d.App.Close(), d.Plugins.Close(), d.net.close())
		if closer, ok := any(d.BT).(interface{ Close() error }); ok {
			d.closeErr = errors.Join(d.closeErr, closer.Close())
		}
	})
	return d.closeErr
}

// SuggestName exposes only the completed file's name and byte count to the
// selected processor. A proposal has no side effects on the task or its file;
// applying it requires the same explicit Rename operation as a manual edit.
func (d *Desktop) SuggestName(ctx context.Context, id, plugin string) (string, error) {
	t, err := d.Get(id)
	if err != nil {
		return "", err
	}
	if t.Trashed || t.Status != task.Completed || !t.Checkpoint.Sealed || t.Downloaded != t.Total || task.Protocol(t.URL) == "bt" {
		return "", plugins.ErrDenied
	}
	proposal, err := d.Plugins.Process(ctx, plugin, plugins.File{Name: t.Name, Size: t.Total})
	if err != nil {
		return "", err
	}
	current, err := d.Get(id)
	if err != nil || current.Revision != t.Revision {
		return "", plugins.ErrDenied
	}
	return proposal.Name, nil
}

// Never silently select a different quality or representation. A changed path
// is acceptable only for a single-format result, and the next attempt must still
// pass HTTP sample, validator and digest checks against the existing blocks.
func (d *Desktop) refresh(parent context.Context, t task.Task) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	result, err := d.Plugins.Refresh(ctx, t.PluginID, t.SourceURL)
	if err != nil {
		return "", err
	}
	old, err := task.ParseURL(t.URL)
	if err != nil || result.PluginID != t.PluginID {
		return "", plugins.ErrDenied
	}
	var match string
	for _, f := range result.Formats {
		next, err := task.ParseURL(f.URL)
		if err != nil || !d.Plugins.AllowsDownload(t.PluginID, f.URL) {
			continue
		}
		if f.Size > 0 && t.Total >= 0 && f.Size != t.Total {
			continue
		}
		if len(result.Formats) > 1 && (!strings.EqualFold(old.Host, next.Host) || old.EscapedPath() != next.EscapedPath()) {
			continue
		}
		if match != "" {
			return "", plugins.ErrNoMatch
		}
		match = f.URL
	}
	if match == "" {
		return "", plugins.ErrNoMatch
	}
	return match, nil
}
