package bt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"downplus/internal/engine"
	"downplus/internal/task"
)

func makerFixture(t *testing.T, folder bool) (*MakerSelection, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "样例 & notes.bin")
	if folder {
		must(t, os.MkdirAll(filepath.Join(path, "dir"), 0700))
		for name, b := range map[string][]byte{
			"dir/a":   bytes.Repeat([]byte("123"), 9601),
			"dir/b":   nil,
			"dir/c":   bytes.Repeat([]byte("test"), 55100),
			"dir.txt": []byte("Hello"),
			".hidden": []byte("also in scope"),
		} {
			must(t, os.WriteFile(filepath.Join(path, name), b, 0600))
		}
	} else {
		must(t, os.WriteFile(path, bytes.Repeat([]byte("abc"), 1<<15), 0600))
	}
	choice, err := SelectTorrentSource(path, folder)
	must(t, err)
	return choice, filepath.Join(t.TempDir(), "export.torrent")
}

func TestLocalMakerRoundTrip(t *testing.T) {
	for _, folder := range []bool{false, true} {
		t.Run(fmt.Sprint(folder), func(t *testing.T) {
			c, out := makerFixture(t, folder)
			e := New(t.TempDir())
			e.newClient = func(*torrent.ClientConfig) (*torrent.Client, error) {
				t.Fatal("offline creation started a client")
				return nil, nil
			}
			trackers := []string{"https://example.invalid/announce?x=1&token=a%20b", "udp://tracker.invalid:6969/announce"}
			opts, err := NewMakerOptions("  "+trackers[0]+" \r\n"+trackers[1]+"\n\n"+trackers[0], false, 0, 0)
			must(t, err)
			var last MakerStatus
			p := e.MakeTorrent(t.Context(), c, out, opts, func(next MakerStatus) {
				if next.ID != c.ID || next.Done < last.Done || next.Done > next.Size || next.Phase == "seeding" {
					t.Fatal(next)
				}
				last = next
			})
			if p.Phase != "done" || p.Issue != "" || p.Done != p.Size || p.Files < 1 || last.Phase != "hashing" || last.Done != p.Size || p.Output != filepath.Base(out) {
				t.Fatal(p, last)
			}
			mi, err := metainfo.LoadFromFile(out)
			must(t, err)
			info, err := mi.UnmarshalInfo()
			must(t, err)
			var want metainfo.Info
			must(t, want.BuildFromFilePath(c.path))
			if !bytes.Equal(info.Pieces, want.Pieces) || info.IsDir() != folder || info.Name != c.Name || p.Pieces != info.NumPieces() || p.PieceLength != info.PieceLength || p.Size != info.TotalLength() || !bytes.Equal(mi.InfoBytes, meta(t, want).InfoBytes) {
				t.Fatal("noncanonical info or wrong cross-file pieces", p)
			}
			magnet, err := metainfo.ParseMagnetV2Uri(p.Magnet)
			must(t, err)
			if !magnet.InfoHash.Ok || magnet.InfoHash.Value != mi.HashInfoBytes() || magnet.DisplayName != c.Name || mi.Announce != trackers[0] || !slices.Equal(magnet.Trackers, trackers) {
				t.Fatal(magnet)
			}
			local, err := e.Import(out)
			must(t, err)
			if local != "torrent://"+p.Hash {
				t.Fatal(local)
			}
			view, err := e.Inspect(t.Context(), p.Magnet)
			must(t, err)
			if view.Hash != p.Hash || len(view.Files) != p.Files || view.Name != c.Name {
				t.Fatal(view)
			}
			if folder && (p.Files != 5 || view.Files[0].Path != ".hidden" || view.Files[3].Size != 0) {
				t.Fatal(view.Files)
			}
		})
	}
}

func TestLocalMakerRejectsInvalidTrackers(t *testing.T) {
	for _, raw := range []string{"ftp://example.invalid", "udp://host", "udp://host:0", "https://user@example.invalid", "http://host:70000", "https://host#foo", "https://", "https://host/a b", strings.Repeat("\n", (16<<10)+1)} {
		if _, err := NewMakerOptions(raw, false, 0, 0); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
	var lines strings.Builder
	for i := range 33 {
		fmt.Fprintf(&lines, "https://example.invalid/%d\n", i)
	}
	if _, err := NewMakerOptions(lines.String(), true, 0, 0); err == nil {
		t.Fatal("too many trackers")
	}
}

func TestLocalMakerNoPartialOrOverwrite(t *testing.T) {
	for _, mode := range []string{"cancel", "mutate", "replace", "race", "occupied", "hardlink", "symlink", "empty"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c, out := makerFixture(t, mode == "mutate" || mode == "symlink")
			var issue string
			switch mode {
			case "occupied":
				must(t, os.WriteFile(out, []byte("existing"), 0600))
				issue = "output"
			case "hardlink":
				must(t, os.Link(c.path, c.path+".second"))
				issue = "source"
			case "symlink":
				if err := os.Symlink(t.TempDir(), filepath.Join(c.path, "link")); err != nil {
					t.Skip(err)
				}
				issue = "source"
			case "empty":
				must(t, os.Truncate(c.path, 0))
				var err error
				c, err = SelectTorrentSource(c.path, false)
				must(t, err)
				issue = "empty"
			case "replace":
				must(t, os.Rename(c.path, c.path+".original"))
				must(t, os.WriteFile(c.path, make([]byte, c.info.Size()), 0600))
				must(t, os.Chtimes(c.path, c.info.ModTime(), c.info.ModTime()))
				issue = "changed"
			}
			e := New(t.TempDir())
			e.newClient = func(*torrent.ClientConfig) (*torrent.Client, error) {
				t.Fatal("failed export started a client")
				return nil, nil
			}
			p := e.MakeTorrent(ctx, c, out, MakerOptions{seed: true}, func(p MakerStatus) {
				if p.Phase != "hashing" {
					return
				}
				if mode == "cancel" {
					cancel()
				}
				if p.Done == p.Size && issue == "" {
					switch mode {
					case "mutate":
						must(t, os.WriteFile(filepath.Join(c.path, ".hidden"), []byte("edited"), 0600))
						issue = "changed"
					case "race":
						must(t, os.WriteFile(out, []byte("existing"), 0600))
						issue = "output"
					}
				}
			})
			phase := "failed"
			if mode == "cancel" {
				phase = "cancelled"
			}
			if p.Phase != phase || p.Issue != issue || p.Magnet != "" {
				t.Fatal(p)
			}
			entries, err := os.ReadDir(filepath.Dir(out))
			must(t, err)
			if issue == "output" {
				b, err := os.ReadFile(out)
				if err != nil || string(b) != "existing" || len(entries) != 1 {
					t.Fatal("overwrote destination", err, entries)
				}
			} else if len(entries) != 0 {
				t.Fatal("output leaked", entries)
			}
		})
	}
}

func TestLocalMakerSeedLoopback(t *testing.T) {
	c, out := makerFixture(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	e := isolated(t.TempDir())
	var active *torrent.Client
	e.newClient = func(cfg *torrent.ClientConfig) (*torrent.Client, error) {
		if !cfg.Seed || cfg.NoUpload || cfg.UploadRateLimiter.Limit() != 512<<10 {
			return nil, errors.New("incorrect upload settings")
		}
		isolate(cfg)
		cl, err := torrent.NewClient(cfg)
		active = cl
		return cl, err
	}
	result := make(chan MakerStatus, 1)
	started := make(chan string, 1)
	go func() {
		var sent bool
		result <- e.MakeTorrent(ctx, c, out, MakerOptions{seed: true, uploadLimit: 512 << 10, ratio: 1}, func(p MakerStatus) {
			if p.Phase == "seeding" && !sent {
				sent = true
				started <- fmt.Sprintf("%s&x.pe=127.0.0.1:%d", p.Magnet, active.LocalPort())
			}
		})
	}()
	var magnet string
	select {
	case magnet = <-started:
	case p := <-result:
		t.Fatal("seed did not start", p)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	x, err := task.New(task.Input{URL: magnet, Directory: t.TempDir(), Name: "received"})
	must(t, err)
	peer := isolated(t.TempDir())
	prepared, err := peer.Prepare(ctx, x)
	must(t, err)
	must(t, peer.Run(ctx, prepared, func(p engine.Progress) error { persist(&x, p); return nil }))
	p := <-result
	if ctx.Err() != nil || p.Phase != "done" || p.Issue != "" || p.Uploaded < p.Size || x.Downloaded != p.Size || len(x.BT.Files) != 5 {
		t.Fatal(ctx.Err(), p)
	}
	for _, f := range x.BT.Files {
		want, err := os.ReadFile(filepath.Join(c.path, f.Path))
		must(t, err)
		got, err := os.ReadFile(filepath.Join(x.Path(), f.Path))
		must(t, err)
		if !bytes.Equal(want, got) {
			t.Fatal("received different data", f.Path)
		}
	}
}

func TestLocalMakerStopSeedKeepsResult(t *testing.T) {
	c, out := makerFixture(t, false)
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	e := isolated(t.TempDir())
	var started MakerStatus
	p := e.MakeTorrent(ctx, c, out, MakerOptions{seed: true}, func(status MakerStatus) {
		if status.Phase == "seeding" {
			started = status
			stop()
		}
	})
	if started.Magnet == "" || p.Magnet != started.Magnet || p.Issue != "" || p.Phase != "done" || ctx.Err() != context.Canceled {
		t.Fatal("stopping the seed lost the result", p)
	}
	link, err := e.Import(out)
	must(t, err)
	if link != "torrent://"+p.Hash {
		t.Fatal(link)
	}
	entries, err := os.ReadDir(filepath.Dir(c.path))
	must(t, err)
	if len(entries) != 1 || entries[0].Name() != c.Name {
		t.Fatal("seed modified source directory", entries)
	}
}

func TestLocalMakerSeedingFailurePreservesTorrent(t *testing.T) {
	c, out := makerFixture(t, false)
	e := New(t.TempDir())
	e.newClient = func(*torrent.ClientConfig) (*torrent.Client, error) { return nil, errors.New("offline") }
	p := e.MakeTorrent(t.Context(), c, out, MakerOptions{seed: true}, nil)
	if p.Phase != "done" || p.Issue != "seed" || p.Magnet == "" {
		t.Fatal(p)
	}
	_, err := e.Import(out)
	must(t, err)
}

func TestLocalMakerNeverServesModifiedData(t *testing.T) {
	c, out := makerFixture(t, false)
	p := c.Initial()
	j := makerJob{choice: c, status: &p}
	defer j.close()
	mi, _, err := j.export(t.Context(), out, nil)
	must(t, err)
	info, err := mi.UnmarshalInfo()
	must(t, err)
	st := &seedStore{ctx: t.Context(), root: j.root, files: j.files, hash: mi.HashInfoBytes(), size: p.Size, fault: make(chan struct{}, 1), cache: make([]verifiedPiece, 1)}
	store, err := st.OpenTorrent(t.Context(), &info, st.hash)
	must(t, err)
	piece := store.Piece(info.Piece(0))
	if _, err := piece.WriteAt([]byte("x"), 0); !errors.Is(err, os.ErrPermission) {
		t.Fatal("writable seed", err)
	}
	must(t, os.WriteFile(c.path, make([]byte, p.Size), 0600))
	must(t, os.Chtimes(c.path, c.info.ModTime(), c.info.ModTime()))
	buf := []byte("unchanged")
	if n, err := piece.ReadAt(buf, 0); n != 0 || err == nil || string(buf) != "unchanged" || len(st.fault) == 0 {
		t.Fatal(n, err, buf)
	}
}
