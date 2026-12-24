// Package runtimeapp composes the scheduler and its services without a desktop
// dependency. The daemon uses only the explicitly injected network policy.
package runtimeapp

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"downplus/internal/core"
	"downplus/internal/engine"
	httpengine "downplus/internal/engine/http"
	"downplus/internal/storage"
	"downplus/internal/task"
)

type App struct {
	*core.Manager
	DataDir   string
	Client    *http.Client
	ctx       context.Context
	cancel    context.CancelFunc
	closeOnce sync.Once
	closeErr  error
}

func (a *App) Context() context.Context { return a.ctx }
func (a *App) Close() error {
	a.closeOnce.Do(func() {
		a.cancel()
		a.closeErr = a.Manager.Close()
		a.Client.CloseIdleConnections()
	})
	return a.closeErr
}

func Open(dataDir, directory string, client *http.Client, eng engine.Engine, emit func(core.Delta)) (*App, error) {
	if client == nil || !filepath.IsAbs(dataDir) || !filepath.IsAbs(directory) {
		return nil, errors.New("请指定有效的应用目录、下载目录和网络策略")
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	db, err := storage.Open(filepath.Join(dataDir, "downplus.db"))
	if err != nil {
		return nil, err
	}
	if daemon, ok := eng.(daemonEngine); ok {
		_, saved, err := db.SchedulerSettings()
		if err != nil || saved != "" && filepath.Clean(saved) != daemon.root {
			_ = db.Close()
			return nil, errors.New("守护进程保存目录与该数据库不符，请使用独立的数据目录")
		}
	}
	m, err := core.New(db, eng, directory, emit)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &App{Manager: m, DataDir: dataDir, Client: client, ctx: ctx, cancel: cancel}, nil
}

// Do not enable auxiliary protocols, user plugins or system proxy fallback
// for remote commands. That would bypass the daemon's restricted transport.
func OpenDaemon(dataDir, directory string, emit func(core.Delta), client *http.Client) (*App, error) {
	if client == nil || client.Transport == nil {
		return nil, errors.New("守护进程必须提供受限的 HTTP 客户端")
	}
	return Open(dataDir, directory, client, daemonEngine{Engine: &httpengine.Engine{Client: client}, root: filepath.Clean(directory)}, emit)
}

type daemonEngine struct {
	*httpengine.Engine
	root string
}

func (e daemonEngine) Prepare(ctx context.Context, t task.Task) (engine.PreparedTask, error) {
	if t.Directory != e.root || !safePart(t.ID) || !safePart(t.Name) || task.Protocol(t.URL) != "http" {
		return engine.PreparedTask{}, engine.ProblemFor("io", "守护进程不允许访问任务目录之外的文件")
	}
	if t.HTTP3 || t.PluginID != "" || t.SourceURL != "" || len(t.Mirrors) > 0 || t.Checkpoint.Media != "" || len(t.Checkpoint.BTPieces) > 0 || t.Checkpoint.PartialPath != "" {
		return engine.PreparedTask{}, engine.ProblemFor("auth", "远程任务只支持普通 HTTP(S) 下载")
	}
	return e.Engine.Prepare(ctx, t)
}

func safePart(part string) bool {
	return part != "." && filepath.IsLocal(part) && !strings.ContainsAny(part, `/\:`) && !strings.HasSuffix(part, ".") && !strings.HasSuffix(part, " ")
}
