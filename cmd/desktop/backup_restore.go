package main

import (
	"crypto/rand"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"downplus/internal/automation"
	"downplus/internal/task"
)

type BackupPreview struct {
	Token    string `json:"token"`
	Created  int64  `json:"created"`
	Tasks    int    `json:"tasks"`
	Eligible int    `json:"eligible"`
	Labels   int    `json:"labels"`
	Rules    int    `json:"rules"`
}

type BackupImport struct {
	Added   int           `json:"added"`
	Skipped int           `json:"skipped"`
	Library BackupLibrary `json:"library"`
	Warning string        `json:"warning"`
}

// Review and confirmation refer to the same bounded, validated snapshot.
// A caller cannot submit its own path, settings, rule payload or task list.
type pendingBackup struct {
	owner *TaskService
	token string
	data  backupData
}

var backupReview pendingBackup
var errBackupImport = errors.New("导入未完成，请检查本地目录和规则数量后重试")

func (s *TaskService) PreviewBackup() (*BackupPreview, error) {
	if s.app == nil || s.manager == nil || s.shell == nil {
		return nil, errBackupState
	}
	filter := s.shell.current().text("DownPlus 备份", "DownPlus backup")
	path, err := s.app.Dialog.OpenFile().AttachToWindow(s.window).CanChooseFiles(true).AddFilter(filter, "*.json").PromptForSingleSelection()
	if err != nil {
		return nil, errBackupFormat
	}
	if path == "" {
		return nil, nil
	}
	return s.previewBackup(path)
}

func (s *TaskService) previewBackup(path string) (*BackupPreview, error) {
	if !localPath(path) || !strings.EqualFold(filepath.Ext(path), ".json") || !backupFolder(filepath.Dir(path)) {
		return nil, errBackupFormat
	}
	b, err := readLocalFile(path, backupLimit)
	if err != nil {
		return nil, errBackupFormat
	}
	data, err := decodeBackup(b, s.shell.current().Directory)
	if err != nil {
		return nil, err
	}
	p := &BackupPreview{Token: rand.Text(), Created: data.Created.UnixMilli(), Tasks: len(data.Tasks), Labels: len(data.Library.Tags) + len(data.Library.Categories), Rules: len(data.Automation.Sites) + len(data.Automation.Rules) + len(data.Automation.Schedules)}
	for _, r := range data.Tasks {
		if r.URL != "" && !r.Trashed {
			p.Eligible++
		}
	}
	backupMu.Lock()
	defer backupMu.Unlock()
	backupReview = pendingBackup{s, p.Token, data}
	time.AfterFunc(5*time.Minute, func() { s.CancelBackupPreview(p.Token) })
	return p, nil
}

func (s *TaskService) CancelBackupPreview(token string) {
	backupMu.Lock()
	defer backupMu.Unlock()
	if backupReview.owner == s && backupReview.token == token {
		backupReview = pendingBackup{}
	}
}

// As in batch creation, fold only host case and default ports. Do not modify
// path semantics, query parameters or any URL already in the local database.
func backupKey(raw string) string {
	u, err := task.ParseURL(raw)
	if err != nil {
		return raw
	}
	u.Host = strings.ToLower(u.Host)
	if u.Scheme == "https" && u.Port() == "443" || u.Scheme == "http" && u.Port() == "80" {
		u.Host = strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String()
}

func addDisabled[T any](current, incoming []T, disable func(*T)) []T {
	for _, item := range incoming {
		disable(&item)
		if !slices.ContainsFunc(current, func(existing T) bool { disable(&existing); return reflect.DeepEqual(existing, item) }) {
			current = append(current, item)
		}
	}
	return current
}

func (s *TaskService) importBackupRules(rules automation.Config) error {
	view, err := s.GetAutomation()
	if err != nil {
		return err
	}
	c := view.Config
	disable := func(r *automation.Rule) { r.Enabled = false }
	c.Sites = addDisabled(c.Sites, rules.Sites, disable)
	c.Rules = addDisabled(c.Rules, rules.Rules, disable)
	c.Schedules = addDisabled(c.Schedules, rules.Schedules, func(r *automation.Schedule) { r.Enabled = false })
	_, err = s.SaveAutomation(c)
	return err
}

func (s *TaskService) importBackupSettings(p backupPreferences) error {
	sh := s.shell
	sh.saveMu.Lock()
	defer sh.saveMu.Unlock()
	v := sh.current()
	v.Concurrency, v.AutoCategory, v.SeedRatio, v.UploadLimit = p.Concurrency, p.AutoCategory, p.SeedRatio, p.UploadLimit
	old := s.manager.RegularSpeedLimit()
	if err := s.manager.SetGlobalSpeedLimit(p.SpeedLimit); err != nil {
		return err
	}
	if err := sh.save(v); err != nil {
		return errors.Join(err, s.manager.SetGlobalSpeedLimit(old))
	}
	if sh.app != nil {
		sh.app.Event.Emit("settings:changed", sh.current())
	}
	return nil
}

func (s *TaskService) ImportBackup(token string, settings, rules bool) (BackupImport, error) {
	backupMu.Lock()
	defer backupMu.Unlock()
	var result BackupImport
	if token == "" || backupReview.owner != s || backupReview.token != token || s.shell.ctx.Err() != nil {
		return result, errBackupFormat
	}
	data := backupReview.data
	backupReview = pendingBackup{}
	before := s.manager.List()
	byID, byURL := map[string]bool{}, map[string]string{}
	for _, t := range before.Tasks {
		byID[t.ID] = true
		byURL[backupKey(t.URL)] = t.ID
	}
	pending := []task.Input{}
	for _, r := range data.Tasks {
		if r.Trashed || r.URL == "" || byID[r.ID] {
			continue
		}
		key := backupKey(r.URL)
		if _, exists := byURL[key]; exists {
			continue
		}
		byURL[key] = ""
		pending = append(pending, r.input(before.Directory))
	}
	// Use the manager's normal collision checks and transactional batch writes.
	// A partial import is visible and can be retried without replacing tasks.
	for batch := range slices.Chunk(pending, 100) {
		if err := s.manager.CreateBatch(batch); err != nil {
			result.Warning = errBackupImport.Error()
			break
		}
		result.Added += len(batch)
	}
	result.Skipped = len(data.Tasks) - result.Added
	if result.Warning == "" && rules && s.importBackupRules(data.Automation) != nil {
		result.Warning = errBackupImport.Error()
	}
	if result.Warning == "" && settings && s.importBackupSettings(data.Settings) != nil {
		result.Warning = errBackupImport.Error()
	}
	for _, t := range s.manager.List().Tasks {
		if !byID[t.ID] {
			byURL[backupKey(t.URL)] = t.ID
		}
	}
	result.Library = data.Library
	result.Library.Marks = map[string]BackupMark{}
	for _, r := range data.Tasks {
		mark, ok := data.Library.Marks[r.ID]
		if !ok {
			continue
		}
		id := r.ID
		if !byID[id] {
			id = byURL[backupKey(r.URL)]
		}
		if id != "" {
			result.Library.Marks[id] = mark
		}
	}
	return result, nil
}
