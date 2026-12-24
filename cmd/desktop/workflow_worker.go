package main

import (
	"context"
	"errors"
	"os"
	"time"

	"downplus/internal/aftercare"
	"downplus/internal/core"
	"downplus/internal/task"
)

const workflowFailureNotice = -1

func (s *TaskService) runWorkflow(w *workflowState) {
	for {
		select {
		case <-w.ctx.Done():
			return
		case <-w.wake:
		}
		w.mu.Lock()
		if w.enabled.Load() {
			w.collect(s.manager.List().Tasks)
		}
		for len(w.pending) > 0 && w.ctx.Err() == nil {
			job := w.pending[0]
			w.pending[0] = workflowJob{}
			w.pending = w.pending[1:]
			w.active = &job
			run := WorkflowRun{Name: job.rule.Name, File: job.file, Total: len(job.rule.Steps), Started: time.Now().UnixMilli(), Status: "running", Kind: job.rule.Steps[0].Kind, Step: 1}
			w.recent = append([]WorkflowRun{run}, w.recent[:min(19, len(w.recent))]...)
			w.mu.Unlock()

			s.executeWorkflow(w, job, &run)
			job.cancel()
			if run.Status == "failed" && job.rule.NotifyFailure && s.shell != nil && s.shell.current().Notifications {
				select {
				case s.shell.notices <- workflowFailureNotice:
				default:
				}
			}
			// Lock order is aftercare -> workflow. Never hold the workflow
			// lock over file operations or when entering the aftercare worker.
			a := s.aftercare
			if a != nil && run.Status != "done" {
				a.mu.Lock()
				if a.view.Action != "" {
					a.disarm("interrupted")
				}
				a.mu.Unlock()
			}
			w.mu.Lock()
			w.recent[0] = run
			w.active = nil
			if a != nil && a.enabled.Load() && len(w.pending) == 0 {
				select {
				case a.wake <- struct{}{}:
				default:
				}
			}
		}
		w.mu.Unlock()
	}
}

func (s *TaskService) executeWorkflow(w *workflowState, job workflowJob, run *WorkflowRun) {
	rev := job.revision
	for i, step := range job.rule.Steps {
		run.Step = i + 1
		run.Kind = step.Kind
		w.mu.Lock()
		w.recent[0] = *run
		w.mu.Unlock()
		item, err := s.manager.Get(job.id)
		if job.ctx.Err() != nil {
			run.Status = "cancelled"
			return
		}
		if err != nil || item.Revision != rev || item.Status != task.Completed || item.Trashed || item.BT != nil || !item.Checkpoint.Sealed || item.Downloaded != item.Total || item.Issue != "" {
			run.Status = "failed"
			run.Problem = "changed"
			return
		}
		changed, problem := s.applyWorkflowStep(job.ctx, item, step)
		if problem != "" {
			if job.ctx.Err() != nil && problem != "retained" {
				run.Status = "cancelled"
				return
			}
			run.Status = "failed"
			run.Problem = problem
			return
		}
		if changed {
			rev++
		}
	}
	run.Status = "done"
}

// The two mutating operations each advance the revision by exactly one. Never
// follow an unrelated edit, even if the same task ID still exists afterward.
func (s *TaskService) applyWorkflowStep(ctx context.Context, t task.Task, step WorkflowStep) (changed bool, problem string) {
	switch step.Kind {
	case "verify":
		rows, err := s.manager.VerifyCompletedFiles(ctx, []core.LibraryRef{{ID: t.ID, Revision: t.Revision}})
		if err != nil || len(rows) != 1 || (rows[0].Code != "blocks" && rows[0].Code != "verified") {
			return false, "verify"
		}
	case "extract":
		info, err := os.Lstat(t.Path())
		if err != nil || !info.Mode().IsRegular() || info.Size() != t.Total || info.ModTime().UnixNano() != t.Checkpoint.ModTime {
			return false, "changed"
		}
		tool := ""
		if s.aftercare != nil {
			tool = s.aftercare.tool
		}
		if err := aftercare.Extract(ctx, t.Directory, t.Name, tool); err != nil {
			return false, archiveResult(err)
		}
	case "rename":
		rule := core.RenameRule{Template: step.Value, Digits: 1, Date: time.Now().Format(time.DateOnly)}
		rows, err := s.manager.PreviewRename([]string{t.ID}, rule)
		if err != nil || len(rows) != 1 || rows[0].Revision != t.Revision || ctx.Err() != nil {
			return false, "changed"
		}
		if rows[0].Problem == "occupied" {
			return false, "conflict"
		}
		if rows[0].Problem != "" {
			return false, "rename"
		}
		result, err := s.manager.RenameBatch(rule, rows)
		if err != nil || result.Failed != "" {
			return false, "rename"
		}
		return len(result.Renamed) == 1, ""
	case "move":
		err := s.manager.MoveCompletedFile(ctx, t.ID, t.Revision, step.Value)
		if errors.Is(err, core.ErrMoveSourceRetained) {
			return false, "retained"
		}
		if err != nil {
			return false, "destination"
		}
		return true, ""
	case "sync":
		if err := s.manager.CopyCompletedFile(ctx, t.ID, t.Revision, step.Value); err != nil {
			return false, "destination"
		}
	default:
		return false, "failed"
	}
	return false, ""
}
