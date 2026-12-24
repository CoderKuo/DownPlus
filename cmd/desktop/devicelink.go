package main

import (
	"cmp"
	"slices"
	"sync"

	"downplus/internal/devicelink"
	"downplus/internal/handoff"
	"downplus/internal/task"
)

type deviceLinkState struct {
	mu      sync.Mutex
	session *devicelink.Session
	closed  bool
}

func (s *TaskService) DeviceLinkNetworks() ([]handoff.Network, error) { return handoff.Networks() }

func (s *TaskService) DeviceLinkStart(id string) (devicelink.Status, error) {
	d := &s.deviceLink
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.session != nil && d.session.Status().Active {
		return devicelink.Status{}, devicelink.ErrUnavailable
	}
	if d.session != nil {
		d.session.Close()
	}
	hooks := devicelink.Hooks{
		Tasks: s.deviceLinkTasks,
		Apply: func(req devicelink.Request) error { return s.applyDeviceRequest(req, s.app.Clipboard.SetText) },
	}
	session, err := devicelink.Start(id, hooks)
	if err != nil {
		return devicelink.Status{}, err
	}
	d.session = session
	return session.Status(), nil
}

func (d *deviceLinkState) current() *devicelink.Session {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.session
}

func (d *deviceLinkState) stop(exiting bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = d.closed || exiting
	if d.session != nil {
		d.session.Close()
		d.session = nil
	}
}

func (s *TaskService) DeviceLinkStop()  { s.deviceLink.stop(false) }
func (s *TaskService) closeDeviceLink() { s.deviceLink.stop(true) }

func (s *TaskService) DeviceLinkStatus() devicelink.Status {
	if session := s.deviceLink.current(); session != nil {
		return session.Status()
	}
	return devicelink.Status{}
}

func (s *TaskService) DeviceLinkApprove(code string, permissions devicelink.Permissions) error {
	if session := s.deviceLink.current(); session != nil {
		return session.Approve(code, permissions)
	}
	return devicelink.ErrUnavailable
}

func (s *TaskService) DeviceLinkSend(text string) error {
	if session := s.deviceLink.current(); session != nil {
		return session.Send(text)
	}
	return devicelink.ErrUnavailable
}

func (s *TaskService) DeviceLinkDecide(id string, approve bool) error {
	if session := s.deviceLink.current(); session != nil {
		return session.Decide(id, approve)
	}
	return devicelink.ErrUnavailable
}

// Anonymous summaries only. No names, origins, diagnostics, local paths or
// credential references. The session replaces IDs with ephemeral tickets.
func (s *TaskService) deviceLinkTasks() []devicelink.Summary {
	items := []devicelink.Summary{}
	tasks := s.manager.List().Tasks
	// Take the newest 100 active or paused tasks in a deterministic order.
	slices.SortFunc(tasks, func(a, b task.Task) int {
		return cmp.Or(cmp.Compare(b.CreatedAt, a.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	for _, t := range tasks {
		if t.Trashed {
			continue
		}
		switch t.Status {
		case task.Queued, task.Connecting, task.Downloading, task.Pausing, task.Paused:
			items = append(items, devicelink.Summary{
				ID: t.ID, Status: string(t.Status), Downloaded: t.Downloaded, Total: t.Total, Speed: t.Speed,
			})
		}
		if len(items) == 100 {
			break
		}
	}
	return items
}

// Only Session.Decide can dispatch a reviewed request. Keep this unexported:
// it is neither a Wails entry point nor an HTTP handler.
func (s *TaskService) applyDeviceRequest(req devicelink.Request, copyText func(string) bool) error {
	switch req.Kind {
	case "clipboard":
		if copyText != nil && copyText(req.Text) {
			return nil
		}
	case "pause", "resume":
		t, err := s.manager.Get(req.TaskID)
		if err != nil || t.Trashed {
			return devicelink.ErrUnavailable
		}
		if req.Kind == "pause" && (t.Status == task.Queued || t.Status == task.Connecting || t.Status == task.Downloading) {
			return s.manager.Pause(t.ID)
		}
		if req.Kind == "resume" && t.Status == task.Paused {
			return s.manager.Resume(t.ID)
		}
	case "handoff":
		if devicelink.PublicHTTPS(req.URL) {
			return s.manager.Create(task.Input{URL: req.URL, StartPaused: true, SameOriginOnly: true})
		}
	case "speedLimit":
		if task.ValidSpeedLimit(req.Value) {
			return s.manager.SetGlobalSpeedLimit(req.Value)
		}
	case "concurrency":
		if req.Value < 1 || req.Value > 16 {
			return devicelink.ErrUnavailable
		}
		// Merge exactly one field under the same lock used by Settings. Never
		// replay a stale full snapshot over unrelated desktop preferences.
		sh := s.shell
		sh.saveMu.Lock()
		defer sh.saveMu.Unlock()
		v := sh.current()
		v.Concurrency = int(req.Value)
		if err := sh.save(v); err != nil {
			return err
		}
		if sh.app != nil {
			sh.app.Event.Emit("settings:changed", v)
		}
		return nil
	}
	return devicelink.ErrUnavailable
}
