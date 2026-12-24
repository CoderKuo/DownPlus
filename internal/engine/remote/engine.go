// Package remote downloads FTP, explicit FTPS and SFTP files. It adapts real
// remote reads to the checkpoint engine in-process; no HTTP server is involved.
package remote

import (
	"context"
	"crypto/x509"
	"errors"
	"net/http"
	"sync"

	"downplus/internal/engine"
	httpengine "downplus/internal/engine/http"
	"downplus/internal/limiter"
	"downplus/internal/task"
)

type Engine struct {
	roots      *x509.CertPool // nil selects system trust
	knownHosts string         // empty selects the user's OpenSSH known_hosts
}

var _ engine.Engine = (*Engine)(nil)

func New() *Engine           { return &Engine{} }
func (*Engine) Name() string { return "remote" }
func (*Engine) Capabilities() engine.Capabilities {
	return engine.Capabilities{Resume: true, Verification: true, SpeedLimit: true, Segmented: true}
}

func validate(t task.Task) (endpoint, error) {
	ep, err := parseEndpoint(t.URL, t.Username)
	if err != nil {
		return endpoint{}, err
	}
	if t.HostKey != "" && (ep.scheme != "sftp" || !validFingerprint(t.HostKey)) {
		return endpoint{}, engine.ProblemFor("certificate", "仅 SFTP 支持主机指纹，请使用 OpenSSH SHA256: 格式")
	}
	return ep, nil
}

func (*Engine) Prepare(ctx context.Context, t task.Task) (engine.PreparedTask, error) {
	if err := ctx.Err(); err != nil {
		return engine.PreparedTask{}, err
	}
	if _, err := validate(t); err != nil {
		return engine.PreparedTask{}, err
	}
	return engine.PreparedTask{Task: t}, nil
}

func (e *Engine) Run(ctx context.Context, p engine.PreparedTask, report engine.Reporter) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ep, err := validate(p.Task)
	if err != nil {
		return err
	}
	// Only split with a trusted whole-file digest: these protocols have no
	// strong entity tag. The shared engine also requires a real range probe.
	old := p.Task.Checkpoint.Resource
	p.Task.MaxConnections = min(p.Task.MaxConnections, task.DefaultMaxConnections)
	if p.Task.ExpectedSHA256 == "" && p.Task.ExpectedSHA512 == "" && old.SHA256 == "" && old.SHA512 == "" {
		p.Task.MaxConnections = 1
	}
	p.Task.URL, p.Task.Mirrors, p.Task.HTTP3 = ep.raw, nil, false
	if p.TaskLimit == nil && p.Task.SpeedLimit > 0 {
		p.TaskLimit = limiter.New(p.Task.SpeedLimit)
	}
	tr := &transport{ep: ep, engine: e, pin: p.Task.HostKey, total: p.Task.Total,
		password: sync.OnceValues(ep.password), limits: limiter.Pair{Global: p.GlobalLimit, Task: p.TaskLimit}}
	worker := httpengine.Engine{Client: &http.Client{Transport: tr}}
	err = worker.Run(ctx, p, func(ev engine.Progress) error {
		// A fresh transfer may fall back to its initial stream if the first
		// split probe was rejected. Never mask a changed file or identity,
		// nor let a rejected probe misclassify a later network interruption.
		if ev.Status == task.Downloading && !ev.Segmented && p.Task.Downloaded == 0 {
			if problem := tr.takeFailure(); problem != nil && (problem.Issue == "conflict" || problem.Issue == "certificate") {
				return problem
			}
		}
		ev.Route = task.Direct
		return report(ev)
	})
	// The HTTP engine intentionally redacts arbitrary network errors. Restore
	// only our own sanitized protocol errors, never raw server/keyring text.
	var problem *engine.Problem
	if errors.As(err, &problem) && problem.Issue == "network" {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if problem := tr.takeFailure(); problem != nil {
			return problem
		}
	}
	return err
}
