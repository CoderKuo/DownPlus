package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"downplus/internal/porting"
	"downplus/internal/task"
)

type portingState struct {
	ctx   context.Context
	watch *porting.Watcher
}

var errPortingClosed = errors.New("导入服务不可用")

func (s *TaskService) startPorting(dir string) (func(), error) {
	if s.manager == nil || s.porting != nil || !filepath.IsAbs(dir) {
		return nil, errPortingClosed
	}
	ctx, cancel := context.WithCancel(context.Background())
	state := &portingState{ctx: ctx, watch: porting.NewWatcher(dir, s.manager.Watched)}
	s.porting = state
	done := make(chan struct{})
	go func() {
		defer close(done)
		state.watch.Run(ctx)
	}()
	return sync.OnceFunc(func() { cancel(); <-done }), nil
}

func (s *TaskService) portingReady() bool {
	return s.porting != nil && s.porting.ctx.Err() == nil
}

func (s *TaskService) portingError(err error) error {
	if err == nil || s.shell == nil || s.shell.current().Locale != "en-US" {
		return err
	}
	switch {
	case errors.Is(err, porting.ErrPrivate):
		return errors.New("Links with credentials, query parameters or private sources cannot be transferred.")
	case errors.Is(err, porting.ErrInvalid):
		return errors.New("The resume package or its block index is damaged or unsupported.")
	case errors.Is(err, porting.ErrNoBlocks):
		return errors.New("No verified blocks remain. Recheck the task on the original device.")
	case errors.Is(err, porting.ErrUnavailable):
		return errors.New("Select a paused HTTP file task with saved blocks.")
	case errors.Is(err, porting.ErrOutput):
		return errors.New("Choose an unused destination and check free space and permissions.")
	case errors.Is(err, errPortingClosed):
		return errors.New("Import service unavailable.")
	default:
		return errors.New("Could not complete the operation. Check the source, permissions and destination for conflicts.")
	}
}

// Only native selections can change the monitored directory. Reading this
// status never triggers a scan or imports anything, even after a restart.
func (s *TaskService) WatchFolderStatus() (porting.WatchStatus, error) {
	if !s.portingReady() {
		return porting.WatchStatus{}, s.portingError(errPortingClosed)
	}
	return s.porting.watch.Status(), nil
}

func (s *TaskService) ChooseWatchFolder() error {
	if !s.portingReady() || s.app == nil {
		return s.portingError(errPortingClosed)
	}
	dir, err := s.PickDirectory()
	if err != nil || dir == "" {
		return s.portingError(err)
	}
	if !s.portingReady() {
		return s.portingError(errPortingClosed)
	}
	return s.portingError(s.porting.watch.Configure(dir, true))
}

func (s *TaskService) EnableWatchFolder(enabled bool) error {
	if !s.portingReady() {
		return s.portingError(errPortingClosed)
	}
	return s.portingError(s.porting.watch.Configure("", enabled))
}

func (s *TaskService) ReviewWatched(id string, accept bool) (int, error) {
	if !s.portingReady() {
		return 0, s.portingError(errPortingClosed)
	}
	n, err := s.porting.watch.Review(id, accept, s.importTorrent, func(digest string, in []task.Input) (int, error) {
		if !s.portingReady() {
			return 0, errPortingClosed
		}
		if len(in) > 0 {
			batch, err := s.prepare(in)
			if err != nil {
				return 0, err
			}
			in = batch
		}
		return s.manager.CommitWatched(digest, in)
	})
	return n, s.portingError(err)
}

// A cancelled picker is not a successful export or an error. Neither path
// nor package content crosses into JavaScript; only a small report does.
func (s *TaskService) ExportMigration(ctx context.Context, id string) (*porting.Report, error) {
	if !s.portingReady() || s.app == nil {
		return nil, s.portingError(errPortingClosed)
	}
	t, err := s.manager.Get(id)
	if err != nil {
		return nil, s.portingError(err)
	}
	filter := s.shell.current().text("DownPlus 续传包", "DownPlus resume package")
	path, err := s.app.Dialog.SaveFile().AttachToWindow(s.window).SetFilename(t.Name+".dppart").AddFilter(filter, "*.dppart").PromptForSingleSelection()
	if err != nil || path == "" {
		return nil, s.portingError(err)
	}
	if !strings.EqualFold(filepath.Ext(path), ".dppart") {
		path += ".dppart"
	}
	if !s.portingReady() {
		return nil, s.portingError(errPortingClosed)
	}
	report, err := s.manager.ExportMigration(ctx, id, path)
	if err != nil {
		return nil, s.portingError(err)
	}
	return &report, nil
}

func (s *TaskService) ImportMigration(ctx context.Context) (*porting.Report, error) {
	if !s.portingReady() || s.app == nil {
		return nil, s.portingError(errPortingClosed)
	}
	filter := s.shell.current().text("DownPlus 续传包", "DownPlus resume package")
	path, err := s.app.Dialog.OpenFile().AttachToWindow(s.window).CanChooseFiles(true).AddFilter(filter, "*.dppart").PromptForSingleSelection()
	if err != nil || path == "" {
		return nil, s.portingError(err)
	}
	dir, err := s.PickDirectory()
	if err != nil || dir == "" {
		return nil, s.portingError(err)
	}
	if !s.portingReady() {
		return nil, s.portingError(errPortingClosed)
	}
	report, err := s.manager.ImportMigration(ctx, path, dir)
	if err != nil {
		return nil, s.portingError(err)
	}
	return &report, nil
}
