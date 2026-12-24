package bt

import (
	"context"
	"errors"
	"os"
	"time"

	"downplus/internal/engine"
	"downplus/internal/task"
)

type transfer struct {
	*swarm
	t                          task.Task
	root                       *os.Root
	store                      *pieceStore
	report                     engine.Reporter
	last, saved                time.Time
	read, written              int64
	savedDownload, savedUpload int64
	sealed                     bool
}

func (j *transfer) sample() (engine.Progress, []byte, bool) {
	bits, checking := j.store.snapshot()
	view, done := j.m.progress(bits)
	stats := j.tor.Stats()
	j.peers(view, stats)
	now := time.Now()
	read, written := stats.BytesReadData.Int64(), stats.BytesWrittenData.Int64()
	p := engine.Progress{Status: task.Downloading, BT: view, Route: task.Direct, Segmented: true,
		Connections: stats.ActivePeers, Uploaded: j.t.Uploaded + written, Downloaded: done, Total: j.m.total,
		SHA256: j.t.SHA256, SHA512: j.t.SHA512}
	if elapsed := now.Sub(j.last).Seconds(); elapsed > 0 {
		p.Speed = int64(float64(read-j.read) / elapsed)
		p.UploadSpeed = int64(float64(written-j.written) / elapsed)
	}
	j.last, j.read, j.written = now, read, written
	if checking {
		p.Status = task.Verifying
	}
	return p, bits, checking
}

func (j *transfer) checkpoint(p engine.Progress, bits []byte) error {
	// The bitmap was captured before Sync, so it can never attest to a write
	// that occurred after the flush. Never count dirty but unverified chunks.
	if err := j.store.file.Sync(); err != nil {
		return diskError
	}
	st, err := j.store.file.Stat()
	if err != nil {
		return diskError
	}
	p.Checkpoint = &task.Checkpoint{Resource: task.Resource{Source: j.m.info.Hash}, BTPieces: bits,
		Sealed: j.sealed, ModTime: st.ModTime().UnixNano(), Sparse: true}
	j.saved = time.Now()
	j.savedDownload, j.savedUpload = p.Downloaded, p.Uploaded
	return j.report(p)
}

func (j *transfer) run(ctx context.Context) error {
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	var ratioCheck <-chan time.Time
	published := false
	for {
		p, bits, checking := j.sample()
		if published {
			p.Status = task.Seeding
			if p.Downloaded != p.Total {
				return diskError
			}
		}
		if ctx.Err() != nil {
			return j.stop(ctx.Err(), p, bits, checking)
		}
		if !checking && p.Downloaded == p.Total && !published {
			p.Status = task.Verifying
			if err := j.report(p); err != nil {
				return j.stop(err, p, bits, false)
			}
			if j.t.ExpectedSHA256 != "" || j.t.ExpectedSHA512 != "" {
				if err := j.checkpoint(p, bits); err != nil {
					return err
				}
				if err := j.digest(ctx); err != nil {
					return err
				}
				p.SHA256, p.SHA512 = j.t.SHA256, j.t.SHA512
			}
			// Seal before publishing. Recovery can then compare any files already
			// linked by an interrupted publication rather than overwriting them.
			j.sealed = true
			if err := j.checkpoint(p, bits); err != nil {
				return err
			}
			if err := j.publish(ctx); err != nil {
				return err
			}
			published = true
			p.Status = task.Seeding
			j.saved = time.Time{}
			if j.t.SeedRatio > 0 {
				// Monitor the light-weight counters more frequently than the UI
				// snapshots so a fast upload stops close to the requested ratio.
				monitor := time.NewTicker(20 * time.Millisecond)
				defer monitor.Stop()
				ratioCheck = monitor.C
			}
		}
		if published && (!j.t.Seed || p.Total == 0 || (j.t.SeedRatio > 0 && float64(p.Uploaded) >= float64(p.Total)*j.t.SeedRatio)) {
			j.tor.DisallowDataUpload()
			p.Status = task.Completed
			p.Speed, p.UploadSpeed = 0, 0
			return j.checkpoint(p, bits)
		}
		changed := j.savedDownload != p.Downloaded || j.savedUpload != p.Uploaded
		if !checking && (j.saved.IsZero() || changed && time.Since(j.saved) >= 2*time.Second) {
			firstSeed := published && j.saved.IsZero()
			if err := j.checkpoint(p, bits); err != nil {
				return err
			}
			if firstSeed {
				j.tor.AllowDataUpload()
			}
		}
		if err := j.report(p); err != nil {
			return j.stop(err, p, bits, checking)
		}
	ready:
		for {
			select {
			case <-ctx.Done():
				break ready
			case <-tick.C:
				break ready
			case <-ratioCheck:
				stats := j.client.ConnStats()
				if float64(j.t.Uploaded+stats.BytesWrittenData.Int64()) >= float64(p.Total)*j.t.SeedRatio {
					j.tor.DisallowDataUpload()
					break ready
				}
			case err := <-j.store.fault:
				p, bits, checking = j.sample()
				return j.stop(err, p, bits, checking)
			}
		}
	}
}

func (j *transfer) stop(cause error, p engine.Progress, bits []byte, checking bool) error {
	// During the initial recheck an older checkpoint may still reference
	// recoverable pieces. Do not replace it with an incomplete scan.
	if checking {
		return cause
	}
	if j.store.ctx.Err() != nil || errors.Is(cause, context.Canceled) || cause == diskError {
		j.tor.DisallowDataUpload()
		stats := j.tor.Stats()
		p.Uploaded = j.t.Uploaded + stats.BytesWrittenData.Int64()
		p.Speed, p.UploadSpeed = 0, 0
		if err := j.checkpoint(p, bits); err != nil {
			return err
		}
	}
	return cause
}
