package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// One desktop profile per process. Serialize manual runs, scheduler ticks,
// policy changes and restores. Never keep the lock while a picker is open.
var backupMu sync.Mutex

var (
	errBackupPolicy = errors.New("请检查备份目录、周期和保留数量")
	errBackupState  = errors.New("无法读写备份设置，请检查配置目录")
	errBackupWrite  = errors.New("备份失败，请检查本地目录、权限和剩余空间")
	errBackupPrune  = errors.New("备份已保存，部分旧备份未能清理")
)

type BackupStatus struct {
	Directory string `json:"directory"`
	Enabled   bool   `json:"enabled"`
	Hours     int    `json:"hours"`
	Keep      int    `json:"keep"`
	Next      int64  `json:"next"`
	Last      int64  `json:"last"`
	File      string `json:"file"`
	Problem   string `json:"problem"`
}

type backupFile struct {
	Name string `json:"name"`
	Hash string `json:"hash"`
}
type backupPolicy struct {
	BackupStatus
	Files []backupFile `json:"files"`
}

func (p backupPolicy) valid() bool {
	return (p.Directory == "" && !p.Enabled || localPath(p.Directory)) && (p.Hours == 1 || p.Hours == 24 || p.Hours == 168) && p.Keep >= 1 && p.Keep <= 100
}

func (s *TaskService) backupPolicy() (backupPolicy, error) {
	if s.shell == nil || s.shell.ctx.Err() != nil || s.manager == nil || !filepath.IsAbs(s.shell.path) {
		return backupPolicy{}, errBackupState
	}
	b, err := readLocalFile(filepath.Join(filepath.Dir(s.shell.path), "backup.json"), 256<<10)
	if errors.Is(err, os.ErrNotExist) {
		return backupPolicy{BackupStatus: BackupStatus{Hours: 24, Keep: 7}}, nil
	}
	var p backupPolicy
	if err != nil || !readBackupJSON(b, &p) || !p.valid() {
		return backupPolicy{}, errBackupState
	}
	return p, nil
}

func writeBackupFile(dir, name string, b []byte) error {
	f, err := os.CreateTemp(dir, ".downplus-backup-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

func (s *TaskService) saveBackupPolicy(p backupPolicy) error {
	if !p.valid() {
		return errBackupPolicy
	}
	b, err := json.Marshal(p)
	if err != nil || len(b) > 256<<10 || writeBackupFile(filepath.Dir(s.shell.path), "backup.json", b) != nil {
		return errBackupState
	}
	return nil
}

func (s *TaskService) BackupStatus() (BackupStatus, error) {
	backupMu.Lock()
	defer backupMu.Unlock()
	p, err := s.backupPolicy()
	return p.BackupStatus, err
}

func backupFolder(dir string) bool {
	if !localPath(dir) {
		return false
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return false
	}
	// Reject mapped network drives as well as UNC paths.
	_, _, err = localDiskSpace(dir)
	return err == nil
}

func (s *TaskService) ChooseBackupDirectory() error {
	if s.app == nil {
		return errBackupState
	}
	dir, err := s.PickDirectory()
	if err != nil {
		return errBackupPolicy
	}
	if dir == "" {
		return nil
	}
	return s.setBackupDirectory(dir)
}

func (s *TaskService) setBackupDirectory(dir string) error {
	backupMu.Lock()
	defer backupMu.Unlock()
	if !backupFolder(dir) {
		return errBackupPolicy
	}
	p, err := s.backupPolicy()
	if err != nil {
		return err
	}
	// A new directory has a new retention history and needs a fresh opt-in.
	if p.Directory != dir {
		p = backupPolicy{BackupStatus: BackupStatus{Directory: dir, Hours: p.Hours, Keep: p.Keep}}
	}
	return s.saveBackupPolicy(p)
}

func (s *TaskService) ConfigureBackup(enabled bool, hours, keep int) error {
	backupMu.Lock()
	defer backupMu.Unlock()
	p, err := s.backupPolicy()
	if err != nil {
		return err
	}
	if enabled && !backupFolder(p.Directory) {
		return errBackupPolicy
	}
	if !enabled {
		p.Next = 0
	} else if !p.Enabled || hours != p.Hours {
		p.Next = time.Now().Add(time.Duration(hours) * time.Hour).UnixMilli()
	}
	p.Enabled, p.Hours, p.Keep = enabled, hours, keep
	return s.saveBackupPolicy(p)
}

// Only prune unmodified files from this profile's private manifest. Neither
// a matching filename nor an externally supplied JSON archive is sufficient.
func (p *backupPolicy) prune() bool {
	failed := false
	keep := p.Files[:0]
	for _, entry := range p.Files[:len(p.Files)-p.Keep] {
		if filepath.Base(entry.Name) != entry.Name || !strings.HasPrefix(entry.Name, "DownPlus-") || !strings.HasSuffix(entry.Name, ".json") {
			continue
		}
		path := filepath.Join(p.Directory, entry.Name)
		if !localPath(path) {
			continue
		}
		b, err := readLocalFile(path, backupLimit)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err == nil && backupHash(b) != entry.Hash {
			continue
		}
		if err != nil || os.Remove(path) != nil {
			failed = true
			if len(keep) < 100 {
				keep = append(keep, entry)
			}
		}
	}
	p.Files = append(keep, p.Files[len(p.Files)-p.Keep:]...)
	return failed
}

func (s *TaskService) RunBackup(lib BackupLibrary, scheduled bool) (bool, error) {
	return s.runBackup(lib, scheduled, time.Now())
}

func (s *TaskService) runBackup(lib BackupLibrary, scheduled bool, now time.Time) (bool, error) {
	backupMu.Lock()
	defer backupMu.Unlock()
	p, err := s.backupPolicy()
	if err != nil {
		return false, err
	}
	if scheduled && (!p.Enabled || p.Next > now.UnixMilli()) {
		return false, nil
	}
	if p.Directory == "" {
		return false, errBackupPolicy
	}
	fail := func(reason error) (bool, error) {
		p.Problem = reason.Error()
		if p.Enabled {
			p.Next = now.Add(15 * time.Minute).UnixMilli()
		}
		if err := s.saveBackupPolicy(p); err != nil {
			return false, err
		}
		return false, reason
	}
	if !backupFolder(p.Directory) {
		return fail(errBackupWrite)
	}
	data, err := s.backupSnapshot(lib, now)
	if err != nil {
		return fail(errBackupFormat)
	}
	b, err := encodeBackup(data)
	if err != nil {
		return fail(errBackupFormat)
	}
	name := "DownPlus-" + now.UTC().Format("20060102-150405Z") + "-" + rand.Text() + ".json"
	if writeBackupFile(p.Directory, name, b) != nil {
		return fail(errBackupWrite)
	}
	p.Files = append(p.Files, backupFile{name, backupHash(b)})
	p.File, p.Last, p.Problem = name, now.UnixMilli(), ""
	if p.Enabled {
		p.Next = now.Add(time.Duration(p.Hours) * time.Hour).UnixMilli()
	}
	if err = s.saveBackupPolicy(p); err != nil {
		return true, err
	}
	if len(p.Files) > p.Keep {
		if p.prune() {
			p.Problem = errBackupPrune.Error()
			err = errBackupPrune
		}
		if saveErr := s.saveBackupPolicy(p); saveErr != nil {
			return true, saveErr
		}
	}
	return true, err
}
