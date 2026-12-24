package main

import (
	"errors"
	"log/slog"
	"sync"
	"time"

	"downplus/internal/core"
	"downplus/internal/metrics"
)

type metricsState = metrics.Tracker

func (s *TaskService) startMetrics(dir string) (func(), error) {
	if s.manager == nil {
		return nil, errors.New("下载服务尚未就绪")
	}
	now := time.Now()
	initial := s.manager.List()
	tracker, err := metrics.Open(dir, now, initial.Sequence, initial.Tasks)
	if err != nil {
		return nil, err
	}
	s.metrics = tracker
	return sync.OnceFunc(func() {
		// The event stream stops before the workers finish their last
		// checkpoint. Reconcile changed revisions from the in-memory view.
		final := s.manager.List()
		tracker.Observe(time.Now(), final.Sequence+1, final.Tasks, nil)
		if err := tracker.Close(); err != nil {
			slog.Warn("无法保存下载统计")
		}
	}), nil
}

func (s *TaskService) metricsProgress(d core.Delta) {
	if s.metrics != nil {
		s.metrics.Observe(time.Now(), d.Sequence, d.Tasks, d.Removed)
	}
}

func (s *TaskService) DownloadMetrics(days int) (metrics.Report, error) {
	if s.metrics == nil {
		return metrics.Report{}, errors.New("下载统计不可用")
	}
	return s.metrics.Report(time.Now(), days)
}
