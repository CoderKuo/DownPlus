package main

import (
	"context"
	"errors"

	"downplus/internal/filecare"
)

// Accept only the configured directory or an existing download's identity.
func (s *TaskService) AnalyzeDownloadSpace(ctx context.Context, taskID string) (filecare.UsageReport, error) {
	if s == nil || s.manager == nil {
		return filecare.UsageReport{}, errors.New("下载服务不可用")
	}
	var directory string
	if taskID == "" {
		directory = s.manager.List().Directory
	} else {
		t, err := s.manager.Get(taskID)
		if err != nil || t.Trashed {
			return filecare.UsageReport{}, errors.New("指定的下载目录不可用")
		}
		directory = t.Directory
	}
	return filecare.MeasureDirectory(ctx, directory)
}
