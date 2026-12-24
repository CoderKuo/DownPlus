package core

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

// The WebView can select records, never supply source paths or trusted hashes.
type LibraryRef struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
}

type LibraryFile struct {
	LibraryRef
	Name   string `json:"name"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	State  string `json:"state"`
	SHA256 string `json:"sha256,omitempty"`
	SHA512 string `json:"sha512,omitempty"`
}

type LibraryResult struct {
	ID      string   `json:"id"`
	Code    string   `json:"code"`
	SHA256  string   `json:"sha256,omitempty"`
	SHA512  string   `json:"sha512,omitempty"`
	Matches []string `json:"matches,omitempty"`
}

var (
	errLibraryBatch    = errors.New("请选择 1 至 100 个不同的已完成任务")
	errLibraryPath     = errors.New("请选择不含符号链接的本地目录和普通文件")
	errLibraryChanged  = errors.New("任务或文件已变化，请刷新后重试")
	errLibraryMismatch = errors.New("文件内容与下载记录不符")
	errLibraryNoProof  = errors.New("没有可用的完整性记录")
)

func libraryCode(err error) string {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, closing):
		return "cancelled"
	case errors.Is(err, running):
		return "busy"
	case errors.Is(err, errLibraryChanged), errors.Is(err, notFound), errors.Is(err, inTrash):
		return "changed"
	case errors.Is(err, os.ErrNotExist):
		return "missing"
	case errors.Is(err, errLibraryPath):
		return "unsafe"
	case errors.Is(err, nameTaken), errors.Is(err, os.ErrExist):
		return "occupied"
	case errors.Is(err, errLibraryMismatch):
		return "mismatch"
	case errors.Is(err, errLibraryNoProof):
		return "unverified"
	case errors.Is(err, ErrMoveSourceRetained):
		return "retained"
	case errors.Is(err, errLibraryCleanup):
		return "cleanup"
	default:
		return "failed"
	}
}

func libraryEligible(t task.Task) bool {
	return t.ID != "" && t.Revision > 0 && t.Status == task.Completed && !t.Trashed && t.Issue == "" && t.BT == nil && task.Protocol(t.URL) != "bt" &&
		t.Checkpoint.Sealed && !t.Checkpoint.Conflict && !t.Checkpoint.Interrupted && t.Total >= 0 && t.Total == t.Downloaded &&
		filepath.IsLocal(t.Name) && filepath.Base(t.Name) == t.Name && t.Name != "."
}

// Metadata only. The interactive picker must include missing files, which the
// existing content/duplicate scan intentionally omits.
func (m *Manager) ListLibraryFiles() []LibraryFile {
	out := []LibraryFile{}
	for _, t := range m.List().Tasks {
		if !libraryEligible(t) {
			continue
		}
		row := LibraryFile{LibraryRef: LibraryRef{t.ID, t.Revision}, Name: t.Name, Path: t.Path(), Size: t.Total,
			SHA256: firstDigest(t.ExpectedSHA256, t.SHA256, t.Checkpoint.Resource.SHA256),
			SHA512: firstDigest(t.ExpectedSHA512, t.SHA512, t.Checkpoint.Resource.SHA512)}
		f, err := openLibraryFile(t.Directory, t.Name)
		if err != nil {
			row.State = libraryCode(err)
		} else {
			row.State = "ready"
			if !libraryMetadata(t, f.info) {
				row.State = "changed"
			}
			f.root.Close()
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b LibraryFile) int { return strings.Compare(a.Path, b.Path) })
	return out
}

func firstDigest(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func validLibraryBatch(refs []LibraryRef) bool {
	if len(refs) < 1 || len(refs) > 100 {
		return false
	}
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if ref.ID == "" || ref.Revision <= 0 || seen[ref.ID] {
			return false
		}
		seen[ref.ID] = true
	}
	return true
}

// The store and the selected entry stay alive across I/O, but never hold mu
// while streaming content. Only commit after checking the lease again.
type libraryLease struct {
	owner *entry
	task  task.Task
}

func (m *Manager) withLibraryTask(ctx context.Context, ref LibraryRef, work func(context.Context, libraryLease) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	e, err := m.editable(ref.ID)
	if err == nil && (ref.Revision <= 0 || ref.Revision != e.task.Revision || !libraryEligible(e.task) || e.cancel != nil) {
		err = errLibraryChanged
	}
	if err != nil {
		m.mu.Unlock()
		return err
	}
	e.fileOp = true
	lease := libraryLease{e, cloneTask(e.task)}
	ctx, release := m.migrationContext(ctx)
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		e.fileOp = false
		m.mu.Unlock()
		release()
	}()
	return work(ctx, lease)
}

// Caller holds m.mu.
func (m *Manager) checkLibraryLease(ctx context.Context, l libraryLease) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.closed {
		return closing
	}
	if e := m.items[l.task.ID]; e != l.owner || e.task.Revision != l.task.Revision || !e.fileOp {
		return errLibraryChanged
	}
	return nil
}

func libraryBatch(ctx context.Context, refs []LibraryRef, work func(LibraryRef, *LibraryResult) error) ([]LibraryResult, error) {
	if !validLibraryBatch(refs) {
		return nil, errLibraryBatch
	}
	rows := make([]LibraryResult, len(refs))
	for i, ref := range refs {
		rows[i].ID = ref.ID
		err := ctx.Err()
		if err == nil {
			err = work(ref, &rows[i])
		}
		if err != nil {
			rows[i].Code = libraryCode(err)
		}
	}
	return rows, nil
}

// Hash the ordered BLAKE3 block digests as a compact checkpoint fingerprint.
// A directory scan can then hash each size candidate once even when dozens of
// tasks have the same length and no whole-file checksum was supplied.
type libraryDigest struct {
	sha256, sha512, blocks string
	size                   int64
}

func (m *Manager) libraryProof(t task.Task) (string, error) {
	blocks, err := m.store.Blocks(t.ID)
	if err != nil {
		return "", databaseError
	}
	if len(blocks) == 0 && (t.Total != 0 || t.Checkpoint.Resource.Source == "") {
		return "", nil
	}
	h := sha256.New()
	left := t.Total
	for i, block := range blocks {
		if left <= 0 || block.Index != int64(i) || block.Length != min(left, task.BlockSize) {
			return "", errLibraryNoProof
		}
		h.Write(block.Hash[:])
		left -= block.Length
	}
	if left != 0 {
		return "", errLibraryNoProof
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (d libraryDigest) compare(t task.Task, proof string) (string, error) {
	if d.size != t.Total || proof != "" && d.blocks != proof {
		return "", errLibraryMismatch
	}
	whole := false
	for _, pair := range [][2]string{{t.ExpectedSHA256, d.sha256}, {t.ExpectedSHA512, d.sha512}, {t.SHA256, d.sha256}, {t.SHA512, d.sha512},
		{t.Checkpoint.Resource.SHA256, d.sha256}, {t.Checkpoint.Resource.SHA512, d.sha512}} {
		if pair[0] == "" {
			continue
		}
		if !strings.EqualFold(pair[0], pair[1]) {
			return "", errLibraryMismatch
		}
		whole = true
	}
	if whole {
		return "verified", nil
	}
	if proof != "" {
		return "blocks", nil
	}
	return "", errLibraryNoProof
}

// Read no more than the pinned length. When copying, the same bytes are fed
// both to the hashers and to the private destination file.
func streamLibraryFile(ctx context.Context, src fileCareFile, dst io.Writer, buf []byte) (libraryDigest, error) {
	var result libraryDigest
	f, err := src.root.Open(src.name)
	if err != nil {
		return result, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(st, src.info) {
		return result, errLibraryChanged
	}
	h256, h512, blocks := sha256.New(), sha512.New(), sha256.New()
	if buf == nil {
		buf = make([]byte, min(task.BlockSize, src.info.Size()))
	}
	for left := src.info.Size(); left > 0; {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		chunk := buf[:min(task.BlockSize, left)]
		if _, err := io.ReadFull(f, chunk); err != nil {
			return result, err
		}
		h256.Write(chunk)
		h512.Write(chunk)
		sum := blake3.Sum256(chunk)
		blocks.Write(sum[:])
		if dst != nil {
			if _, err := dst.Write(chunk); err != nil {
				return result, err
			}
		}
		left -= int64(len(chunk))
	}
	if !unchanged(src.root, src.name, src.info) {
		return result, errLibraryChanged
	}
	return libraryDigest{hex.EncodeToString(h256.Sum(nil)), hex.EncodeToString(h512.Sum(nil)), hex.EncodeToString(blocks.Sum(nil)), src.info.Size()}, ctx.Err()
}

func (m *Manager) VerifyCompletedFiles(ctx context.Context, refs []LibraryRef) ([]LibraryResult, error) {
	return libraryBatch(ctx, refs, func(ref LibraryRef, row *LibraryResult) error {
		return m.withLibraryTask(ctx, ref, func(ctx context.Context, lease libraryLease) error {
			t := lease.task
			file, err := openLibraryFile(t.Directory, t.Name)
			if err != nil {
				return err
			}
			defer file.root.Close()
			// Deliberately hash modified files too: verification must report a
			// mismatch, rather than hide the very damage the user is looking for.
			d, err := streamLibraryFile(ctx, file, nil, nil)
			if err != nil {
				return err
			}
			proof, err := m.libraryProof(t)
			if err != nil {
				return err
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			if err := m.checkLibraryLease(ctx, lease); err != nil {
				return err
			}
			if !libraryUnchanged(t.Directory, file) {
				return errLibraryChanged
			}
			row.SHA256, row.SHA512 = d.sha256, d.sha512
			row.Code, err = d.compare(t, proof)
			return err
		})
	})
}
