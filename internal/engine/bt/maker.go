package bt

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"downplus/internal/task"
)

// MakerSelection binds a native choice to a particular filesystem object. Only
// its display name and one-use identifier are sent to the desktop WebView.
type MakerSelection struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Directory bool   `json:"directory"`
	path      string
	info      os.FileInfo
}

type MakerStatus struct {
	ID          string `json:"id"`
	Phase       string `json:"phase"`
	Name        string `json:"name"`
	Directory   bool   `json:"directory"`
	Files       int    `json:"files"`
	Size        int64  `json:"size"`
	Done        int64  `json:"done"`
	PieceLength int64  `json:"pieceLength"`
	Pieces      int    `json:"pieces"`
	Output      string `json:"output"`
	Hash        string `json:"hash"`
	Magnet      string `json:"magnet"`
	Uploaded    int64  `json:"uploaded"`
	Peers       int    `json:"peers"`
	Issue       string `json:"issue,omitempty"`
}

func (c *MakerSelection) Initial() MakerStatus {
	return MakerStatus{ID: c.ID, Name: c.Name, Directory: c.Directory, Phase: "scanning"}
}

var (
	errMakerSource  = errors.New("source")
	errMakerChanged = errors.New("changed")
	errMakerEmpty   = errors.New("empty")
	errMakerLimit   = errors.New("limit")
	errMakerOutput  = errors.New("output")
	errMakerOptions = errors.New("invalid torrent options")
)

func SelectTorrentSource(path string, folder bool) (*MakerSelection, error) {
	path = filepath.Clean(path)
	name := filepath.Base(path)
	if !filepath.IsAbs(path) || strings.HasPrefix(filepath.VolumeName(path), `\\`) || !component(name) {
		return nil, errMakerSource
	}
	st, err := os.Lstat(path)
	// On Windows SameFile resolves the path-based identity lazily. Pin it now.
	if err != nil || st.IsDir() != folder || (!folder && !st.Mode().IsRegular()) || st.Mode()&os.ModeSymlink != 0 || !os.SameFile(st, st) {
		return nil, errMakerSource
	}
	return &MakerSelection{ID: rand.Text(), Name: name, Directory: folder, path: path, info: st}, nil
}

type MakerOptions struct {
	trackers    metainfo.AnnounceList
	seed        bool
	uploadLimit int64
	ratio       float64
}

// Validate before showing the save dialog. Never silently discard a bad
// tracker: the torrent and its magnet must advertise the same endpoints.
func NewMakerOptions(raw string, seed bool, uploadLimit int64, ratio float64) (MakerOptions, error) {
	if len(raw) > 16<<10 || !task.ValidSpeedLimit(uploadLimit) || math.IsNaN(ratio) || ratio < 0 || ratio > 10000 {
		return MakerOptions{}, errMakerOptions
	}
	opts := MakerOptions{seed: seed, uploadLimit: uploadLimit, ratio: ratio}
	seen := make(map[string]bool)
	for line := range strings.Lines(raw) {
		line = strings.TrimSpace(line)
		if line == "" || seen[line] {
			continue
		}
		u, err := url.Parse(line)
		if err != nil || len(line) > 4096 || len(seen) >= 32 || strings.ContainsAny(line, `#\`) || strings.IndexFunc(line, unicode.IsSpace) >= 0 ||
			u.Hostname() == "" || u.User != nil || strings.HasSuffix(u.Host, ":") || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "udp") {
			return MakerOptions{}, errMakerOptions
		}
		if u.Port() != "" || u.Scheme == "udp" {
			if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
				return MakerOptions{}, errMakerOptions
			}
		}
		seen[line] = true
		opts.trackers = append(opts.trackers, []string{line})
	}
	return opts, nil
}

// MakeTorrent runs synchronously on the desktop's worker. Only a successful
// publication can start networking. The result outlives a stopped/failed seed.
func (e *Engine) MakeTorrent(ctx context.Context, choice *MakerSelection, output string, opts MakerOptions, report func(MakerStatus)) MakerStatus {
	p := choice.Initial()
	job := makerJob{choice: choice, status: &p, report: report}
	defer job.close()
	mi, magnet, err := job.export(ctx, output, opts.trackers)
	if err != nil {
		p.Phase = "failed"
		switch {
		case ctx.Err() != nil:
			p.Phase = "cancelled"
		case errors.Is(err, errMakerEmpty), errors.Is(err, errMakerChanged), errors.Is(err, errMakerLimit), errors.Is(err, errMakerOutput):
			p.Issue = err.Error()
		default:
			p.Issue = "source"
		}
		return p
	}
	p.Output, p.Hash, p.Magnet = filepath.Base(output), mi.HashInfoBytes().HexString(), magnet
	if opts.seed && ctx.Err() == nil {
		if err := job.seed(ctx, e, mi, opts); err != nil && ctx.Err() == nil {
			p.Issue = "seed"
		}
	}
	p.Phase, p.Peers = "done", 0
	return p
}

func (j *makerJob) export(ctx context.Context, output string, trackers metainfo.AnnounceList) (*metainfo.MetaInfo, string, error) {
	name := filepath.Base(output)
	if !filepath.IsAbs(output) || !component(name) || !strings.EqualFold(filepath.Ext(name), ".torrent") {
		return nil, "", errMakerOutput
	}
	dir, err := os.OpenRoot(filepath.Dir(output))
	if err != nil {
		return nil, "", errMakerOutput
	}
	defer dir.Close()
	if _, err := dir.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return nil, "", errMakerOutput
	}
	if err := j.scan(ctx); err != nil {
		return nil, "", err
	}
	info, err := j.hash(ctx)
	if err != nil {
		return nil, "", err
	}
	encoded, err := bencode.Marshal(info)
	if err != nil || len(encoded) > maxMetadata {
		return nil, "", errMakerLimit
	}
	mi := &metainfo.MetaInfo{InfoBytes: encoded, CreatedBy: "DownPlus", CreationDate: time.Now().Unix(), AnnounceList: trackers}
	if len(trackers) != 0 {
		mi.Announce = trackers[0][0]
	}
	// Apply the same portability and layout rules as a subsequent import.
	if _, err := describe(mi); err != nil {
		return nil, "", errMakerSource
	}
	magnet, err := mi.MagnetV2()
	if err != nil {
		return nil, "", errMakerSource
	}
	var b bytes.Buffer
	if mi.Write(&b) != nil || b.Len() > maxMetadata {
		return nil, "", errMakerLimit
	}
	if err := j.recheck(ctx); err != nil {
		return nil, "", err
	}
	if err := writeNewMetadata(ctx, dir, name, b.Bytes()); err != nil {
		return nil, "", errMakerOutput
	}
	return mi, magnet.String(), nil
}
