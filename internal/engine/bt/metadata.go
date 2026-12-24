package bt

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"io"
	"math"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"downplus/internal/engine"
	"downplus/internal/task"
)

const maxMetadata = 16 << 20

var (
	badMetadata  = engine.ProblemFor("torrent", "种子元数据无效或不支持，请使用含 BTIH 和分片摘要的种子")
	badPath      = engine.ProblemFor("torrent", "种子包含不安全、重复或冲突的文件路径")
	badSelection = engine.ProblemFor("torrent", "请选择有效的种子文件及优先级")
	cacheError   = engine.ProblemFor("io", "无法安全读写种子缓存，请检查应用数据目录")
	wrongHash    = engine.ProblemFor("conflict", "种子与原任务的 Info Hash 不符，已保留原有数据")
)

type source struct {
	hash     metainfo.Hash
	local    bool
	trackers [][]string
	peers    []string
}

func parseSource(raw string) (s source, err error) {
	u, err := task.ParseSource(raw)
	if err != nil {
		return s, badMetadata
	}
	switch u.Scheme {
	case "torrent":
		s.local = true
		err = s.hash.FromHexString(u.Host)
	case "magnet":
		q := u.Query()
		found := false
		for _, xt := range q["xt"] {
			if len(xt) < 9 || !strings.EqualFold(xt[:9], "urn:btih:") {
				continue
			}
			if found {
				return s, badMetadata
			}
			found = true
			x := xt[9:]
			if len(x) == 32 {
				b, e := base32.StdEncoding.DecodeString(strings.ToUpper(x))
				if e != nil || len(b) != len(s.hash) {
					return s, badMetadata
				}
				copy(s.hash[:], b)
			} else {
				err = s.hash.FromHexString(x)
			}
		}
		s.trackers, _ = trackerList([][]string{q["tr"]})
		// Do not hand arbitrary magnet xs/as/ws URLs to an HTTP client.
		for _, addr := range q["x.pe"] {
			ap, e := netip.ParseAddrPort(addr)
			if e == nil && ap.Port() > 0 && ap.Addr().Zone() == "" && !ap.Addr().IsUnspecified() && !ap.Addr().IsMulticast() {
				s.peers = append(s.peers, ap.String())
				if len(s.peers) == 64 {
					break
				}
			}
		}
	default:
		return s, badMetadata
	}
	if err != nil || s.hash.IsZero() {
		return s, badMetadata
	}
	return s, nil
}

// Only the origin is safe for the UI: private trackers often put a passkey in
// the path, not just in userinfo or the query string. Retain tiers on the wire.
func trackerList(tiers [][]string) (wire [][]string, display []string) {
	seen := make(map[string]bool)
	origins := make(map[string]bool)
	for _, tier := range tiers {
		var list []string
		for _, raw := range tier {
			if len(raw) > 4096 || seen[raw] {
				continue
			}
			u, err := url.Parse(raw)
			if err != nil || u.Hostname() == "" || (u.Scheme != "udp" && u.Scheme != "http" && u.Scheme != "https") {
				continue
			}
			seen[raw] = true
			list = append(list, raw)
			origin := u.Scheme + "://" + u.Host
			if !origins[origin] {
				origins[origin] = true
				display = append(display, origin)
			}
			if len(seen) == 128 {
				return append(wire, list), display
			}
		}
		if len(list) > 0 {
			wire = append(wire, list)
		}
	}
	return
}

// Reject ambiguous components on every OS, including names that only become
// aliases when a download is moved to a Windows volume.
func component(s string) bool {
	if s == "" || len(s) > 255 || !utf8.ValidString(s) || !filepath.IsLocal(s) ||
		strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") || strings.ContainsAny(s, `<>:"/\|?*`) || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return false
	}
	base, _, _ := strings.Cut(s, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	if strings.HasPrefix(base, "LPT") || strings.HasPrefix(base, "COM") {
		return utf8.RuneCountInString(base) != 4 || !strings.Contains("123456789¹²³", base[3:])
	}
	return true
}

func checkPath(parts []string) bool {
	if len(parts) == 0 || len(parts) > 128 {
		return false
	}
	for _, part := range parts {
		if !component(part) {
			return false
		}
	}
	return true
}

type layout struct {
	info        task.TorrentInfo
	private     bool
	offsets     []int64 // torrent offsets, including implicit BEP 52 padding
	pieceLength int64
	total       int64 // selected bytes, excluding incidental shared-piece data
}

func describe(mi *metainfo.MetaInfo) (*layout, error) {
	info, err := mi.UnmarshalInfo()
	if err != nil || !info.HasV1() || info.MetaVersion < 0 || info.MetaVersion > 2 || info.PieceLength <= 0 || info.PieceLength > 1<<30 ||
		len(info.Pieces)%20 != 0 || len(info.Files) > 100000 || info.Length < 0 ||
		(len(info.Files) != 0 && info.Length != 0) {
		return nil, badMetadata
	}
	if !component(info.Name) || !component(info.BestName()) || len(info.SymlinkPath) > 0 || strings.Contains(info.Attr, "l") {
		return nil, badPath
	}
	var size int64
	for fi := range info.UpvertedV1Files() {
		if fi.Length < 0 || fi.Length > math.MaxInt64-size-info.PieceLength {
			return nil, badMetadata
		}
		size += fi.Length
		if len(info.Files) > 0 && (!checkPath(fi.Path) || (len(fi.PathUtf8) > 0 && !checkPath(fi.PathUtf8)) || len(fi.SymlinkPath) > 0 || strings.Contains(fi.Attr, "l")) {
			return nil, badPath
		}
	}
	n := len(info.Pieces) / 20
	if (size+info.PieceLength-1)/info.PieceLength != int64(n) || int64(n)*((info.PieceLength+16383)/16384) > math.MaxUint32 {
		return nil, badMetadata
	}
	if info.HasV2() && (info.FileTree.Validate() != nil || info.PieceLength < 16384 || info.PieceLength&(info.PieceLength-1) != 0) {
		return nil, badMetadata
	}
	m := &layout{pieceLength: info.PieceLength, private: info.Private != nil && *info.Private}
	m.info = task.TorrentInfo{Hash: mi.HashInfoBytes().HexString(), Name: info.BestName(), Pieces: n}
	_, m.info.Trackers = trackerList(mi.UpvertedAnnounceList())
	// A path cannot be both a file and a parent, in either file-list order.
	paths := make(map[string]bool) // true: file, false: directory
	var end int64
	for fi := range info.UpvertedFilesIter() {
		if len(m.info.Files) >= 100000 || fi.Length < 0 || fi.TorrentOffset < 0 || fi.Length > size-fi.TorrentOffset {
			return nil, badMetadata
		}
		if info.IsDir() && !checkPath(fi.BestPath()) {
			return nil, badPath
		}
		name := fi.DisplayPath(&info)
		if len(name) > 4096 {
			return nil, badPath
		}
		key := strings.ToUpper(name)
		if _, ok := paths[key]; ok {
			return nil, badPath
		}
		paths[key] = true
		for i := strings.LastIndexByte(key, '/'); i >= 0; i = strings.LastIndexByte(key, '/') {
			key = key[:i]
			if isFile, ok := paths[key]; ok {
				if isFile {
					return nil, badPath
				}
				break
			}
			paths[key] = false
		}
		end = fi.TorrentOffset + fi.Length
		m.info.Files = append(m.info.Files, task.TorrentFile{Index: len(m.info.Files), Path: name, Size: fi.Length, Priority: 2})
		m.offsets = append(m.offsets, fi.TorrentOffset)
	}
	if (end+info.PieceLength-1)/info.PieceLength != int64(n) {
		return nil, badMetadata
	}
	return m, nil
}

func (m *layout) selectFiles(in task.Input) error {
	chosen := make([]bool, len(m.info.Files))
	for _, i := range in.SelectedFiles {
		if i < 0 || i >= len(chosen) {
			return badSelection
		}
		chosen[i] = true
	}
	for i, v := range in.FilePriorities {
		if i < 0 || i >= len(chosen) || v < 0 || v > 3 {
			return badSelection
		}
	}
	selected := 0
	m.total = 0
	for i := range m.info.Files {
		f := &m.info.Files[i]
		priority, ok := in.FilePriorities[i]
		if !ok {
			priority = 2
		}
		if len(in.SelectedFiles) != 0 && !chosen[i] {
			priority = 0
		}
		f.Priority = priority
		if priority > 0 {
			selected++
			m.total += f.Size
		}
	}
	if selected == 0 {
		return badSelection
	}
	if in.ExpectedSHA256 != "" || in.ExpectedSHA512 != "" {
		if selected != 1 {
			return engine.ProblemFor("digest", "单文件校验值不能用于多个种子文件")
		}
	}
	return nil
}

func readMetadata(file *os.File) (*metainfo.MetaInfo, []byte, error) {
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > maxMetadata {
		return nil, nil, badMetadata
	}
	b, err := io.ReadAll(io.LimitReader(file, maxMetadata+1))
	if err != nil || len(b) > maxMetadata || int64(len(b)) != st.Size() {
		return nil, nil, badMetadata
	}
	var mi metainfo.MetaInfo
	d := bencode.NewDecoder(bytes.NewReader(b))
	d.MaxStrLen = maxMetadata
	if d.Decode(&mi) != nil || d.ReadEOF() != nil || len(mi.InfoBytes) == 0 {
		return nil, nil, badMetadata
	}
	return &mi, b, nil
}

func (e *Engine) cache() (*os.Root, error) {
	if e.dir == "" || os.MkdirAll(e.dir, 0700) != nil {
		return nil, cacheError
	}
	root, err := os.OpenRoot(e.dir)
	if err != nil {
		return nil, cacheError
	}
	defer root.Close()
	if err := root.Mkdir("torrents", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, cacheError
	}
	st, err := root.Lstat("torrents")
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return nil, cacheError
	}
	cache, err := root.OpenRoot("torrents")
	if err != nil {
		return nil, cacheError
	}
	return cache, nil
}

func loadCache(dir *os.Root, hash metainfo.Hash) (*metainfo.MetaInfo, error) {
	name := hash.HexString() + ".torrent"
	st, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, os.ErrNotExist
	}
	if err != nil || !st.Mode().IsRegular() {
		return nil, cacheError
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, cacheError
	}
	defer f.Close()
	mi, _, err := readMetadata(f)
	if err != nil {
		return nil, err
	}
	if mi.HashInfoBytes() != hash {
		return nil, wrongHash
	}
	return mi, nil
}

func saveCache(dir *os.Root, hash metainfo.Hash, data []byte) error {
	if len(data) > maxMetadata {
		return badMetadata
	}
	err := writeNewMetadata(context.Background(), dir, hash.HexString()+".torrent", data)
	if errors.Is(err, os.ErrExist) {
		// Concurrent imports are idempotent, but never replace unrelated files.
		_, err = loadCache(dir, hash)
		return err
	}
	if err != nil {
		return cacheError
	}
	return nil
}

// Publish the complete bytes or nothing. Unlike Rename, Link also protects a
// destination that appeared after the user confirmed the save dialog.
func writeNewMetadata(ctx context.Context, dir *os.Root, name string, data []byte) error {
	tmp := "." + rand.Text() + ".tmp"
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close(), ctx.Err()); err != nil {
		return err
	}
	return dir.Link(tmp, name)
}

// Import validates and copies the original bytes, never a re-encoded info dict.
func (e *Engine) Import(path string) (string, error) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxMetadata {
		return "", engine.ProblemFor("torrent", "请选择不超过 16 MiB 的本地种子文件")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", badMetadata
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(st, opened) {
		return "", badMetadata
	}
	mi, b, err := readMetadata(f)
	if err != nil {
		return "", err
	}
	if _, err = describe(mi); err != nil {
		return "", err
	}
	dir, err := e.cache()
	if err != nil {
		return "", err
	}
	defer dir.Close()
	hash := mi.HashInfoBytes()
	if err = saveCache(dir, hash, b); err != nil {
		return "", err
	}
	return "torrent://" + hash.HexString(), nil
}
