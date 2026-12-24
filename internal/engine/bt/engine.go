// Package bt implements isolated BitTorrent jobs using anacrolix/torrent.
package bt

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/anacrolix/torrent"
	"golang.org/x/time/rate"

	"downplus/internal/engine"
	"downplus/internal/task"
)

type Engine struct {
	dir       string
	newClient func(*torrent.ClientConfig) (*torrent.Client, error)
}

var _ engine.Engine = (*Engine)(nil)

func New(dataDir string) *Engine { return &Engine{dir: dataDir, newClient: torrent.NewClient} }
func (*Engine) Name() string     { return "bt" }
func (*Engine) Capabilities() engine.Capabilities {
	return engine.Capabilities{Resume: true, Verification: true, Segmented: true, SpeedLimit: true, Upload: true, FileSelect: true}
}

func validate(t task.Task) (source, error) {
	s, err := parseSource(t.URL)
	if err != nil {
		return s, err
	}
	if !filepath.IsAbs(t.Directory) || !component(t.Name) || !component(t.ID) || t.Partial() != t.Path()+"."+t.ID+".downplus" {
		return s, badPath
	}
	if prev := t.Checkpoint.Resource.Source; prev != "" && prev != s.hash.HexString() {
		return s, wrongHash
	}
	if !task.ValidSpeedLimit(t.SpeedLimit) || !task.ValidSpeedLimit(t.UploadLimit) || t.SeedRatio < 0 || t.SeedRatio > 10000 || math.IsNaN(t.SeedRatio) || t.MaxConnections < 0 || t.MaxConnections > task.DefaultMaxConnections {
		return s, engine.ProblemFor("torrent", "请检查上传、下载限速、连接数和分享率")
	}
	return s, nil
}

func (e *Engine) Prepare(ctx context.Context, t task.Task) (engine.PreparedTask, error) {
	if err := ctx.Err(); err != nil {
		return engine.PreparedTask{}, err
	}
	if _, err := validate(t); err != nil {
		return engine.PreparedTask{}, err
	}
	return engine.PreparedTask{Task: t}, nil
}

func clientConfig(t task.Task, private bool) *torrent.ClientConfig {
	cfg := torrent.NewDefaultClientConfig()
	cfg.ListenPort = 0
	cfg.NoDefaultPortForwarding = true
	cfg.DisableWebtorrent, cfg.DisableWebseeds = true, true
	cfg.NoDHT, cfg.DisablePEX = private, private
	cfg.DefaultStorage = &pieceStore{}          // no implicit file backend or completion database
	cfg.Slogger = slog.New(slog.DiscardHandler) // third-party logs can contain tracker keys
	cfg.Seed, cfg.NoUpload = t.Seed, !t.Seed
	if t.UploadLimit > 0 {
		// The burst must fit a full BitTorrent request. The library also
		// refuses requests larger than this burst when a limit is set.
		cfg.UploadRateLimiter = rate.NewLimiter(rate.Limit(t.UploadLimit), 16<<10)
	}
	if t.MaxConnections > 0 {
		cfg.EstablishedConnsPerTorrent = t.MaxConnections
	}
	return cfg
}

type swarm struct {
	client *torrent.Client
	tor    *torrent.Torrent
	m      *layout
}

func (w *swarm) close() {
	if w.client != nil {
		w.client.Close()
	}
}

func (e *Engine) open(ctx context.Context, s source, t task.Task, inspect bool) (*swarm, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := e.cache()
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	mi, err := loadCache(dir, s.hash)
	if errors.Is(err, os.ErrNotExist) {
		if s.local {
			return nil, engine.ProblemFor("missing", "找不到种子缓存，请重新导入原种子文件")
		}
	} else if err != nil {
		return nil, err
	}
	var w swarm
	var private bool
	if mi != nil {
		w.m, err = describe(mi)
		if err != nil {
			return nil, err
		}
		private = w.m.private
		if private {
			s.trackers, s.peers = nil, nil
		}
		s.trackers, w.m.info.Trackers = trackerList(append(s.trackers, mi.UpvertedAnnounceList()...))
		if inspect {
			return &w, nil
		}
		if err := w.m.selectFiles(t.Input); err != nil {
			return nil, err
		}
	}
	cl, err := e.newClient(clientConfig(t, private))
	if err != nil {
		return nil, engine.ProblemFor("network", "无法启动 BT 客户端，请检查网络和端口")
	}
	w.client = cl
	success := false
	defer func() {
		if !success {
			w.close()
		}
	}()
	// No storage is opened, and no data requested or served, before path,
	// selection, and identity validation, even for metadata learned via BEP 9.
	spec := &torrent.TorrentSpec{Trackers: s.trackers, PeerAddrs: s.peers}
	spec.InfoHash, spec.DeferStorageOpen = s.hash, true
	if mi != nil {
		spec.InfoBytes = mi.InfoBytes
	}
	w.tor, _, err = cl.AddTorrentSpec(spec)
	if err != nil {
		return nil, badMetadata
	}
	timer := time.NewTimer(90 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, engine.ProblemFor("network", "等待 BT 元数据超时，请检查网络或种子活跃度")
	case <-w.tor.GotInfo():
	}
	if mi == nil {
		got := w.tor.Metainfo()
		if got.HashInfoBytes() != s.hash {
			return nil, wrongHash
		}
		w.m, err = describe(&got)
		if err != nil {
			return nil, err
		}
		var b bytes.Buffer
		if got.Write(&b) != nil {
			return nil, badMetadata
		}
		if err := saveCache(dir, s.hash, b.Bytes()); err != nil {
			return nil, err
		}
		if !inspect {
			if err := w.m.selectFiles(t.Input); err != nil {
				return nil, err
			}
		}
	}
	success = true
	return &w, nil
}

func (w *swarm) peers(view *task.TorrentInfo, stats torrent.TorrentStats) {
	view.Seeds = stats.ConnectedSeeders
	view.Leeches = max(0, stats.ActivePeers-stats.ConnectedSeeders)
	for _, peer := range w.tor.PeerConns() {
		if addr, err := netip.ParseAddrPort(peer.RemoteAddr.String()); err == nil {
			view.Peers = append(view.Peers, addr.String())
		}
	}
	slices.Sort(view.Peers)
}

// Inspect is offline on a cache hit. A miss for a magnet opens a temporary
// metadata-only client, not a download task.
func (e *Engine) Inspect(ctx context.Context, raw string) (*task.TorrentInfo, error) {
	s, err := parseSource(raw)
	if err != nil {
		return nil, err
	}
	w, err := e.open(ctx, s, task.Task{}, true)
	if err != nil {
		return nil, err
	}
	defer w.close()
	if w.tor != nil {
		w.peers(&w.m.info, w.tor.Stats())
	}
	return &w.m.info, nil
}

func (e *Engine) Run(ctx context.Context, p engine.PreparedTask, report engine.Reporter) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	t := p.Task
	s, err := validate(t)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(t.Directory)
	if err != nil {
		return diskError
	}
	defer root.Close()
	if st, err := root.Lstat(t.Name); !errors.Is(err, os.ErrNotExist) {
		if err != nil || !t.Checkpoint.Sealed || t.Checkpoint.Resource.Source == "" || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return occupied
		}
	}
	w, err := e.open(ctx, s, t, false)
	if err != nil {
		return err
	}
	var file *os.File
	ioCtx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel() // unblock writes waiting for a shared rate budget before Close
		w.close()
		if file != nil {
			file.Close()
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err = openPartial(root, t, w.m.header(t))
	if err != nil {
		return err
	}
	st, err := newStore(ioCtx, p, w.m, w.tor.Info(), file)
	if err != nil {
		return err
	}
	w.tor.DisallowDataUpload()
	w.tor.SetOnWriteChunkError(st.fail)
	if err := w.tor.OpenStorage(ctx, st); err != nil {
		return diskError
	}
	priorities := [...]torrent.PiecePriority{torrent.PiecePriorityNone, torrent.PiecePriorityNormal, torrent.PiecePriorityHigh, torrent.PiecePriorityReadahead}
	for i, f := range w.tor.Files() {
		if f.Length() > 0 {
			f.SetPriority(priorities[w.m.info.Files[i].Priority])
		}
	}
	job := transfer{swarm: w, t: t, root: root, store: st, report: report, last: time.Now(), sealed: t.Checkpoint.Sealed}
	return job.run(ctx)
}
