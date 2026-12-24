package main

import (
	"crypto/rand"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"downplus/internal/foldersync"
)

// The desktop has a single native window. Keep at most its two current picker
// grants, scoped to the originating shell. Never accept paths from JavaScript.
type FolderSyncChoice struct {
	Token string `json:"token"`
	Path  string `json:"path"`
}

var syncFolders struct {
	sync.Mutex
	shell          *desktopShell
	source, target FolderSyncChoice
}

var errSyncBusy = errors.New("sync in progress")

func (s *TaskService) folderSyncError(err error) error {
	if err == nil {
		return nil
	}
	var v Settings
	if s.shell != nil && s.shell.config.Load() != nil {
		v = s.shell.current()
	}
	switch {
	case errors.Is(err, foldersync.ErrOverlap):
		return errors.New(v.text("目录重叠、规则重复或可能形成循环。请选择与应用数据目录和其他同步方向互不影响的文件夹。", "Overlapping folders, a duplicate rule or a sync loop. Choose separate folders outside app data and other sync paths."))
	case errors.Is(err, foldersync.ErrFolder):
		return errors.New(v.text("无法访问同步文件夹。请检查 NAS 连接、目录权限和符号链接。", "Cannot access a sync folder. Check the NAS connection, permissions and symbolic links."))
	case errors.Is(err, foldersync.ErrLimit):
		return errors.New(v.text("同步目录超过 128 层或 250000 项，请选择较小的文件夹。", "Sync exceeds 128 levels or 250,000 entries. Select a smaller folder."))
	case errors.Is(err, foldersync.ErrChanged):
		return errors.New(v.text("同步时文件发生变化，请在文件写入完成后重试。", "A file changed during sync. Retry when writes have finished."))
	case errors.Is(err, foldersync.ErrRules):
		return errors.New(v.text("无法读写同步规则，请检查应用数据目录和规则文件。", "Cannot read or save sync rules. Check the application data directory and rule file."))
	case errors.Is(err, foldersync.ErrRule):
		return errors.New(v.text("同步规则无效或已达 32 条上限，请重新选择文件夹或移除旧规则。", "Invalid sync rule or 32-rule limit reached. Choose folders again or remove an old rule."))
	case errors.Is(err, errSyncBusy):
		return errors.New(v.text("另一项同步正在执行，请稍后重试。", "Another sync is running. Try again later."))
	default:
		return errors.New(v.text("同步未完成，请检查共享连接、读写权限和可用空间后重试。", "Sync incomplete. Check the share connection, permissions and free space, then retry."))
	}
}

func (s *TaskService) folderSyncStore() (foldersync.Store, error) {
	if s.shell == nil || !filepath.IsAbs(s.shell.path) || s.shell.ctx == nil || s.shell.ctx.Err() != nil {
		return foldersync.Store{}, s.folderSyncError(foldersync.ErrRules)
	}
	return foldersync.Store{Dir: filepath.Dir(s.shell.path), Now: time.Now}, nil
}

func (s *TaskService) ChooseFolderSync(source bool) (*FolderSyncChoice, error) {
	if _, err := s.folderSyncStore(); err != nil {
		return nil, err
	}
	if s.app == nil {
		return nil, s.folderSyncError(foldersync.ErrFolder)
	}
	path, err := s.PickDirectory()
	if err != nil || path == "" {
		return nil, s.folderSyncError(err)
	}
	if !syncFolders.TryLock() {
		return nil, s.folderSyncError(errSyncBusy)
	}
	defer syncFolders.Unlock()
	choice := s.rememberSyncFolder(source, path)
	return &choice, nil
}

func (s *TaskService) rememberSyncFolder(source bool, path string) FolderSyncChoice {
	if syncFolders.shell != s.shell {
		syncFolders.source, syncFolders.target = FolderSyncChoice{}, FolderSyncChoice{}
		syncFolders.shell = s.shell
	}
	choice := FolderSyncChoice{Token: rand.Text(), Path: filepath.Clean(path)}
	if source {
		syncFolders.source = choice
	} else {
		syncFolders.target = choice
	}
	return choice
}

func (s *TaskService) syncDraft(source, target string, recursive bool) (foldersync.Rule, error) {
	if syncFolders.shell != s.shell || source == "" || target == "" || source != syncFolders.source.Token || target != syncFolders.target.Token {
		return foldersync.Rule{}, s.folderSyncError(foldersync.ErrRule)
	}
	return foldersync.Rule{Source: syncFolders.source.Path, Target: syncFolders.target.Path, Recursive: recursive}, nil
}

func (s *TaskService) FolderSyncRules() ([]foldersync.Rule, error) {
	store, err := s.folderSyncStore()
	if err != nil {
		return nil, err
	}
	// Atomic replacement allows the UI to read the last completed state even
	// during a long network copy.
	rules, err := store.List()
	return rules, s.folderSyncError(err)
}

func (s *TaskService) PreviewFolderSync(id, source, target string, recursive bool) (foldersync.Report, error) {
	store, err := s.folderSyncStore()
	if err != nil {
		return foldersync.Report{}, err
	}
	if !syncFolders.TryLock() {
		return foldersync.Report{}, s.folderSyncError(errSyncBusy)
	}
	defer syncFolders.Unlock()
	r := foldersync.Rule{ID: id}
	if id == "" {
		r, err = s.syncDraft(source, target, recursive)
		if err != nil {
			return foldersync.Report{}, err
		}
	}
	report, err := store.Preview(s.shell.ctx, r)
	return report, s.folderSyncError(err)
}

func (s *TaskService) SaveFolderSync(source, target string, recursive bool, minutes int) error {
	store, err := s.folderSyncStore()
	if err != nil {
		return err
	}
	if !syncFolders.TryLock() {
		return s.folderSyncError(errSyncBusy)
	}
	defer syncFolders.Unlock()
	r, err := s.syncDraft(source, target, recursive)
	if err != nil {
		return err
	}
	r.Minutes = minutes
	if err := store.Add(r); err != nil {
		return s.folderSyncError(err)
	}
	syncFolders.source, syncFolders.target = FolderSyncChoice{}, FolderSyncChoice{}
	return nil
}

func (s *TaskService) ChangeFolderSync(id string, minutes int, remove bool) error {
	store, err := s.folderSyncStore()
	if err != nil {
		return err
	}
	if !syncFolders.TryLock() {
		return s.folderSyncError(errSyncBusy)
	}
	defer syncFolders.Unlock()
	return s.folderSyncError(store.Change(id, minutes, remove))
}

func (s *TaskService) RunFolderSync(id string) (foldersync.Report, error) {
	store, err := s.folderSyncStore()
	if err != nil {
		return foldersync.Report{}, err
	}
	if !syncFolders.TryLock() {
		return foldersync.Report{}, s.folderSyncError(errSyncBusy)
	}
	defer syncFolders.Unlock()
	report, err := store.Run(s.shell.ctx, id)
	return report, s.folderSyncError(err)
}

func (s *TaskService) TickFolderSync() (bool, error) {
	store, err := s.folderSyncStore()
	if err != nil {
		return false, err
	}
	if !syncFolders.TryLock() {
		return false, nil
	}
	defer syncFolders.Unlock()
	changed, err := store.Tick(s.shell.ctx)
	return changed, s.folderSyncError(err)
}
