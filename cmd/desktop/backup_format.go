package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"downplus/internal/automation"
	"downplus/internal/task"
)

const backupLimit = 32 << 20

var (
	errBackupFormat = errors.New("备份损坏、版本不支持或内容无效")
	backupID        = regexp.MustCompile(`^[a-zA-Z0-9-]{1,48}$`)
	backupPrivate   = regexp.MustCompile(`(?i)(^|[^a-z0-9])(auth(entication|orization)?|api[-_]?key|access[-_]?key|bearer|cookie|credentials?|jwt|pass(key|word|wd)?|private|secret|session(id)?|sig(n|nature)?|token)([^a-z0-9]|$)|[a-z0-9_-]{32,}`)
)

type BackupLabel struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
}
type BackupMark struct {
	Favorite bool     `json:"favorite"`
	Category string   `json:"category"`
	Tags     []string `json:"tags"`
}
type BackupLibrary struct {
	Tags       []BackupLabel         `json:"tags"`
	Categories []BackupLabel         `json:"categories"`
	Marks      map[string]BackupMark `json:"marks"`
}

func (l BackupLibrary) valid() bool {
	catalog := func(labels []BackupLabel) map[string]bool {
		if len(labels) > 100 {
			return nil
		}
		ids := map[string]bool{}
		for _, label := range labels {
			if !backupID.MatchString(label.ID) || ids[label.ID] || strings.TrimSpace(label.Name) == "" || len(label.Name) > 96 || len(utf16.Encode([]rune(label.Name))) > 24 || strings.IndexFunc(label.Name, unicode.IsControl) >= 0 {
				return nil
			}
			switch label.Color {
			case "#2563eb", "#008477", "#659127", "#c37806", "#d64d3a", "#c73478", "#8250c7", "#667487":
			default:
				return nil
			}
			ids[label.ID] = true
		}
		return ids
	}
	tags, categories := catalog(l.Tags), catalog(l.Categories)
	if tags == nil || categories == nil {
		return false
	}
	for id, mark := range l.Marks {
		if !backupID.MatchString(id) || mark.Category != "" && !categories[mark.Category] || len(mark.Tags) > len(tags) {
			return false
		}
		for i, key := range mark.Tags {
			if !tags[key] || slices.Contains(mark.Tags[:i], key) {
				return false
			}
		}
	}
	return true
}

// This allowlist is independent of task.Input and Settings. Newly introduced
// transport options and OS integrations must never silently enter an archive.
type backupPreferences struct {
	Concurrency  int     `json:"concurrency"`
	AutoCategory bool    `json:"autoCategory"`
	SpeedLimit   int64   `json:"speedLimit"`
	UploadLimit  int64   `json:"uploadLimit"`
	SeedRatio    float64 `json:"seedRatio"`
}
type backupRecord struct {
	ID             string      `json:"id"`
	Status         task.Status `json:"status"`
	CreatedAt      int64       `json:"createdAt"`
	Downloaded     int64       `json:"downloaded"`
	Total          int64       `json:"total"`
	Trashed        bool        `json:"trashed,omitempty"`
	URL            string      `json:"url,omitempty"`
	Name           string      `json:"name,omitempty"`
	Policy         task.Policy `json:"policy,omitempty"`
	Priority       int         `json:"priority,omitempty"`
	SpeedLimit     int64       `json:"speedLimit,omitempty"`
	MaxConnections int         `json:"maxConnections,omitempty"`
	SHA256         string      `json:"expectedSHA256,omitempty"`
	SHA512         string      `json:"expectedSHA512,omitempty"`
}
type backupData struct {
	Created    time.Time         `json:"created"`
	Tasks      []backupRecord    `json:"tasks"`
	Settings   backupPreferences `json:"settings"`
	Library    BackupLibrary     `json:"library"`
	Automation automation.Config `json:"automation"`
}
type backupArchive struct {
	Format  string     `json:"format"`
	Version int        `json:"version"`
	SHA256  string     `json:"sha256"`
	Data    backupData `json:"data"`
}

func backupPublic(raw, name string) bool {
	u, err := task.ParseURL(raw)
	if err != nil || u.String() != raw || task.Protocol(raw) != "http" || u.ForceQuery || u.RawQuery != "" {
		return false
	}
	return !strings.ContainsAny(u.Path, `?&#=;@%\`) && strings.IndexFunc(u.Path, unicode.IsControl) < 0 &&
		!backupPrivate.MatchString(u.Host+u.Path) && !backupPrivate.MatchString(name)
}

func (r backupRecord) input(dir string) task.Input {
	return task.Input{Directory: dir, URL: r.URL, Name: r.Name, StartPaused: true, Policy: r.Policy, SpeedLimit: r.SpeedLimit, MaxConnections: r.MaxConnections, Priority: r.Priority, ExpectedSHA256: r.SHA256, ExpectedSHA512: r.SHA512}
}

func (s *TaskService) backupSnapshot(lib BackupLibrary, now time.Time) (backupData, error) {
	view, err := s.GetAutomation()
	if err != nil {
		return backupData{}, err
	}
	settings := s.shell.current()
	snapshot := s.manager.List()
	data := backupData{Created: now.UTC(), Tasks: make([]backupRecord, 0, len(snapshot.Tasks)), Library: lib, Automation: view.Config,
		Settings: backupPreferences{snapshot.Concurrency, settings.AutoCategory, view.RegularLimit, settings.UploadLimit, settings.SeedRatio}}
	data.Library.Marks = map[string]BackupMark{}
	for _, t := range snapshot.Tasks {
		r := backupRecord{ID: t.ID, Status: t.Status, CreatedAt: t.CreatedAt, Downloaded: t.Downloaded, Total: t.Total, Trashed: t.Trashed}
		// Keep history but omit even the filename for private sources: the name
		// itself may have been derived from a signed path or response header.
		if t.Username == "" && t.HostKey == "" && t.PluginID == "" && t.SourceURL == "" && t.BT == nil && backupPublic(t.URL, t.Name) {
			r.URL, r.Name, r.Policy, r.Priority = t.URL, t.Name, t.Policy, t.Priority
			r.SpeedLimit, r.MaxConnections = t.SpeedLimit, t.MaxConnections
			r.SHA256, r.SHA512 = t.ExpectedSHA256, t.ExpectedSHA512
		}
		data.Tasks = append(data.Tasks, r)
		if mark, ok := lib.Marks[t.ID]; ok {
			data.Library.Marks[t.ID] = mark
		}
	}
	slices.SortFunc(data.Tasks, func(a, b backupRecord) int { return strings.Compare(a.ID, b.ID) })
	return data, data.validate(snapshot.Directory)
}

func (data backupData) validate(directory string) error {
	p := data.Settings
	if data.Created.IsZero() || data.Tasks == nil || !data.Library.valid() || !task.ValidSpeedLimit(p.SpeedLimit) || !task.ValidSpeedLimit(p.UploadLimit) || p.Concurrency < 1 || p.Concurrency > 16 || p.SeedRatio < 0 || p.SeedRatio > 10000 {
		return errBackupFormat
	}
	if _, err := data.Automation.Normalize(); err != nil {
		return errBackupFormat
	}
	seen := map[string]bool{}
	for _, r := range data.Tasks {
		if !backupID.MatchString(r.ID) || seen[r.ID] || r.Downloaded < 0 || r.Total < -1 {
			return errBackupFormat
		}
		switch r.Status {
		case task.Queued, task.Connecting, task.Downloading, task.Pausing, task.Paused, task.Failed, task.Verifying,
			task.RetryWait, task.NeedsAction, task.Completed, task.Cancelled, task.Scheduled, task.Processing, task.Seeding:
		default:
			return errBackupFormat
		}
		seen[r.ID] = true
		if r.URL == "" {
			continue
		}
		if !backupPublic(r.URL, r.Name) || r.Name == "" {
			return errBackupFormat
		}
		if _, err := task.New(r.input(directory)); err != nil {
			return errBackupFormat
		}
	}
	for id := range data.Library.Marks {
		if !seen[id] {
			return errBackupFormat
		}
	}
	return nil
}

func backupHash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func encodeBackup(data backupData) ([]byte, error) {
	payload, err := json.Marshal(data)
	if err != nil || len(payload) > backupLimit {
		return nil, errBackupFormat
	}
	b, err := json.MarshalIndent(backupArchive{"DownPlus", 1, backupHash(payload), data}, "", "  ")
	if err != nil || len(b) > backupLimit {
		return nil, errBackupFormat
	}
	return b, nil
}

func readBackupJSON(b []byte, target any) bool {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return utf8.Valid(b) && dec.Decode(target) == nil && dec.Decode(new(any)) == io.EOF
}

func decodeBackup(b []byte, directory string) (backupData, error) {
	var archive backupArchive
	if len(b) > backupLimit || !readBackupJSON(b, &archive) || archive.Format != "DownPlus" || archive.Version != 1 {
		return backupData{}, errBackupFormat
	}
	payload, err := json.Marshal(archive.Data)
	if err != nil || backupHash(payload) != archive.SHA256 {
		return backupData{}, errBackupFormat
	}
	return archive.Data, archive.Data.validate(directory)
}
