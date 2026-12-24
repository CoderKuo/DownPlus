package core

import (
	"errors"
	"os"
	"strings"

	"downplus/internal/task"
)

// Duplicate is a sparse, local-only hint. Never return the historical input,
// signed URL, digest, credentials or checkpoint to the caller.
type Duplicate struct {
	Index     int    `json:"index"`
	Name      string `json:"name"`
	Directory string `json:"directory"`
	HistoryID string `json:"historyID,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Local     bool   `json:"local"`
	Suggested string `json:"suggested"`
}

// Take only immutable strings under mu. URL normalization, path comparisons
// and filesystem probes must not hold up progress updates or clone BT data.
type nameRecord struct {
	id, path, partial   string
	url, sha256, sha512 string
	created             int64
}

func (m *Manager) nameHistory() ([]nameRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, closing
	}
	records := make([]nameRecord, 0, len(m.items))
	for _, item := range m.items {
		t := &item.task
		r := nameRecord{id: t.ID, path: t.Path(), partial: t.Partial(), created: t.CreatedAt,
			url: t.URL, sha256: t.ExpectedSHA256, sha512: t.ExpectedSHA512}
		if t.Status == task.Completed {
			if t.SHA256 != "" {
				r.sha256 = t.SHA256
			}
			if t.SHA512 != "" {
				r.sha512 = t.SHA512
			}
		}
		records = append(records, r)
	}
	return records, nil
}

func duplicateKey(raw string) string {
	// BT identity does not depend on display names or tracker parameters.
	if strings.HasPrefix(raw, "torrent://") {
		return "magnet:?xt=urn:btih:" + strings.TrimPrefix(raw, "torrent://")
	}
	if strings.HasPrefix(raw, "magnet:") {
		if in, err := portable(task.Input{URL: raw}); err == nil {
			return in.URL
		}
	}
	// Keep query strings and signed paths intact, like CreateBatch.
	return batchURLKey(raw)
}

// CheckDuplicates is a read-only preview. The real Create/CreateBatch still
// reserves names again under the manager lock, including newly arrived files.
func (m *Manager) CheckDuplicates(inputs []task.Input) ([]Duplicate, error) {
	if len(inputs) < 1 || len(inputs) > 100 {
		return nil, errors.New("每批请输入 1 到 100 个链接")
	}
	m.mu.Lock()
	directory := m.directory
	m.mu.Unlock()
	targets := make([]task.Task, len(inputs))
	type match struct {
		id      string
		created int64
	}
	wanted := make(map[string]match)
	for i, input := range inputs {
		if input.Directory == "" {
			input.Directory = directory
		}
		t, err := task.New(input)
		if err != nil {
			return nil, err
		}
		targets[i] = t
		wanted[duplicateKey(t.URL)] = match{}
		wanted[strings.ToLower(t.Path())] = match{}
		if t.ExpectedSHA256 != "" {
			wanted[t.ExpectedSHA256] = match{}
		}
		if t.ExpectedSHA512 != "" {
			wanted[t.ExpectedSHA512] = match{}
		}
	}
	records, err := m.nameHistory()
	if err != nil {
		return nil, err
	}
	reserved := make(map[string]bool, 2*len(records)+len(inputs))
	for _, r := range records {
		path, partial := strings.ToLower(r.path), strings.ToLower(r.partial)
		reserved[path], reserved[partial] = true, true
		for _, key := range [...]string{path, partial, duplicateKey(r.url), r.sha256, r.sha512} {
			if old, ok := wanted[key]; ok && (r.created > old.created || r.created == old.created && r.id > old.id) {
				wanted[key] = match{r.id, r.created}
			}
		}
	}

	// Protect all requested names before allocating any alternatives. If a.txt
	// exists, its proposed copy must not make a fresh a (1).txt look duplicated.
	out := []Duplicate{}
	for i, target := range targets {
		hit := Duplicate{Index: i, Name: target.Name, Directory: target.Directory}
		key := strings.ToLower(target.Path())
		if id := wanted[target.ExpectedSHA256].id; id != "" {
			hit.HistoryID, hit.Reason = id, "digest"
		} else if id := wanted[target.ExpectedSHA512].id; id != "" {
			hit.HistoryID, hit.Reason = id, "digest"
		} else if id := wanted[duplicateKey(target.URL)].id; id != "" {
			hit.HistoryID, hit.Reason = id, "url"
		} else if id := wanted[key].id; id != "" {
			hit.HistoryID, hit.Reason = id, "reserved"
		} else if reserved[key] {
			hit.Reason = "batch"
		}
		// A directory or a dangling symlink also occupies the destination.
		_, err := os.Lstat(target.Path())
		hit.Local = err == nil
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("无法检查目标文件，请检查目录权限")
		}
		if !hit.Local && !reserved[key] {
			hit.Suggested = target.Name
		}
		reserved[key] = true
		if hit.Reason != "" || hit.Local {
			out = append(out, hit)
		}
	}
	next := make(map[string]int)
	for i, hit := range out {
		if hit.Suggested != "" {
			continue
		}
		candidate := targets[hit.Index]
		if err := reserveName(&candidate, reserved, next); err != nil {
			return nil, err
		}
		out[i].Suggested = candidate.Name
	}
	return out, nil
}
