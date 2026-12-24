package core

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"downplus/internal/filecare"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

func (m *Manager) Trash(id string) error   { return m.setTrash(id, true) }
func (m *Manager) Restore(id string) error { return m.setTrash(id, false) }

func (m *Manager) setTrash(id string, trash bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return closing
	}
	e := m.items[id]
	if e == nil {
		return notFound
	}
	t := e.task
	if t.Trashed == trash {
		return nil
	}
	if active(t.Status) || e.fileOp {
		return running
	}
	t.Trashed = trash
	return m.persist(e, t)
}

var unknownFile = errors.New("无法确认文件归属或文件已变化，未删除；可仅删除任务记录")
var nameTaken = errors.New("目标文件名已被占用")
var btDirectory = errors.New("BT 任务使用独立目录，请手动管理该目录")

func (m *Manager) Rename(id, name string) error {
	return m.renameAtRevision(id, name, 0, "")
}

// RenameFileCare binds a destructive organizer action to the scanned task version and content hash.
func (m *Manager) RenameFileCare(id string, revision int64, sha256, name string) error {
	digest, err := hex.DecodeString(sha256)
	if revision <= 0 || err != nil || len(digest) != 32 {
		return errRenameStale
	}
	return m.renameAtRevision(id, name, revision, strings.ToLower(sha256))
}

// Batch confirmations must refer to the exact task revision that was previewed.
func (m *Manager) renameAtRevision(id, name string, revision int64, expectedSHA256 string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.editable(id)
	if err != nil {
		return err
	}
	t := e.task
	if revision != 0 && revision != t.Revision {
		return errRenameStale
	}
	if expectedSHA256 != "" && name != filecare.SuggestedName(t.Name) {
		return errRenameStale
	}
	if active(t.Status) {
		return running
	}
	if task.Protocol(t.URL) == "bt" {
		return btDirectory
	}
	if strings.TrimSpace(name) == "" {
		return errors.New("请输入文件名")
	}
	in := t.Input
	in.Name = name
	validated, err := task.New(in)
	if err != nil {
		return err
	}
	if validated.Name == t.Name {
		return nil
	}
	t.Name = validated.Name
	if err := m.checkName(t); err != nil {
		return err
	}
	if t.Status != task.Completed {
		// Retain the task-bound temporary filename and all committed offsets.
		// A rename never moves an unverified partial or adopts an existing one.
		if t.Checkpoint.PartialPath == "" {
			original := e.task.Partial()
			if info, err := os.Lstat(original); err == nil {
				if !info.Mode().IsRegular() {
					return unknownFile
				}
				t.Checkpoint.PartialPath = original
			} else if !errors.Is(err, os.ErrNotExist) {
				return unknownFile
			}
		}
		if t.Checkpoint.PartialPath == "" {
			if _, err := os.Lstat(t.Partial()); !errors.Is(err, os.ErrNotExist) {
				return nameTaken
			}
		}
		return m.persist(e, t)
	}
	return m.withVerifiedFile(e, t, false, expectedSHA256)
}

func (m *Manager) checkName(t task.Task) error {
	for _, item := range m.items {
		if item.task.ID != t.ID && (strings.EqualFold(item.task.Path(), t.Path()) || strings.EqualFold(item.task.Partial(), t.Path())) {
			return nameTaken
		}
	}
	if _, err := os.Lstat(t.Path()); !errors.Is(err, os.ErrNotExist) {
		return nameTaken
	}
	return nil
}

type fileCareFile struct {
	root *os.Root
	name string
	info os.FileInfo
}

func openFileCareFile(t task.Task) (fileCareFile, error) {
	if t.Status != task.Completed || t.Trashed || !t.Checkpoint.Sealed || t.Total < 0 || t.Downloaded != t.Total ||
		t.Checkpoint.ModTime == 0 || !filepath.IsAbs(t.Path()) || !filepath.IsLocal(t.Name) || filepath.Base(t.Name) != t.Name {
		return fileCareFile{}, unknownFile
	}
	root, err := os.OpenRoot(t.Directory)
	if err != nil {
		return fileCareFile{}, unknownFile
	}
	name := filepath.Base(t.Name)
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() != t.Downloaded || info.ModTime().UnixNano() != t.Checkpoint.ModTime {
		_ = root.Close()
		return fileCareFile{}, unknownFile
	}
	return fileCareFile{root: root, name: name, info: info}, nil
}

// RemoveFileCareDuplicate rechecks both scanned records and their actual content
// before deleting only the selected duplicate and its task record.
func (m *Manager) RemoveFileCareDuplicate(removeID string, removeRevision int64, keepID string, keepRevision int64, expectedSHA256 string) error {
	digest, err := hex.DecodeString(expectedSHA256)
	if err != nil || len(digest) != sha256.Size || removeID == keepID || removeRevision <= 0 || keepRevision <= 0 {
		return errRenameStale
	}
	expectedSHA256 = strings.ToLower(expectedSHA256)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return closing
	}
	remove, keep := m.items[removeID], m.items[keepID]
	if remove == nil || keep == nil {
		return notFound
	}
	if remove.task.Revision != removeRevision || keep.task.Revision != keepRevision || remove.task.Trashed || keep.task.Trashed {
		return errRenameStale
	}
	if active(remove.task.Status) || active(keep.task.Status) || remove.fileOp || keep.fileOp || task.Protocol(remove.task.URL) == "bt" || task.Protocol(keep.task.URL) == "bt" {
		return running
	}
	if remove.task.Total != keep.task.Total || remove.task.Downloaded != keep.task.Downloaded {
		return unknownFile
	}
	removeFile, err := openFileCareFile(remove.task)
	if err != nil {
		return err
	}
	defer removeFile.root.Close()
	keepFile, err := openFileCareFile(keep.task)
	if err != nil {
		return err
	}
	defer keepFile.root.Close()
	if filepath.Clean(remove.task.Path()) == filepath.Clean(keep.task.Path()) || os.SameFile(removeFile.info, keepFile.info) {
		return unknownFile
	}
	remove.fileOp, keep.fileOp = true, true
	m.wg.Add(1)
	m.mu.Unlock()
	verifyErr := m.verifyContent(remove.task, removeFile.root, removeFile.name, removeFile.info)
	if verifyErr == nil {
		verifyErr = m.verifyContent(keep.task, keepFile.root, keepFile.name, keepFile.info)
	}
	var removeHash, keepHash string
	if verifyErr == nil {
		removeHash, verifyErr = digestFile(removeFile.root, removeFile.name, removeFile.info)
	}
	if verifyErr == nil {
		keepHash, verifyErr = digestFile(keepFile.root, keepFile.name, keepFile.info)
	}
	m.mu.Lock()
	remove.fileOp, keep.fileOp = false, false
	m.wg.Done()
	if verifyErr != nil {
		return verifyErr
	}
	if m.closed {
		return closing
	}
	if m.items[removeID] != remove || m.items[keepID] != keep || remove.task.Revision != removeRevision || keep.task.Revision != keepRevision ||
		!unchanged(removeFile.root, removeFile.name, removeFile.info) || !unchanged(keepFile.root, keepFile.name, keepFile.info) {
		return errRenameStale
	}
	if removeHash != expectedSHA256 || keepHash != expectedSHA256 || removeHash != keepHash {
		return unknownFile
	}
	if err := removeFile.root.Remove(removeFile.name); err != nil {
		return errors.New("无法删除副本，任务记录已保留")
	}
	return m.removeLocked(removeID)
}

// RemoveWithFile is separate from Remove and must only be invoked after explicit
// confirmation. Never follow a symlink, delete a directory, or infer ownership
// from a matching filename or length alone.
func (m *Manager) RemoveWithFile(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return closing
	}
	e := m.items[id]
	if e == nil {
		return nil
	}
	if active(e.task.Status) || e.fileOp {
		return running
	}
	if task.Protocol(e.task.URL) == "bt" {
		return btDirectory
	}
	return m.withVerifiedFile(e, e.task, true, "")
}

// Keep an exclusive lease on the record while reading a potentially large
// file outside mu. The manager may continue to service other workers.
func (m *Manager) withVerifiedFile(e *entry, next task.Task, remove bool, expectedSHA256 string) error {
	t := e.task
	path := t.Partial()
	if t.Status == task.Completed {
		if !t.Checkpoint.Sealed || t.Downloaded != t.Total {
			return unknownFile
		}
		path = t.Path()
	} else if !strings.HasSuffix(filepath.Base(path), "."+t.ID+".downplus") {
		return unknownFile
	}
	if !filepath.IsAbs(path) || !filepath.IsLocal(t.Name) || filepath.Base(t.Name) != t.Name {
		return unknownFile
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return unknownFile
	}
	defer root.Close()
	base := filepath.Base(path)
	info, err := root.Lstat(base)
	if remove && errors.Is(err, os.ErrNotExist) && t.Status != task.Completed && t.Downloaded == 0 && !t.Checkpoint.Sealed {
		return m.removeLocked(t.ID)
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != t.Downloaded || t.Checkpoint.ModTime == 0 || info.ModTime().UnixNano() != t.Checkpoint.ModTime {
		return unknownFile
	}
	e.fileOp = true
	m.wg.Add(1)
	defer m.wg.Done()
	m.mu.Unlock()
	err = m.verifyContent(t, root, base, info)
	if err == nil && expectedSHA256 != "" {
		var digest string
		digest, err = digestFile(root, base, info)
		if err == nil && digest != expectedSHA256 {
			err = unknownFile
		}
	}
	m.mu.Lock()
	e.fileOp = false
	if err != nil {
		return err
	}
	if m.closed {
		return closing
	}
	if !unchanged(root, base, info) {
		return unknownFile
	}
	if remove {
		if err := root.Remove(base); err != nil {
			return errors.New("无法删除文件，任务记录已保留")
		}
		return m.removeLocked(t.ID)
	}
	if err := m.checkName(next); err != nil {
		return err
	}
	// Link provides create-if-absent semantics on Windows and Unix. Commit the
	// new name before unlinking the old one; a crash cannot lose the content.
	if err := root.Link(base, next.Name); err != nil {
		return errors.New("无法重命名文件，请检查文件系统及名称")
	}
	if !unchanged(root, next.Name, info) {
		return unknownFile
	}
	if err := m.persist(e, next); err != nil {
		if unchanged(root, next.Name, info) {
			_ = root.Remove(next.Name)
		}
		return err
	}
	if !unchanged(root, base, info) || root.Remove(base) != nil {
		return errors.New("已重命名，但保留了原文件名，请手动检查")
	}
	return nil
}

func unchanged(root *os.Root, name string, original os.FileInfo) bool {
	current, err := root.Lstat(name)
	return err == nil && current.Mode().IsRegular() && os.SameFile(original, current) && original.Size() == current.Size() && original.ModTime().Equal(current.ModTime())
}

func digestFile(root *os.Root, name string, original os.FileInfo) (string, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", unknownFile
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(original, opened) || !opened.Mode().IsRegular() {
		return "", unknownFile
	}
	h := sha256.New()
	if _, err := io.CopyBuffer(h, f, make([]byte, 128*1024)); err != nil {
		return "", unknownFile
	}
	final, err := f.Stat()
	if err != nil || !os.SameFile(opened, final) || opened.Size() != final.Size() || !opened.ModTime().Equal(final.ModTime()) || !unchanged(root, name, original) {
		return "", unknownFile
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (m *Manager) verifyContent(t task.Task, root *os.Root, name string, info os.FileInfo) error {
	blocks, err := m.store.Blocks(t.ID)
	if err != nil {
		return databaseError
	}
	f, err := root.Open(name)
	if err != nil {
		return unknownFile
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !os.SameFile(info, st) {
		return unknownFile
	}
	if len(blocks) == 0 && (!t.Checkpoint.Sealed || t.Downloaded != 0 || t.Checkpoint.Resource.Source == "") {
		return unknownFile
	}
	var end int64
	var buf []byte
	for _, b := range blocks {
		select {
		case <-m.stop:
			return closing
		default:
		}
		if b.Index != end/task.BlockSize || end%task.BlockSize != 0 || b.Length <= 0 || b.Length > task.BlockSize || b.Length > info.Size()-end {
			return unknownFile
		}
		if int64(cap(buf)) < b.Length {
			buf = make([]byte, b.Length)
		}
		p := buf[:b.Length]
		if _, err := f.ReadAt(p, end); err != nil || blake3.Sum256(p) != b.Hash {
			return unknownFile
		}
		end += b.Length
	}
	if end != info.Size() {
		return unknownFile
	}
	return nil
}

// PreviewFileCare returns a small read-only preview only after the current task
// revision, checkpoint blocks and file identity have all been revalidated.
func (m *Manager) PreviewFileCare(id string, revision int64) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, closing
	}
	e := m.items[id]
	if e == nil || e.task.Revision != revision || e.task.Trashed || e.task.Status != task.Completed || e.task.Issue != "" ||
		task.Protocol(e.task.URL) == "bt" || e.fileOp {
		return nil, unknownFile
	}
	t := cloneTask(e.task)
	file, err := openFileCareFile(t)
	if err != nil {
		return nil, err
	}
	defer file.root.Close()
	if file.info.Size() > 1<<20 {
		return nil, errors.New("预览文件不能超过 1 MiB")
	}
	ext := strings.ToLower(filepath.Ext(t.Name))
	kind, mime := "", ""
	switch ext {
	case ".txt", ".md", ".csv", ".json", ".log":
		kind = "text"
	case ".png":
		kind, mime = "image", "image/png"
	case ".jpg", ".jpeg":
		kind, mime = "image", "image/jpeg"
	case ".gif":
		kind, mime = "image", "image/gif"
	case ".webp":
		kind, mime = "image", "image/webp"
	default:
		return nil, errors.New("仅支持文本和常见静态图片预览")
	}
	e.fileOp = true
	m.wg.Add(1)
	m.mu.Unlock()

	err = m.verifyContent(t, file.root, file.name, file.info)
	var data []byte
	if err == nil {
		var f *os.File
		f, err = file.root.Open(file.name)
		if err == nil {
			var opened os.FileInfo
			opened, err = f.Stat()
			if err == nil && (!os.SameFile(file.info, opened) || !opened.Mode().IsRegular()) {
				err = unknownFile
			}
			if err == nil {
				data, err = io.ReadAll(io.LimitReader(f, (1<<20)+1))
			}
			var final os.FileInfo
			if err == nil {
				final, err = f.Stat()
			}
			closeErr := f.Close()
			pathInfo, pathErr := file.root.Lstat(file.name)
			if err == nil && (len(data) > 1<<20 || closeErr != nil || pathErr != nil || !os.SameFile(opened, final) || !os.SameFile(file.info, pathInfo) ||
				final.Size() != opened.Size() || !final.ModTime().Equal(opened.ModTime())) {
				err = unknownFile
			}
		}
	}
	m.mu.Lock()
	e.fileOp = false
	m.wg.Done()
	if err != nil {
		return nil, err
	}
	if m.closed || m.items[id] != e || e.task.Revision != revision || !unchanged(file.root, file.name, file.info) {
		return nil, unknownFile
	}
	if kind == "text" {
		return map[string]string{"kind": kind, "content": strings.ToValidUTF8(string(data), "�")}, nil
	}
	return map[string]string{"kind": kind, "content": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)}, nil
}
