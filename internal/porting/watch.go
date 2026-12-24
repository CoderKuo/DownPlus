// Package porting handles local, user-confirmed imports. No background scan
// resolves URLs, opens a network connection, or writes to the selected folder.
package porting

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"downplus/internal/task"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

const (
	watchInterval = 3 * time.Second
	maxList       = 1 << 20
	maxTorrent    = 16 << 20
	maxFiles      = 4096
)

var (
	errFolder  = errors.New("监控目录不可用，请重新选择文件夹")
	errConfig  = errors.New("无法保存文件夹监控设置")
	errChanged = errors.New("文件已变更或不再可用，请等待重新扫描")
	errTorrent = errors.New("无法导入种子，请检查种子内容和缓存目录")
)

type Folder struct {
	Directory string `json:"directory"`
	Enabled   bool   `json:"enabled"`
}

// A preview contains no links, query parameters, tracker addresses or local paths.
type Preview struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Count  int    `json:"count"`
	Origin string `json:"origin"`
}

type WatchStatus struct {
	Folder
	Pending []Preview `json:"pending"`
	Waiting int       `json:"waiting"`
	Invalid int       `json:"invalid"`
	Warning string    `json:"warning"`
}

type observed struct {
	info    os.FileInfo
	since   time.Time
	digest  string
	preview Preview
	invalid bool
}

type Watcher struct {
	mu      sync.Mutex
	config  string
	folder  Folder
	dirInfo os.FileInfo
	files   map[string]*observed
	warning string
	seen    func(string) (bool, error)
}

func NewWatcher(dir string, seen func(string) (bool, error)) *Watcher {
	w := &Watcher{config: filepath.Join(dir, "watch-folder.json"), seen: seen}
	st, err := os.Lstat(w.config)
	if errors.Is(err, os.ErrNotExist) {
		return w
	}
	// A missing, corrupt or ambiguous setting must never opt anyone in.
	w.warning = "settings"
	if err != nil || !st.Mode().IsRegular() || st.Size() > 64<<10 {
		return w
	}
	f, err := os.Open(w.config)
	if err != nil {
		return w
	}
	defer f.Close()
	var c Folder
	b, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err == nil && json.Unmarshal(b, &c) == nil && filepath.IsAbs(c.Directory) && filepath.Clean(c.Directory) == c.Directory {
		w.folder, w.warning = c, ""
	}
	return w
}

// An empty path toggles only the folder previously selected by native dialog.
func (w *Watcher) Configure(path string, enabled bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	previous := path == ""
	if previous {
		path = w.folder.Directory
	}
	if !filepath.IsAbs(path) {
		return errFolder
	}
	var info os.FileInfo
	if enabled {
		selected, err := os.Lstat(filepath.Clean(path))
		if err != nil || !selected.IsDir() || selected.Mode()&os.ModeSymlink != 0 {
			return errFolder
		}
		path, err = filepath.EvalSymlinks(path)
		if err != nil || previous && path != w.folder.Directory {
			return errFolder
		}
		info, err = os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !os.SameFile(selected, info) {
			return errFolder
		}
	}
	c := Folder{Directory: filepath.Clean(path), Enabled: enabled}
	f, err := os.CreateTemp(filepath.Dir(w.config), ".watch-*")
	if err != nil {
		return errConfig
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(c)
	if err == nil {
		err = f.Sync()
	}
	if errors.Join(err, f.Close()) != nil || os.Rename(f.Name(), w.config) != nil {
		return errConfig
	}
	w.folder, w.dirInfo, w.files, w.warning = c, info, nil, ""
	return nil
}

func (w *Watcher) Run(ctx context.Context) {
	tick := time.NewTicker(watchInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			w.scan(ctx, now)
		}
	}
}

func (w *Watcher) Status() WatchStatus {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := WatchStatus{Folder: w.folder, Warning: w.warning, Pending: []Preview{}}
	seen := make(map[string]bool)
	for _, o := range w.files {
		switch {
		case o.invalid:
			s.Invalid++
		case o.digest == "":
			s.Waiting++
		case o.preview.ID != "":
			s.Pending = append(s.Pending, o.preview)
		}
	}
	sort.Slice(s.Pending, func(i, j int) bool { return s.Pending[i].Name < s.Pending[j].Name })
	// Identical copies offer one confirmation, consistently under the first name.
	items := s.Pending[:0]
	for _, p := range s.Pending {
		digest := w.files[p.Name].digest
		if !seen[digest] {
			items = append(items, p)
			seen[digest] = true
		}
	}
	s.Pending = items
	return s
}

func (w *Watcher) open() (*os.Root, error) {
	dir := w.folder.Directory
	path, err := filepath.EvalSymlinks(dir)
	if err != nil || path != dir {
		return nil, errFolder
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errFolder
	}
	st, err := r.Stat(".")
	if err != nil || w.dirInfo != nil && !os.SameFile(w.dirInfo, st) {
		r.Close()
		return nil, errFolder
	}
	w.dirInfo = st
	return r, nil
}

func unchanged(a, b os.FileInfo) bool {
	return a.Mode().IsRegular() && b.Mode().IsRegular() && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func snapshot(root *os.Root, name string, st os.FileInfo) ([]byte, string, error) {
	before, err := root.Lstat(name)
	if err != nil || !unchanged(st, before) {
		return nil, "", errChanged
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, "", errChanged
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !unchanged(st, opened) {
		return nil, "", errChanged
	}
	data, err := io.ReadAll(io.LimitReader(f, st.Size()+1))
	if err != nil || int64(len(data)) != st.Size() {
		return nil, "", errChanged
	}
	after, err := root.Lstat(name)
	if err != nil || !unchanged(st, after) {
		return nil, "", errChanged
	}
	h := sha256.Sum256(data)
	return data, hex.EncodeToString(h[:]), nil
}

func (w *Watcher) scan(ctx context.Context, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.folder.Enabled || ctx.Err() != nil {
		return
	}
	previous := w.files
	w.files, w.warning = nil, "directory"
	r, err := w.open()
	if err != nil {
		return
	}
	defer r.Close()
	dir, err := r.Open(".")
	if err != nil {
		return
	}
	defer dir.Close()
	next := make(map[string]*observed)
	warning := ""
	// Bound the amount of content read per tick, not just the size of one file.
	budget := int64(32 << 20)
	for {
		entries, err := dir.ReadDir(128)
		if err == io.EOF {
			break
		}
		if err != nil {
			return
		}
		for _, de := range entries {
			if ctx.Err() != nil {
				return
			}
			name := de.Name()
			ext := strings.ToLower(filepath.Ext(name))
			if ext != ".txt" && ext != ".torrent" || !de.Type().IsRegular() || strings.HasPrefix(name, ".") || !filepath.IsLocal(name) {
				continue
			}
			if len(next) == maxFiles {
				warning = "limit"
				break
			}
			st, err := r.Lstat(name)
			if err != nil || !st.Mode().IsRegular() {
				continue
			}
			o := previous[name]
			if o == nil || !unchanged(st, o.info) {
				next[name] = &observed{info: st, since: now}
				continue
			}
			next[name] = o
			if o.digest != "" || o.invalid || now.Sub(o.since) < watchInterval {
				continue
			}
			if st.Size() == 0 || st.Size() > maxTorrent || ext == ".txt" && st.Size() > maxList {
				o.invalid = true
				continue
			}
			if st.Size() > budget {
				continue
			}
			budget -= st.Size()
			data, hash, err := snapshot(r, name, st)
			if err != nil {
				warning = "read"
				continue
			}
			handled, err := w.seen(hash)
			if err != nil {
				warning = "history"
				continue
			}
			o.digest = hash
			if handled {
				continue
			}
			p := Preview{ID: rand.Text(), Name: name, Kind: ext[1:]}
			if ext == ".txt" {
				links := parseLinks(data)
				if len(links) == 0 {
					o.invalid = true
					continue
				}
				p.Count = len(links)
				u, _ := task.ParseSource(links[0].URL)
				p.Origin = u.Host
				if p.Origin == "" || len(p.Origin) > 255 {
					p.Origin = u.Scheme
				}
			} else {
				var mi metainfo.MetaInfo
				d := bencode.NewDecoder(bytes.NewReader(data))
				d.MaxStrLen = maxTorrent
				if d.Decode(&mi) != nil || d.ReadEOF() != nil || len(mi.InfoBytes) == 0 {
					o.invalid = true
					continue
				}
				var info metainfo.Info
				d = bencode.NewDecoder(bytes.NewReader(mi.InfoBytes))
				d.MaxStrLen = maxTorrent
				if d.Decode(&info) != nil || d.ReadEOF() != nil || !info.HasV1() || info.PieceLength <= 0 || len(info.Pieces)%20 != 0 || info.BestName() == "" {
					o.invalid = true
					continue
				}
				p.Count, p.Origin = 1, mi.HashInfoBytes().HexString()
			}
			o.preview = p
		}
		if len(next) == maxFiles {
			warning = "limit"
			break
		}
	}
	w.files, w.warning = next, warning
}

// Reject an entire list if even one non-comment line is malformed. In
// particular, never turn arbitrary prose, filesystem paths or userinfo into tasks.
func parseLinks(data []byte) []task.Input {
	if !utf8.Valid(data) {
		return nil
	}
	var links []task.Input
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		u, err := task.ParseSource(line)
		if err != nil || u.Scheme == "torrent" || strings.ContainsAny(line, " \t") {
			return nil
		}
		link := u.String()
		if seen[link] {
			continue
		}
		if len(links) == 100 {
			return nil
		}
		seen[link] = true
		links = append(links, task.Input{URL: link, StartPaused: true})
	}
	return links
}

// Review accepts an opaque preview ID, not a webview-supplied path. Recheck
// identity and contents while holding the same lock used to stop monitoring.
func (w *Watcher) Review(id string, accept bool, torrent func(string) (string, error), commit func(string, []task.Input) (int, error)) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.folder.Enabled || id == "" {
		return 0, errChanged
	}
	for name, o := range w.files {
		if o.preview.ID != id {
			continue
		}
		r, err := w.open()
		if err != nil {
			return 0, err
		}
		defer r.Close()
		data, digest, err := snapshot(r, name, o.info)
		if err != nil || digest != o.digest {
			delete(w.files, name)
			return 0, errChanged
		}
		var links []task.Input
		if accept {
			if o.preview.Kind == "txt" {
				links = parseLinks(data)
				if len(links) != o.preview.Count {
					return 0, errChanged
				}
			} else {
				// The BT cache must import the exact reviewed bytes, never re-open
				// a pathname that the writer could have replaced after verification.
				f, err := os.CreateTemp(filepath.Dir(w.config), ".review-*")
				if err != nil {
					return 0, errTorrent
				}
				defer os.Remove(f.Name())
				_, err = f.Write(data)
				if errors.Join(err, f.Close()) != nil {
					return 0, errTorrent
				}
				link, err := torrent(f.Name())
				if err != nil || link != "torrent://"+o.preview.Origin {
					return 0, errTorrent
				}
				links = []task.Input{{URL: link, StartPaused: true}}
			}
		}
		n, err := commit(digest, links)
		if err != nil {
			return 0, err
		}
		for _, copy := range w.files {
			if copy.digest == digest {
				copy.preview = Preview{}
			}
		}
		return n, nil
	}
	return 0, errChanged
}
