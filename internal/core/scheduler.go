package core

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"downplus/internal/engine"
	"downplus/internal/limiter"
	"downplus/internal/task"
)

// schedule runs under mu. Each task has at most one worker. Delayed retries
// release their slot so that a throttled server cannot starve other work.
func (m *Manager) schedule() {
	for !m.closed && m.working < m.concurrency && len(m.queue) > 0 {
		id := m.queue[0]
		m.queue = m.queue[1:]
		e := m.items[id]
		if e == nil || e.task.Status != task.Queued || e.task.Trashed {
			continue
		}
		t := e.task
		t.Status = task.Connecting
		t.Route = ""
		t.Segmented = false
		if err := m.persist(e, t); err != nil {
			m.failedSave(e)
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		e.cancel = cancel
		e.limit = limiter.New(t.SpeedLimit)
		e.control = nil
		e.lastTransfer = engine.TransferStats{}
		if task.Protocol(t.URL) == "http" {
			e.control = engine.NewTransferControl(t.MaxConnections)
		}
		m.working++
		m.wg.Add(1)
		go m.run(ctx, e, cloneTask(e.task), e.full, e.allow, e.limit, e.control)
	}
}

func (m *Manager) run(ctx context.Context, e *entry, t task.Task, full, allow bool, limit *limiter.Bucket, control *engine.TransferControl) {
	defer m.wg.Done()
	p, err := m.engine.Prepare(ctx, t)
	if err == nil {
		p.Blocks, err = m.store.Blocks(t.ID)
	}
	if err == nil {
		p.FullCheck = full
		p.AllowUncertain = allow
		p.GlobalLimit = m.globalLimit
		p.TaskLimit = limit
		p.Control = control
		err = m.engine.Run(ctx, p, func(progress engine.Progress) error { return m.report(e, limit, progress) })
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e.limit = nil // disown delayed progress before any external plugin call
	e.lastTransfer = control.Stats()
	e.lastTransfer.Cells = "" // retain a diagnosis, not a second history of blocks
	e.control = nil
	e.live = nil
	e.allow = false
	var problem *engine.Problem
	var alternate string
	if errors.As(err, &problem) && ctx.Err() == nil && (problem.Issue == "auth" || problem.Issue == "network") {
		alternate = m.alternate(ctx, e, problem.Issue == "auth")
	}
	m.working--
	defer m.schedule()
	cancelled := ctx.Err() != nil
	e.cancel()
	e.cancel = nil
	t = e.task
	t.Speed, t.UploadSpeed, t.Connections = 0, 0, 0
	finishSeed := e.finishSeeding && cancelled && !e.cancelled && errors.Is(err, context.Canceled) && problem == nil && t.Checkpoint.Sealed && t.Total >= 0 && t.Downloaded == t.Total
	e.finishSeeding = false
	switch {
	case err == nil || finishSeed:
		t.Status = task.Completed
		t.Error = ""
		t.Issue = ""
	case errors.Is(err, databaseError):
		m.failedSave(e)
		return
	case cancelled && (problem == nil || problem.Issue == "auth" || problem.Issue == "network"):
		t.Status = task.Paused
		if e.cancelled {
			t.Status = task.Cancelled
		}
		t.Error, t.Issue = "", ""
	case alternate != "":
		t.URL = alternate
		t.Status = task.Queued
		t.Error, t.Issue, t.Route = "", "", ""
		if m.persist(e, t) != nil {
			m.failedSave(e)
			return
		}
		m.queueTask(t)
		return
	case problem != nil && problem.Issue != "network":
		t.Status = task.NeedsAction
		t.Issue = problem.Issue
		if problem.Issue == "proxy" || problem.Issue == "certificate" {
			t.Status = task.Failed
		}
		t.Error = problem.Message
		if t.Issue == "conflict" || t.Issue == "digest" {
			t.Checkpoint.Conflict = true
			if problem.MismatchLen > 0 {
				t.Checkpoint.MismatchStart = problem.MismatchStart
				t.Checkpoint.MismatchLen = problem.MismatchLen
			}
		}
	case problem != nil && problem.Issue == "network" && e.retries < maxRetries:
		t.Status = task.RetryWait
		t.Error = problem.Message
		t.Issue = problem.Issue
		delay := max(time.Second<<e.retries, problem.RetryAfter)
		e.retries++
		at := time.Now().Add(delay)
		t.Retry = &task.RetryInfo{Attempt: e.retries, Limit: maxRetries, At: at.UnixMilli(), Reason: problem.Message}
		if m.persist(e, t) != nil {
			m.failedSave(e)
			return
		}
		// A limit change advances the revision but does not replace this retry.
		retry := t.Retry
		e.timer = time.AfterFunc(time.Until(at), func() { m.retry(e, retry) })
		return
	default:
		t.Status = task.Failed
		t.Error = "无法读取任务或检查点"
		t.Issue = "io"
		if problem != nil {
			t.Error = problem.Message
			t.Issue = problem.Issue
		}
	}
	if m.persist(e, t) != nil {
		m.failedSave(e)
		return
	}
	if t.Status == task.Completed {
		t = cloneTask(e.task)
		if cleaner, ok := m.engine.(interface{ Cleanup(task.Task) error }); ok {
			e.fileOp = true
			m.schedule()
			m.mu.Unlock()
			if err := cleaner.Cleanup(t); err != nil {
				slog.Warn("无法清理已完成任务的引擎缓存", "id", t.ID)
			}
			m.mu.Lock()
			e.fileOp = false
		}
		// A crash between publishing the result and committing completion is
		// recoverable: both names refer to the same already-verified inode.
		tmp, e1 := os.Lstat(t.Partial())
		final, e2 := os.Lstat(t.Path())
		if e1 == nil && e2 == nil && tmp.Mode().IsRegular() && final.Mode().IsRegular() && os.SameFile(tmp, final) && !strings.EqualFold(t.Partial(), t.Path()) {
			if err := os.Remove(t.Partial()); err != nil {
				slog.Warn("无法清理已完成的临时文件", "id", t.ID)
			}
		}
	}
}

func (m *Manager) retry(e *entry, retry *task.RetryInfo) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || e.task.Retry != retry || e.task.Status != task.RetryWait {
		return
	}
	e.timer = nil
	t := e.task
	t.Status = task.Queued
	t.Error = ""
	t.Issue = ""
	if m.persist(e, t) != nil {
		m.failedSave(e)
		return
	}
	m.queueTask(t)
	m.schedule()
}

func (m *Manager) report(e *entry, owner *limiter.Bucket, p engine.Progress) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// A delayed callback must never commit into a subsequent worker's attempt.
	if e.limit != owner || owner == nil {
		return context.Canceled
	}
	t := e.task
	if p.BT != nil {
		t.BT = p.BT // immutable engine snapshot
	}
	t.Uploaded = max(t.Uploaded, p.Uploaded)
	if p.Checkpoint != nil {
		t.Segmented = t.Segmented || p.Segmented
		t.Checkpoint = *p.Checkpoint
		t.Checkpoint.BTPieces = slices.Clone(t.Checkpoint.BTPieces)
		t.Downloaded = p.Downloaded
		t.Total = p.Total
		t.SHA256 = p.SHA256
		t.SHA512 = p.SHA512
		if err := m.persist(e, t, p.Blocks...); err != nil {
			return err
		}
		// Checkpoints carry synced byte counts, not a new throughput sample.
		if e.live != nil {
			e.live.Downloaded, e.live.Total = p.Downloaded, p.Total
		}
		return nil
	}
	if t.Status == task.Pausing || m.closed {
		return context.Canceled
	}
	if p.Route != "" {
		e.task.Route = p.Route
	}
	if p.Status == "" {
		p.Status = t.Status
	}
	switch p.Status {
	case task.Connecting, task.Verifying, task.Downloading, task.Processing, task.Seeding:
	default:
		return errors.New("无效的引擎状态")
	}
	if t.Status != p.Status {
		if err := m.store.LogEvent(t.ID, statusLabels[p.Status]); err != nil {
			return databaseError
		}
	}
	e.live = &p
	e.task.Revision++
	e.task.Status = p.Status
	e.task.BT, e.task.Uploaded = t.BT, t.Uploaded
	e.task.Segmented = t.Segmented || p.Segmented
	m.changed(t.ID, t.Status != p.Status || t.Route != e.task.Route)
	return nil
}
