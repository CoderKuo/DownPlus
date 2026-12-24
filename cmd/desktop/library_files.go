package main

import (
	"context"
	"errors"

	"downplus/internal/core"
)

// Share cancellation and shutdown with the existing file-care page. A second
// batch may not silently displace a move already awaiting publication.
func (s *TaskService) beginLibraryJob() (context.Context, func(), error) {
	if s == nil || s.manager == nil {
		return nil, nil, errors.New("下载服务不可用")
	}
	state := &s.fileCare
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.closed || state.active != nil {
		return nil, nil, errors.New("文件维护服务已关闭或正在运行")
	}
	ctx, cancel := context.WithCancel(context.Background())
	state.generation++
	generation := state.generation
	state.active = cancel
	return ctx, func() {
		cancel()
		state.mu.Lock()
		if state.generation == generation {
			state.active = nil
		}
		state.mu.Unlock()
	}, nil
}

func (s *TaskService) ListLibraryFiles() ([]core.LibraryFile, error) {
	if s == nil || s.manager == nil {
		return nil, errors.New("下载服务不可用")
	}
	return s.manager.ListLibraryFiles(), nil
}

func (s *TaskService) MoveCompletedFiles(refs []core.LibraryRef, directory string) ([]core.LibraryResult, error) {
	ctx, done, err := s.beginLibraryJob()
	if err != nil {
		return nil, err
	}
	defer done()
	return s.manager.MoveCompletedFiles(ctx, refs, directory)
}

func (s *TaskService) VerifyCompletedFiles(refs []core.LibraryRef) ([]core.LibraryResult, error) {
	ctx, done, err := s.beginLibraryJob()
	if err != nil {
		return nil, err
	}
	defer done()
	return s.manager.VerifyCompletedFiles(ctx, refs)
}

func (s *TaskService) FindMissingFiles(refs []core.LibraryRef, directory string) (core.LibrarySearch, error) {
	ctx, done, err := s.beginLibraryJob()
	if err != nil {
		return core.LibrarySearch{}, err
	}
	defer done()
	return s.manager.FindMissingFiles(ctx, refs, directory)
}

func (s *TaskService) RecoverCompletedFiles(picks []core.LibraryRecovery, directory string) ([]core.LibraryResult, error) {
	ctx, done, err := s.beginLibraryJob()
	if err != nil {
		return nil, err
	}
	defer done()
	return s.manager.RecoverCompletedFiles(ctx, picks, directory)
}
