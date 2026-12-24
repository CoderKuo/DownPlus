package engine

import (
	"context"
	"downplus/internal/task"
)

// Router selects a protocol only from the canonical source recorded by task.New,
// never from a user-selected output filename. Daemon builds don't import the
// optional protocol implementations through this package.
type Router map[string]Engine

func (Router) Name() string { return "multi" }
func (r Router) Capabilities() Capabilities {
	var c Capabilities
	for _, eng := range r {
		v := eng.Capabilities()
		c.Resume = c.Resume || v.Resume
		c.Verification = c.Verification || v.Verification
		c.Segmented = c.Segmented || v.Segmented
		c.SpeedLimit = c.SpeedLimit || v.SpeedLimit
		c.Upload = c.Upload || v.Upload
		c.FileSelect = c.FileSelect || v.FileSelect
	}
	return c
}
func (r Router) selectEngine(t task.Task) (Engine, error) {
	protocol := task.Protocol(t.URL)
	if (t.Checkpoint.Media != "" && protocol != "media") || (len(t.Checkpoint.BTPieces) > 0 && protocol != "bt") {
		return nil, ProblemFor("conflict", "该地址与原有分片记录的协议不一致")
	}
	e, ok := r[protocol]
	if !ok || e == nil {
		return nil, ProblemFor("range", "此环境不支持该下载协议")
	}
	return e, nil
}
func (r Router) Prepare(ctx context.Context, t task.Task) (PreparedTask, error) {
	if err := ctx.Err(); err != nil {
		return PreparedTask{}, err
	}
	e, err := r.selectEngine(t)
	if err != nil {
		return PreparedTask{}, err
	}
	return e.Prepare(ctx, t)
}
func (r Router) Run(ctx context.Context, p PreparedTask, report Reporter) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e, err := r.selectEngine(p.Task)
	if err != nil {
		return err
	}
	return e.Run(ctx, p, report)
}

// Only remove protocol-specific staging data after the scheduler has committed
// the completed state. Failed and interrupted jobs must remain resumable.
func (r Router) Cleanup(t task.Task) error {
	if t.Status != task.Completed {
		return nil
	}
	e, err := r.selectEngine(t)
	if err != nil {
		return err
	}
	if cleaner, ok := e.(interface{ Cleanup(task.Task) error }); ok {
		return cleaner.Cleanup(t)
	}
	return nil
}
