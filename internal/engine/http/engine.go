// Package httpengine implements single- and multi-request HTTP transfers with independent
// logical checkpoints. Network ranges never determine the checksum block layout.
package httpengine

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"downplus/internal/engine"
	"downplus/internal/limiter"
	"downplus/internal/task"
)

type Engine struct{ Client *http.Client }

func New() *Engine {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = transportProxy
	transport.OnProxyConnectResponse = checkTunnel
	transport.DialContext = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.ResponseHeaderTimeout = 60 * time.Second
	transport.MaxConnsPerHost = task.MaxHTTPConnections
	transport.DisableCompression = true
	return &Engine{Client: &http.Client{Transport: transport}}
}
func (*Engine) Name() string { return "http" }
func (*Engine) Capabilities() engine.Capabilities {
	return engine.Capabilities{Resume: true, Verification: true, Segmented: true, SpeedLimit: true}
}
func (*Engine) Prepare(ctx context.Context, t task.Task) (engine.PreparedTask, error) {
	if _, err := task.ParseURL(t.URL); err != nil {
		return engine.PreparedTask{}, err
	}
	return engine.PreparedTask{Task: t}, ctx.Err()
}

type session struct {
	ctx                          context.Context
	client                       *http.Client
	t                            task.Task
	blocks                       []task.Block
	bad                          map[int64]bool
	report                       engine.Reporter
	allow, published             bool
	file                         *os.File
	count, high, total           int64
	originalHigh, unconfirmedEnd int64
	remote                       task.Resource
	firstSample                  *interval
	writer                       blockWriter
	limits                       limiter.Pair
	segmented                    bool
	connections                  int
	control                      *engine.TransferControl
	stats                        engine.TransferStats
	mapView                      *coverageView
	streamPos                    int64
	previewUntil                 time.Time
}

func (e *Engine) Run(ctx context.Context, p engine.PreparedTask, report engine.Reporter) (result error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	gaps, high, err := coverage(p.Task, p.Blocks)
	if err != nil {
		return err
	}
	s := &session{ctx: ctx, client: e.Client, t: p.Task, blocks: p.Blocks, bad: map[int64]bool{}, report: report,
		allow: p.AllowUncertain, high: high, total: p.Task.Total, count: p.Task.Downloaded}
	s.originalHigh = high
	s.control = p.Control
	s.stats.Synced = s.count
	s.stats.Mode = "checking"
	s.control.Store(s.stats)
	s.limits = limiter.Pair{Global: p.GlobalLimit, Task: p.TaskLimit}
	if p.TaskLimit == nil && p.Task.SpeedLimit > 0 {
		s.limits.Task = limiter.New(p.Task.SpeedLimit)
	}
	if err = s.open(); err != nil {
		return err
	}
	defer func() {
		if s.file != nil {
			if s.writer.dirty {
				if saveErr := s.commit(false); saveErr != nil {
					result = saveErr
				}
			}
			if closeErr := s.file.Close(); closeErr != nil && result == nil {
				result = writeFailure(closeErr)
			}
		}
	}()
	if s.count > 0 {
		if err = s.report(engine.Progress{Status: task.Verifying, Downloaded: s.count, Total: s.total}); err != nil {
			return err
		}
		if err = s.checkLocal(p.FullCheck || len(gaps) == 0 && !s.t.Checkpoint.Sealed); err != nil {
			return err
		}
	}
	if len(gaps) == 0 && len(s.bad) == 0 && s.t.Checkpoint.Sealed {
		s.remote = s.t.Checkpoint.Resource
		return s.finish()
	}
	if s.count == 0 {
		if err = s.start(); err != nil {
			return err
		}
	} else {
		if err = s.resume(gaps); err != nil {
			return err
		}
	}
	return s.finish()
}

func (s *session) resume(gaps []interval) error {
	if err := s.reserveSpace(); err != nil {
		return err
	}
	old := s.t.Checkpoint.Resource
	// Prefer a small bounded probe when sampling or repair is likely. A normal
	// pause/resume with an unchanged strong ETag needs just the payload GET.
	ready := false
	if len(gaps) == 0 || len(s.bad) > 0 || s.t.Checkpoint.Conflict || old.Source != fingerprint(s.t.URL) || (!strong(old.ETag) && s.t.Policy != task.Relaxed) {
		if err := s.preflight(); err != nil {
			// Some endpoints accept bytes=N- but ignore bytes=A-B. Only a real,
			// valid 206 for the missing suffix can lead to an informed override.
			if err != ignoredRange || s.t.Policy != task.Smart || s.t.Checkpoint.Conflict || len(s.bad) != 0 || len(gaps) != 1 || gaps[0].end >= 0 || gaps[0].start != s.count {
				return err
			}
			r, err := s.request(&gaps[0])
			if err != nil {
				return err
			}
			r.Close()
			if r.complete {
				return ignoredRange
			}
			if !s.allow {
				return engine.ProblemFor("uncertain", "服务器允许续传但拒绝局部抽样，无法确认文件版本。可更新地址或确认风险后尝试继续")
			}
		}
		ready = true
	}
	if workers := s.workerCount(); workers > 1 {
		used, err := s.split(gaps, workers, nil, ready)
		if used || err != nil {
			return err
		}
	}
	for _, gap := range gaps {
		for gap.end < 0 || gap.start < gap.end {
			if err := s.ctx.Err(); err != nil {
				return err
			}
			if s.total >= 0 && gap.start == s.total {
				break
			}
			r, err := s.request(&gap)
			if err != nil {
				return err
			}
			if r.complete {
				r.Close()
				if err = s.checkLocal(true); err != nil {
					return err
				}
				if err = s.authorize(); err != nil {
					return err
				}
				break
			}
			if !ready {
				if err = s.authorize(); err != nil {
					r.Close()
					return err
				}
				ready = true
			}
			err = s.stream(r, gap.start, gap.end < 0 && r.end == s.total)
			r.Close()
			if err != nil {
				return err
			}
			gap.start = r.end
			if gap.end < 0 && s.total == gap.start {
				break
			}
		}
	}
	return nil
}

func (s *session) preflight() error {
	windows := samples(s.blocks, s.bad, false)
	if len(windows) > 0 {
		q := windows[0]
		if err := s.compare(q); err != nil {
			return err
		}
		s.firstSample = &q
	} else {
		start := s.blocks[0].Start()
		if _, err := s.readRange(interval{start, start + 1}); err != nil {
			return err
		}
	}
	return s.authorize()
}
func (s *session) finish() error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if s.count != s.total || s.high != s.total {
		return badRange()
	}
	st, err := s.file.Stat()
	if err != nil || st.Size() != s.total {
		return disk()
	}
	if err = s.commit(false); err != nil {
		return err
	}
	if err = s.verify(); err != nil {
		return err
	}
	if err = s.ctx.Err(); err != nil {
		return err
	}
	if err = s.commit(true); err != nil {
		return err
	}
	err = s.file.Close()
	s.file = nil
	if err != nil {
		return writeFailure(err)
	}
	if s.published {
		return nil
	}
	// Create-if-absent: unlike Rename on Unix, a racing file can never be
	// overwritten. The manager unlinks the temporary name after SQLite commits.
	if err = os.Link(s.t.Partial(), s.t.Path()); err != nil {
		if diskFull(err) {
			return noSpace()
		}
		if errors.Is(err, os.ErrExist) {
			return engine.ProblemFor("io", "同名文件已存在，已保留下载结果")
		}
		return engine.ProblemFor("io", "无法发布文件，请检查同名文件、文件系统硬链接支持和保存目录")
	}
	return nil
}

func (s *session) verify() error {
	if s.t.ExpectedSHA256 == "" && s.t.ExpectedSHA512 == "" && s.remote.SHA256 == "" && s.remote.SHA512 == "" {
		return nil
	}
	if err := s.report(engine.Progress{Status: task.Verifying, Downloaded: s.count, Total: s.total}); err != nil {
		return err
	}
	h256, h512 := sha256.New(), sha512.New()
	r := io.NewSectionReader(s.file, 0, s.total)
	buf := make([]byte, 256<<10)
	for {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		n, err := r.Read(buf)
		if n > 0 {
			h256.Write(buf[:n])
			h512.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return disk()
		}
	}
	s.t.SHA256 = hex.EncodeToString(h256.Sum(nil))
	s.t.SHA512 = hex.EncodeToString(h512.Sum(nil))
	if different(s.t.ExpectedSHA256, s.t.SHA256) || different(s.t.ExpectedSHA512, s.t.SHA512) || different(s.remote.SHA256, s.t.SHA256) || different(s.remote.SHA512, s.t.SHA512) {
		return engine.ProblemFor("digest", "整文件摘要校验失败，已保留临时文件，未发布")
	}
	return nil
}
