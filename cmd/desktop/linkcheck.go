package main

import (
	"context"
	"errors"
	"sync"

	"downplus/internal/control"
)

type linkCheckOperation struct{ cancel context.CancelFunc }

var linkChecks = struct {
	sync.Mutex
	active map[string]*linkCheckOperation
}{active: make(map[string]*linkCheckOperation)}

func registerLinkCheck(id string, cancel context.CancelFunc) *linkCheckOperation {
	op := &linkCheckOperation{cancel: cancel}
	linkChecks.Lock()
	if previous := linkChecks.active[id]; previous != nil {
		previous.cancel()
	}
	linkChecks.active[id] = op
	linkChecks.Unlock()
	return op
}

func unregisterLinkCheck(id string, op *linkCheckOperation) {
	linkChecks.Lock()
	if linkChecks.active[id] == op {
		delete(linkChecks.active, id)
	}
	linkChecks.Unlock()
}

type LinkCheckRequest struct {
	URL string `json:"url"`
}
type LinkCheckResult = control.LinkCheckResult

type MirrorCheck struct {
	Revision int64             `json:"revision"`
	Results  []LinkCheckResult `json:"results"`
}

// CheckLinks is called only from an explicit user action in the desktop UI.
func (s *TaskService) CheckLinks(ctx context.Context, requestID string, links []string) ([]LinkCheckResult, error) {
	if s == nil || s.manager == nil {
		return nil, errors.New("下载服务不可用")
	}
	if requestID == "" || len(requestID) > 80 {
		return nil, errors.New("检查请求无效")
	}
	checkCtx, cancel := context.WithCancel(ctx)
	op := registerLinkCheck(requestID, cancel)
	defer func() { unregisterLinkCheck(requestID, op); cancel() }()
	inputs := make([]control.LinkCheckInput, len(links))
	for i, raw := range links {
		inputs[i] = control.LinkCheckInput{URL: raw}
	}
	return control.NewLinkChecker(nil).Check(checkCtx, inputs)
}

func (s *TaskService) CancelLinkCheck(requestID string) {
	linkChecks.Lock()
	if op := linkChecks.active[requestID]; op != nil {
		op.cancel()
	}
	linkChecks.Unlock()
}

// CheckTaskMirrors obtains candidates exclusively from the task's current mirror list.
func (s *TaskService) CheckTaskMirrors(ctx context.Context, id string) (MirrorCheck, error) {
	t, err := s.manager.LinkSources(id)
	if err != nil {
		return MirrorCheck{}, err
	}
	inputs := make([]control.LinkCheckInput, 0, len(t.Mirrors))
	for _, raw := range t.Mirrors {
		inputs = append(inputs, control.LinkCheckInput{URL: raw})
	}
	results, err := control.NewLinkChecker(nil).Check(ctx, inputs)
	return MirrorCheck{Revision: t.Revision, Results: results}, err
}

// ValidateTaskMirror rechecks the task version and configured mirror before UI adoption.
func (s *TaskService) ValidateTaskMirror(id, raw string, revision int64) error {
	return s.manager.ValidateMirrorAtRevision(id, raw, revision)
}
