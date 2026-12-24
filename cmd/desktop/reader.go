package main

import (
	"errors"

	"downplus/internal/core"
)

// Bound simultaneous snapshots across windows. A scrolling card grid cannot
// use the detail pane's slot, or accumulate a queue of large reads in Go.
var detailReader = make(chan struct{}, 1)
var thumbnailReader = make(chan struct{}, 1)

func (s *TaskService) ReadTaskPreview(id string, thumbnail bool) (core.TaskPreview, error) {
	if s == nil || s.manager == nil {
		return core.TaskPreview{}, errors.New("下载服务不可用")
	}
	slot := detailReader
	if thumbnail {
		slot = thumbnailReader
	}
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	default:
		return core.TaskPreview{}, errors.New("预览忙，请稍后重试")
	}
	return s.manager.ReadTaskPreview(id, thumbnail)
}
