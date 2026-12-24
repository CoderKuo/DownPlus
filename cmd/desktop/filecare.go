package main

import (
	"context"
	"errors"
	"sync"

	"downplus/internal/filecare"
	"downplus/internal/task"
)

type fileCareState struct {
	mu         sync.Mutex
	active     context.CancelFunc
	generation uint64
	closed     bool
}

func (s *TaskService) CancelFileCareScan() bool {
	state := &s.fileCare
	state.mu.Lock()
	cancel := state.active
	state.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

func (s *TaskService) closeFileCare() {
	state := &s.fileCare
	state.mu.Lock()
	state.closed = true
	if state.active != nil {
		state.active()
		state.active = nil
	}
	state.mu.Unlock()
}

func (s *TaskService) ScanFileCare() (filecare.Report, error) {
	if s == nil || s.manager == nil {
		return filecare.Report{}, errors.New("下载服务不可用")
	}
	ctx, cancel := context.WithCancel(context.Background())
	state := &s.fileCare
	state.mu.Lock()
	if state.closed {
		state.mu.Unlock()
		cancel()
		return filecare.Report{}, errors.New("文件维护服务已关闭")
	}
	if state.active != nil {
		state.active()
	}
	state.generation++
	generation := state.generation
	state.active = cancel
	state.mu.Unlock()
	defer func() {
		state.mu.Lock()
		if state.generation == generation {
			state.active = nil
		}
		state.mu.Unlock()
		cancel()
	}()
	snapshot := s.manager.List()
	candidates := make([]filecare.Candidate, 0, len(snapshot.Tasks))
	for _, item := range snapshot.Tasks {
		if item.Status != task.Completed || item.Trashed || item.Issue != "" || !item.Checkpoint.Sealed || item.Total < 0 || item.Downloaded != item.Total {
			continue
		}
		candidates = append(candidates, filecare.Candidate{TaskID: item.ID, Revision: item.Revision, Path: item.Path(), Directory: item.Directory, ExpectedSHA256: item.ExpectedSHA256, ExpectedSHA512: item.ExpectedSHA512})
	}
	return filecare.Scan(ctx, candidates)
}

// PreviewFileCare accepts only a task identity; a WebView-supplied path is never used.
func (s *TaskService) RemoveFileCareDuplicate(removeID string, removeRevision int64, keepID string, keepRevision int64, expectedSHA256 string) error {
	if s == nil || s.manager == nil {
		return errors.New("下载服务不可用")
	}
	return s.manager.RemoveFileCareDuplicate(removeID, removeRevision, keepID, keepRevision, expectedSHA256)
}

func (s *TaskService) OrganizeFileCare(id string, revision int64, expectedSHA256, suggestedName string) error {
	if s == nil || s.manager == nil {
		return errors.New("下载服务不可用")
	}
	return s.manager.RenameFileCare(id, revision, expectedSHA256, suggestedName)
}

func (s *TaskService) PreviewFileCare(id string, revision int64) (map[string]string, error) {
	if s == nil || s.manager == nil {
		return nil, errors.New("下载服务不可用")
	}
	return s.manager.PreviewFileCare(id, revision)
}
