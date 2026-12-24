package porting

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

// DPPART v1: magic, LE32 manifest size, manifest, packed valid prefixes,
// sorted [LE32 index, LE32 length, BLAKE3] records, LE32 count, SHA-256.
// Only the payload is excluded from the outer digest: a bad payload block
// becomes a gap, while any change to its placement invalidates the bundle.
const (
	magic      = "DPPART\x01\n"
	maxHeader  = 128 << 10
	maxBlocks  = 1 << 20 // bounded index, up to 4 TiB of logical coverage
	recordSize = 8 + 32
	footerSize = 4 + sha256.Size
)

var (
	ErrUnavailable   = errors.New("请选择已有分块且已暂停的 HTTP 文件任务")
	ErrPrivate       = errors.New("无法迁移带授权、查询参数或敏感来源的任务")
	ErrInvalid       = errors.New("续传包或分块记录损坏，未导入任务")
	ErrNoBlocks      = errors.New("没有可用的完整或部分分块，请在原设备上重新校验")
	ErrOutput        = errors.New("无法保存续传数据，请检查空间、权限并选择未占用的目标")
	privateComponent = regexp.MustCompile(`(?i)(^|[/._-])(auth(entication|orization)?|api[-_]?key|access[-_]?key|bearer|cookie|credentials?|jwt|pass(key|word|wd)?|private|secret|session(id)?|sig(n|nature)?|token)([/._-]|$)`)
	strongTag        = regexp.MustCompile(`^"[a-zA-Z0-9._-]{1,128}"$`)
)

type Report struct {
	Name    string `json:"name"`
	Bytes   int64  `json:"bytes"`
	Blocks  int    `json:"blocks"`
	Skipped int    `json:"skipped"`
}

// Deliberate allowlist, not a marshalled task, request or checkpoint. In
// particular: no mirrors, grants, headers, directories, IDs or execution flags.
type manifest struct {
	URL            string `json:"url"`
	Name           string `json:"name"`
	Total          int64  `json:"total"`
	SHA256         string `json:"sha256,omitempty"`
	SHA512         string `json:"sha512,omitempty"`
	ETag           string `json:"etag,omitempty"`
	Modified       string `json:"modified,omitempty"`
	Source         string `json:"source,omitempty"`
	Effective      string `json:"effective,omitempty"`
	SameOriginOnly bool   `json:"sameOriginOnly,omitempty"`
	Strict         bool   `json:"strict,omitempty"`
}

func digest(s string, length int) bool {
	if s == "" {
		return true
	}
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == length
}

func publicURL(raw string) bool {
	u, err := task.ParseURL(raw)
	if err != nil || u.String() != raw || u.RawQuery != "" || u.ForceQuery || task.Protocol(raw) != "http" {
		return false
	}
	// Reject encoded query/path parameters and common path-based grants too.
	if strings.ContainsAny(u.Path, `?&#=;@%\`) || privateComponent.MatchString(u.Path) {
		return false
	}
	return true
}

var (
	lanDomain    = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	lanPath      = regexp.MustCompile(`^[/\pL\pN._~-]*$`)
	lanSeparator = regexp.MustCompile(`[^\pL\pN]+`)
	lanNonPublic = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
		netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
		netip.MustParsePrefix("3fff::/20"),
	}
)

// Names and historical validators can use separators such as '=' or spaces.
func lanSensitive(value string) bool {
	return privateComponent.MatchString(lanSeparator.ReplaceAllString(value, "-"))
}

// PublicTransferURL is the common allowlist for cross-device HTTP(S) file
// links. Check the literal host locally; never resolve it during a preview.
func PublicTransferURL(raw string) bool {
	if !publicURL(raw) {
		return false
	}
	u, err := task.ParseURL(raw)
	if err != nil || !lanPath.MatchString(u.Path) || lanSensitive(u.Path) {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" || ip.Is4In6() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && ip.As16()[0]&0xe0 != 0x20 {
			return false
		}
		for _, prefix := range lanNonPublic {
			if prefix.Contains(ip) {
				return false
			}
		}
		return true
	}
	if len(host) > 253 || !lanDomain.MatchString(host) || privateComponent.MatchString(host) {
		return false
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".home", ".arpa", ".lan", ".localdomain", ".onion"} {
		if strings.HasSuffix(host, suffix) {
			return false
		}
	}
	return true
}

func lanSource(t task.Task) bool {
	r := t.Checkpoint.Resource
	if !PublicTransferURL(t.URL) || !digest(r.Source, 32) || !digest(r.Effective, 32) {
		return false
	}
	if lanSensitive(t.Name) || lanSensitive(r.ETag) {
		return false
	}
	for _, mirror := range t.Mirrors {
		if !PublicTransferURL(mirror) {
			return false
		}
	}
	return true
}

func metadata(t task.Task) (manifest, error) {
	cp, r := t.Checkpoint, t.Checkpoint.Resource
	if t.Status != task.Paused || t.Trashed || t.Downloaded <= 0 || cp.Sealed || cp.Conflict || cp.MismatchLen != 0 || t.BT != nil || len(cp.BTPieces) != 0 || cp.Media != "" || task.Protocol(t.URL) != "http" {
		return manifest{}, ErrUnavailable
	}
	if !publicURL(t.URL) || t.Username != "" || t.HostKey != "" || t.PluginID != "" || t.SourceURL != "" {
		return manifest{}, ErrPrivate
	}
	h := manifest{URL: t.URL, Name: t.Name, Total: t.Total, SHA256: t.ExpectedSHA256, SHA512: t.ExpectedSHA512, SameOriginOnly: t.SameOriginOnly, Strict: t.Policy == task.Strict}
	// Keep validators only in their known wire format. Some historical rows
	// used a redirect URL instead of a fingerprint; never copy that value.
	if digest(r.Source, 32) {
		h.Source = r.Source
	}
	if digest(r.Effective, 32) {
		h.Effective = r.Effective
	} else {
		h.Source = ""
	}
	if strongTag.MatchString(r.ETag) && !privateComponent.MatchString(strings.Trim(r.ETag, `"`)) {
		h.ETag = r.ETag
	}
	if stamp, err := http.ParseTime(r.Modified); err == nil {
		h.Modified = stamp.UTC().Format(http.TimeFormat)
	}
	if h.SHA256 == "" {
		h.SHA256 = r.SHA256
	}
	if h.SHA512 == "" {
		h.SHA512 = r.SHA512
	}
	if r.SHA256 != "" && r.SHA256 != h.SHA256 || r.SHA512 != "" && r.SHA512 != h.SHA512 {
		return manifest{}, ErrInvalid
	}
	if _, err := h.task(t.Directory); err != nil {
		return manifest{}, err
	}
	return h, nil
}

func (h manifest) task(dir string) (task.Task, error) {
	if !publicURL(h.URL) {
		return task.Task{}, ErrPrivate
	}
	if h.Total < -1 || h.Total == 0 || h.Total > maxBlocks*task.BlockSize || !digest(h.SHA256, 32) || !digest(h.SHA512, 64) || !digest(h.Source, 32) || !digest(h.Effective, 32) {
		return task.Task{}, ErrInvalid
	}
	if h.ETag != "" && (!strongTag.MatchString(h.ETag) || privateComponent.MatchString(strings.Trim(h.ETag, `"`))) {
		return task.Task{}, ErrInvalid
	}
	if h.Modified != "" {
		stamp, err := http.ParseTime(h.Modified)
		if err != nil || h.Modified != stamp.UTC().Format(http.TimeFormat) {
			return task.Task{}, ErrInvalid
		}
	}
	policy := task.Smart
	if h.Strict {
		policy = task.Strict
	}
	t, err := task.New(task.Input{URL: h.URL, Name: h.Name, Directory: dir, ExpectedSHA256: h.SHA256, ExpectedSHA512: h.SHA512, Policy: policy, StartPaused: true, SameOriginOnly: h.SameOriginOnly})
	if err != nil || t.Name != h.Name || t.URL != h.URL {
		return task.Task{}, ErrInvalid
	}
	t.Status, t.Total = task.Paused, h.Total
	t.Checkpoint = task.Checkpoint{Sparse: true, Resource: task.Resource{Source: h.Source, Effective: h.Effective, ETag: h.ETag, Modified: h.Modified}}
	return t, nil
}

func validBlock(b task.Block, high, total int64) bool {
	return b.Index >= 0 && b.Index < maxBlocks && b.Length > 0 && b.Length <= task.BlockSize && b.Start() >= high && (total < 0 || b.End() <= total)
}

func regular(path string) (*os.File, os.FileInfo, error) {
	st, err := os.Lstat(path)
	if !filepath.IsAbs(path) || err != nil || !st.Mode().IsRegular() {
		return nil, nil, ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, ErrInvalid
	}
	opened, err := f.Stat()
	if err != nil || !unchanged(st, opened) {
		f.Close()
		return nil, nil, ErrInvalid
	}
	return f, st, nil
}

// Create exclusively, including on removable filesystems without hard links.
// Cleanup only ever unlinks the name if it still refers to our own new file.
func create(path string, write func(*os.File) error, commit func(os.FileInfo) error) error {
	if !filepath.IsAbs(path) {
		return ErrOutput
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return ErrOutput
	}
	defer root.Close()
	name := filepath.Base(path)
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return ErrOutput
	}
	original, err := f.Stat()
	if err != nil {
		f.Close()
		return ErrOutput
	}
	keep := false
	defer func() {
		if !keep {
			if st, err := root.Lstat(name); err == nil && os.SameFile(st, original) {
				_ = root.Remove(name)
			}
		}
	}()
	err = write(f)
	if err == nil && f.Sync() != nil {
		err = ErrOutput
	}
	if closeErr := f.Close(); closeErr != nil && err == nil {
		err = ErrOutput
	}
	if err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(st, original) {
		return ErrOutput
	}
	if commit != nil {
		if err := commit(st); err != nil {
			return err
		}
	}
	keep = true
	return nil
}

// Export revalidates each SQLite-confirmed prefix before copying it. The
// apparent length of a sparse temporary file never determines coverage.
func Export(ctx context.Context, path string, t task.Task, blocks []task.Block) (Report, error) {
	return exportBundle(ctx, path, t, blocks, false)
}

// ExportLAN rejects sensitive sources before creating a file. Corrupt blocks
// fail inside create so its identity-checked rollback owns all cleanup.
func ExportLAN(ctx context.Context, path string, t task.Task, blocks []task.Block) (Report, error) {
	if !lanSource(t) {
		return Report{}, ErrPrivate
	}
	return exportBundle(ctx, path, t, blocks, true)
}

func exportBundle(ctx context.Context, path string, t task.Task, blocks []task.Block, lan bool) (Report, error) {
	h, err := metadata(t)
	if err != nil {
		return Report{}, err
	}
	if len(blocks) == 0 {
		return Report{}, ErrNoBlocks
	}
	if len(blocks) > maxBlocks {
		return Report{}, ErrInvalid
	}
	header, err := json.Marshal(h)
	if err != nil || len(header) > maxHeader {
		return Report{}, ErrInvalid
	}
	src, st, err := regular(t.Partial())
	if err != nil {
		return Report{}, ErrNoBlocks
	}
	defer src.Close()
	report := Report{Name: t.Name}
	err = create(path, func(out *os.File) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		hash := sha256.New()
		meta := io.MultiWriter(out, hash)
		if _, err := io.WriteString(meta, magic); err != nil {
			return ErrOutput
		}
		if err := binary.Write(meta, binary.LittleEndian, uint32(len(header))); err != nil {
			return ErrOutput
		}
		if _, err := meta.Write(header); err != nil {
			return ErrOutput
		}
		valid := make([]task.Block, 0, len(blocks))
		buf := make([]byte, task.BlockSize)
		var high, total int64
		for _, b := range blocks {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !validBlock(b, high, t.Total) {
				return ErrInvalid
			}
			high, total = b.End(), total+b.Length
			p := buf[:b.Length]
			if _, err := src.ReadAt(p, b.Start()); err != nil || blake3.Sum256(p) != b.Hash {
				if lan {
					return ErrInvalid
				}
				report.Skipped++
				continue
			}
			if _, err := out.Write(p); err != nil {
				return ErrOutput
			}
			valid = append(valid, b)
			report.Bytes += b.Length
		}
		if total != t.Downloaded {
			return ErrInvalid
		}
		if len(valid) == 0 {
			return ErrNoBlocks
		}
		if after, err := src.Stat(); err != nil || !unchanged(st, after) {
			return ErrInvalid
		}
		report.Blocks = len(valid)
		index := bufio.NewWriter(meta)
		var record [recordSize]byte
		for _, b := range valid {
			binary.LittleEndian.PutUint32(record[0:4], uint32(b.Index))
			binary.LittleEndian.PutUint32(record[4:8], uint32(b.Length))
			copy(record[8:], b.Hash[:])
			if _, err := index.Write(record[:]); err != nil {
				return ErrOutput
			}
		}
		if err := binary.Write(index, binary.LittleEndian, uint32(len(valid))); err != nil || index.Flush() != nil {
			return ErrOutput
		}
		if _, err := out.Write(hash.Sum(nil)); err != nil {
			return ErrOutput
		}
		return ctx.Err()
	}, nil)
	if err != nil {
		return Report{}, err
	}
	return report, nil
}

func readIndex(ctx context.Context, src *os.File, size int64, dir string) (task.Task, []task.Block, int64, error) {
	var empty task.Task
	var prefix [len(magic) + 4]byte
	var footer [footerSize]byte
	if _, err := src.ReadAt(prefix[:], 0); err != nil || string(prefix[:len(magic)]) != magic {
		return empty, nil, 0, ErrInvalid
	}
	if _, err := src.ReadAt(footer[:], size-footerSize); err != nil {
		return empty, nil, 0, ErrInvalid
	}
	length := int64(binary.LittleEndian.Uint32(prefix[len(magic):]))
	count := int64(binary.LittleEndian.Uint32(footer[:4]))
	start, end := int64(len(prefix))+length, size-footerSize-count*recordSize
	if length <= 0 || length > maxHeader || count <= 0 || count > maxBlocks || end-start < count || end-start > count*task.BlockSize {
		return empty, nil, 0, ErrInvalid
	}
	data := make([]byte, length)
	if _, err := src.ReadAt(data, int64(len(prefix))); err != nil {
		return empty, nil, 0, ErrInvalid
	}
	var h manifest
	if json.Unmarshal(data, &h) != nil {
		return empty, nil, 0, ErrInvalid
	}
	// Require the unique v1 encoding (no duplicate keys or hidden extra fields).
	if canonical, err := json.Marshal(h); err != nil || !bytes.Equal(data, canonical) {
		return empty, nil, 0, ErrInvalid
	}
	t, err := h.task(dir)
	if err != nil {
		return empty, nil, 0, err
	}
	hash := sha256.New()
	hash.Write(prefix[:])
	hash.Write(data)
	index := bufio.NewReader(io.NewSectionReader(src, end, count*recordSize))
	blocks := make([]task.Block, count)
	var record [recordSize]byte
	var high, total int64
	for i := range blocks {
		if err := ctx.Err(); err != nil {
			return empty, nil, 0, err
		}
		if _, err := io.ReadFull(index, record[:]); err != nil {
			return empty, nil, 0, ErrInvalid
		}
		hash.Write(record[:])
		b := task.Block{Index: int64(binary.LittleEndian.Uint32(record[:4])), Length: int64(binary.LittleEndian.Uint32(record[4:8]))}
		copy(b.Hash[:], record[8:])
		if !validBlock(b, high, h.Total) {
			return empty, nil, 0, ErrInvalid
		}
		high, total = b.End(), total+b.Length
		blocks[i] = b
	}
	hash.Write(footer[:4])
	if total != end-start || !bytes.Equal(hash.Sum(nil), footer[4:]) {
		return empty, nil, 0, ErrInvalid
	}
	return t, blocks, start, nil
}

type bundleMode uint8

const (
	manualImport bundleMode = iota
	lanImport
	lanPreview
)

// Import takes ownership of the newly-created partial until the manager has
// atomically accepted both the paused task and its post-sync block table.
func Import(ctx context.Context, path, dir string, check func(task.Task) error, commit func(task.Task, []task.Block) error) (Report, error) {
	return readBundle(ctx, path, dir, manualImport, check, commit)
}

// ImportLAN validates every block as it copies it, without a preview pass.
func ImportLAN(ctx context.Context, path, dir string, check func(task.Task) error, commit func(task.Task, []task.Block) error) (Report, error) {
	return readBundle(ctx, path, dir, lanImport, check, commit)
}

// PreviewLAN uses the bundle's parent only to validate the manifest with
// task.New. It never opens an output file or registers a task.
func PreviewLAN(ctx context.Context, path string) (Report, error) {
	return readBundle(ctx, path, filepath.Dir(path), lanPreview, nil, nil)
}

func readBundle(ctx context.Context, path, dir string, mode bundleMode, check func(task.Task) error, commit func(task.Task, []task.Block) error) (Report, error) {
	src, st, err := regular(path)
	if err != nil {
		return Report{}, err
	}
	defer src.Close()
	t, blocks, pos, err := readIndex(ctx, src, st.Size(), dir)
	if err != nil {
		return Report{}, err
	}
	if mode != manualImport && !lanSource(t) {
		return Report{}, ErrPrivate
	}
	if mode != lanPreview {
		if err := check(t); err != nil {
			return Report{}, err
		}
	}
	report := Report{Name: t.Name}
	valid := blocks[:0]
	verify := func(out *os.File) error {
		buf := make([]byte, task.BlockSize)
		sparse := out != nil && markSparse(out)
		for _, b := range blocks {
			if err := ctx.Err(); err != nil {
				return err
			}
			p := buf[:b.Length]
			if _, err := src.ReadAt(p, pos); err != nil {
				return ErrInvalid
			}
			pos += b.Length
			if blake3.Sum256(p) != b.Hash {
				if mode != manualImport {
					return ErrInvalid
				}
				report.Skipped++
				continue
			}
			if out != nil {
				if !sparse && b.Start()-t.Downloaded > 256<<20 {
					return ErrOutput
				}
				if _, err := out.WriteAt(p, b.Start()); err != nil {
					return ErrOutput
				}
			}
			valid = append(valid, b)
			t.Downloaded += b.Length
		}
		if len(valid) == 0 {
			return ErrNoBlocks
		}
		if after, err := src.Stat(); err != nil || !unchanged(st, after) {
			return ErrInvalid
		}
		return ctx.Err()
	}
	if mode == lanPreview {
		err = verify(nil)
	} else {
		err = create(t.Partial(), verify, func(info os.FileInfo) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			t.Checkpoint.ModTime = info.ModTime().UnixNano()
			return commit(t, valid)
		})
	}
	if err != nil {
		return Report{}, err
	}
	report.Bytes, report.Blocks = t.Downloaded, len(valid)
	return report, nil
}
