package bt

import (
	"context"
	"crypto/sha1"
	"io"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"downplus/internal/task"
)

// This storage has no writable file or download checkpoint. Serve only bytes
// matching the exported hash, even if a file was edited in place and its
// timestamp didn't change. Cache a bounded number of verified pieces so each
// 16 KiB peer request doesn't need to re-read the entire piece.
type seedStore struct {
	ctx   context.Context
	root  *os.Root
	files []makerFile
	hash  metainfo.Hash
	size  int64
	fault chan struct{}

	mu    sync.Mutex
	cache []verifiedPiece
}

type verifiedPiece struct {
	index int
	data  []byte
}

type seedPiece struct {
	s *seedStore
	p metainfo.Piece
}

func (s *seedStore) OpenTorrent(_ context.Context, info *metainfo.Info, hash metainfo.Hash) (storage.TorrentImpl, error) {
	if s.hash != hash || len(s.files) == 0 || info.TotalLength() != s.size {
		return storage.TorrentImpl{}, badMetadata
	}
	return storage.TorrentImpl{Piece: func(p metainfo.Piece) storage.PieceImpl {
		return seedPiece{s, p}
	}}, nil
}

func (p seedPiece) Completion() storage.Completion {
	return storage.Completion{Ok: true, Complete: true}
}
func (p seedPiece) MarkComplete() error                { return nil }
func (p seedPiece) WriteAt([]byte, int64) (int, error) { return 0, os.ErrPermission }
func (p seedPiece) MarkNotComplete() error {
	select {
	case p.s.fault <- struct{}{}:
	default:
	}
	return errMakerChanged
}

func (p seedPiece) ReadAt(b []byte, off int64) (int, error) {
	s := p.s
	base := p.p.Offset()
	length := min(s.size-base, p.p.Info.PieceLength)
	if off < 0 || off > length {
		return 0, io.EOF
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	slot := &s.cache[p.p.Index()%len(s.cache)]
	if slot.data == nil || slot.index != p.p.Index() {
		data := slot.data
		slot.data = nil
		if int64(cap(data)) < length {
			data = make([]byte, length)
		}
		data = data[:length]
		if s.read(data, base) != nil || sha1.Sum(data) != p.p.V1Hash().Value {
			return 0, p.MarkNotComplete()
		}
		*slot = verifiedPiece{p.p.Index(), data}
	}
	n := copy(b, slot.data[off:])
	if n < len(b) {
		return n, io.EOF
	}
	return n, nil
}

func (s *seedStore) read(b []byte, at int64) error {
	i := sort.Search(len(s.files), func(i int) bool {
		f := s.files[i]
		return f.offset+f.info.Size() > at
	})
	for ; len(b) > 0 && i < len(s.files); i++ {
		if s.ctx.Err() != nil {
			return s.ctx.Err()
		}
		src := s.files[i]
		off := at - src.offset
		n := min(int64(len(b)), src.info.Size()-off)
		if n == 0 {
			continue
		}
		f, err := src.open(s.root)
		if err != nil {
			return err
		}
		_, err = f.ReadAt(b[:n], off)
		f.Close()
		if err != nil {
			return err
		}
		b, at = b[n:], at+n
	}
	if len(b) != 0 {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (j *makerJob) seed(ctx context.Context, e *Engine, mi *metainfo.MetaInfo, opts MakerOptions) error {
	p := j.status
	store := &seedStore{ctx: ctx, root: j.root, files: j.files, hash: mi.HashInfoBytes(), size: p.Size,
		fault: make(chan struct{}, 1), cache: make([]verifiedPiece, min(64, (32<<20)/p.PieceLength))}
	cfg := clientConfig(task.Task{Input: task.Input{Seed: true, UploadLimit: opts.uploadLimit}}, false)
	cfg.DefaultStorage = store
	cl, err := e.newClient(cfg)
	if err != nil {
		return err
	}
	defer cl.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		return err
	}
	spec.DisallowDataDownload = true
	tor, _, err := cl.AddTorrentSpec(spec)
	if err != nil {
		return err
	}
	tor.DisallowDataDownload()
	if !tor.Seeding() || tor.BytesCompleted() != p.Size {
		return badMetadata
	}
	p.Phase = "seeding"
	j.notify(true)
	interval := 500 * time.Millisecond
	if opts.ratio > 0 {
		interval = 20 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	defer func() {
		tor.DisallowDataUpload()
		stats := tor.Stats()
		p.Uploaded = stats.BytesWrittenData.Int64()
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-store.fault:
			return errMakerChanged
		case <-ticker.C:
			stats := tor.Stats()
			p.Uploaded, p.Peers = stats.BytesWrittenData.Int64(), stats.ActivePeers
			if opts.ratio > 0 && float64(p.Uploaded) >= float64(p.Size)*opts.ratio {
				return nil
			}
			j.notify(false)
		}
	}
}
