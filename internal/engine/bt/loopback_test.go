package bt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"downplus/internal/engine"
	"downplus/internal/limiter"
	"downplus/internal/task"
)

// Both ends are real TCP BitTorrent clients. No public trackers, bootstrap
// hosts, WebRTC, port mappings, PEX, web seeds or non-loopback sockets.
func isolate(cfg *torrent.ClientConfig) {
	cfg.SetListenAddr("127.0.0.1:0")
	cfg.DisableIPv6, cfg.DisableUTP = true, true
	cfg.NoDHT, cfg.DisablePEX, cfg.DisableTrackers = true, true, true
	cfg.NoDefaultPortForwarding, cfg.DisableWebtorrent, cfg.DisableWebseeds = true, true, true
}

func isolated(dir string) *Engine {
	e := New(dir)
	e.newClient = func(cfg *torrent.ClientConfig) (*torrent.Client, error) {
		isolate(cfg)
		return torrent.NewClient(cfg)
	}
	return e
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func meta(t *testing.T, info metainfo.Info) *metainfo.MetaInfo {
	t.Helper()
	b, err := bencode.Marshal(info)
	must(t, err)
	return &metainfo.MetaInfo{InfoBytes: b}
}

func fixture(t *testing.T, dir string, mi *metainfo.MetaInfo) string {
	t.Helper()
	name := filepath.Join(dir, "source.torrent")
	var b bytes.Buffer
	must(t, mi.Write(&b))
	must(t, os.WriteFile(name, b.Bytes(), 0600))
	return name
}

func localPeer(t *testing.T, dir string, mi *metainfo.MetaInfo, seed bool) (*torrent.Client, *torrent.Torrent) {
	t.Helper()
	cfg := torrent.NewDefaultClientConfig()
	isolate(cfg)
	cfg.DataDir, cfg.Seed = dir, seed
	cl, err := torrent.NewClient(cfg)
	must(t, err)
	t.Cleanup(func() { cl.Close() })
	tor, err := cl.AddTorrent(mi)
	must(t, err)
	if seed {
		select {
		case <-tor.Complete().On():
		case <-time.After(5 * time.Second):
			t.Fatal("local seed did not verify")
		}
	}
	return cl, tor
}

func localSeed(t *testing.T, data []byte) (*metainfo.MetaInfo, string, *torrent.Torrent) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.bin")
	must(t, os.WriteFile(path, data, 0600))
	info := metainfo.Info{PieceLength: 16 << 10}
	must(t, info.BuildFromFilePath(path))
	mi := meta(t, info)
	cl, tor := localPeer(t, dir, mi, true)
	return mi, fmt.Sprintf("magnet:?xt=urn:btih:%s&x.pe=127.0.0.1:%d", mi.HashInfoBytes().HexString(), cl.LocalPort()), tor
}

func persist(x *task.Task, p engine.Progress) {
	if p.Checkpoint == nil {
		return
	}
	x.Checkpoint = *p.Checkpoint
	x.Downloaded, x.Total, x.Uploaded, x.BT = p.Downloaded, p.Total, p.Uploaded, p.BT
	x.SHA256, x.SHA512 = p.SHA256, p.SHA512
}

func TestLocalMagnetMetadataAndCache(t *testing.T) {
	mi, magnet, _ := localSeed(t, bytes.Repeat([]byte("metadata"), 10000))
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	view, err := isolated(dir).Inspect(ctx, magnet)
	must(t, err)
	if view.Hash != mi.HashInfoBytes().HexString() || view.Files[0].Size != 80000 || view.CompletedPieces != 0 {
		t.Fatal(view)
	}
	e := isolated(dir)
	e.newClient = func(*torrent.ClientConfig) (*torrent.Client, error) { t.Fatal("metadata cache miss"); return nil, nil }
	for _, raw := range []string{view.Hash, "torrent://" + view.Hash, magnet} {
		v, err := e.Inspect(ctx, raw)
		must(t, err)
		if v.Hash != view.Hash || v.Name != view.Name {
			t.Fatal(v)
		}
	}
	entries, err := os.ReadDir(dir)
	must(t, err)
	if len(entries) != 1 || entries[0].Name() != "torrents" {
		t.Fatal(entries)
	}
}

func TestLocalPauseRestartRepairSeedAndRatio(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789abcdef"), 1<<15)
	mi, magnet, seed := localSeed(t, data)
	app := t.TempDir()
	e := isolated(app)
	local, err := e.Import(fixture(t, t.TempDir(), mi))
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	view, err := e.Inspect(ctx, magnet)
	must(t, err)
	if local != "torrent://"+view.Hash {
		t.Fatal(local, view)
	}
	digest := sha256.Sum256(data)
	x, err := task.New(task.Input{URL: magnet, Name: "bundle", Directory: t.TempDir(), Seed: true, UploadLimit: 128 << 10, ExpectedSHA256: hex.EncodeToString(digest[:])})
	must(t, err)
	p, err := e.Prepare(ctx, x)
	must(t, err)
	p.GlobalLimit = limiter.New(160 << 10)
	paused, pause := context.WithCancel(ctx)
	defer pause()
	var before *task.TorrentInfo
	err = e.Run(paused, p, func(pr engine.Progress) error {
		persist(&x, pr)
		if pr.Checkpoint == nil && pr.Downloaded >= 2*(16<<10) && pr.Downloaded < pr.Total {
			before = pr.BT
			pause()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || before == nil || before.CompletedPieces < 2 || before.Seeds != 1 || len(before.Peers) != 1 || !strings.HasPrefix(before.Peers[0], "127.0.0.1:") {
		t.Fatal("pause", err, before)
	}
	if x.Downloaded == 0 || x.Downloaded >= x.Total || x.Checkpoint.Sealed || len(x.Checkpoint.BTPieces) == 0 {
		t.Fatal(x)
	}
	if _, err := os.Lstat(x.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("premature publication", err)
	}
	// Damage one verified piece after the pause. A full check must keep the
	// other good pieces and retrieve only missing/corrupt data.
	file, err := os.OpenFile(x.Partial(), os.O_RDWR, 0)
	must(t, err)
	for i := range before.Pieces {
		if has(x.Checkpoint.BTPieces, i) {
			_, err = file.WriteAt([]byte{0xff}, sha256.Size+int64(i)*(16<<10))
			must(t, err)
			break
		}
	}
	must(t, file.Close())
	initial := seed.Stats()
	cached := before.Files[0].Downloaded
	e = isolated(app)
	p, err = e.Prepare(ctx, x)
	must(t, err)
	p.FullCheck = true
	seeding, stop := context.WithCancel(ctx)
	defer stop()
	err = e.Run(seeding, p, func(pr engine.Progress) error {
		persist(&x, pr)
		if pr.Status == task.Seeding && pr.Checkpoint == nil {
			stop()
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || !x.Checkpoint.Sealed || x.Downloaded != int64(len(data)) || x.SHA256 != x.ExpectedSHA256 || before.Files[0].Downloaded != cached {
		t.Fatal("resume", err, x)
	}
	stats := seed.Stats()
	if sent := stats.BytesWrittenData.Int64() - initial.BytesWrittenData.Int64(); sent <= 0 || sent >= int64(len(data)) {
		t.Fatalf("sent %d of %d after repair", sent, len(data))
	}
	b, err := os.ReadFile(filepath.Join(x.Path(), "sample.bin"))
	must(t, err)
	if !bytes.Equal(b, data) {
		t.Fatal("wrong published bytes")
	}

	// Restart a paused seed, attach a fresh leecher and stop automatically at
	// the requested cumulative ratio (including a prior upload checkpoint).
	x.URL = local
	x.SeedRatio = 0.25
	x.Uploaded = 1 << 14
	_, leecher := localPeer(t, t.TempDir(), mi, false)
	e = isolated(app)
	var active *torrent.Client
	e.newClient = func(cfg *torrent.ClientConfig) (*torrent.Client, error) {
		isolate(cfg)
		cl, err := torrent.NewClient(cfg)
		active = cl
		return cl, err
	}
	p, err = e.Prepare(ctx, x)
	must(t, err)
	started := time.Time{}
	var measured bool
	err = e.Run(ctx, p, func(pr engine.Progress) error {
		persist(&x, pr)
		if pr.UploadSpeed > 0 {
			measured = true
		}
		if pr.Status == task.Seeding && pr.Checkpoint == nil && started.IsZero() {
			started = time.Now()
			leecher.DownloadAll()
			leecher.AddClientPeer(active)
		}
		return nil
	})
	must(t, err)
	if started.IsZero() || time.Since(started) < 500*time.Millisecond || !measured || x.Uploaded < 128<<10 || x.Uploaded >= int64(len(data)) {
		t.Fatal("seed limits", started, measured, x.Uploaded)
	}
	if st := leecher.Stats(); st.BytesReadData.Int64() == 0 {
		t.Fatal("no seeded data received")
	}
	x.Status = task.Completed
	must(t, e.Cleanup(x))
	must(t, e.Cleanup(x))
	if _, err := os.Stat(x.Partial()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial not cleaned", err)
	}
}
