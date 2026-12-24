package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"downplus/internal/task"
)

// The preview and the commit use the same bounded RE2 rules. Date is an
// explicit local calendar day, so confirming across midnight is deterministic.
type RenameRule struct {
	Template    string `json:"template"`
	Pattern     string `json:"pattern"`
	Replacement string `json:"replacement"`
	Start       int    `json:"start"`
	Digits      int    `json:"digits"`
	Date        string `json:"date"`
}

type RenameRow struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Before   string `json:"before"`
	After    string `json:"after"`
	Problem  string `json:"problem,omitempty"`
}

type RenameResult struct {
	Renamed []string `json:"renamed"`
	Failed  string   `json:"failed,omitempty"`
	Problem string   `json:"problem,omitempty"`
}

var (
	ErrRenameCount    = errors.New("请选择 1 到 100 个不同的任务")
	ErrRenamePattern  = errors.New("正则表达式无效或替换内容过长")
	ErrRenameTemplate = errors.New("请检查模板、序号和日期，模板只支持 {name}、{ext}、{n} 和 {date}")
	errRenameStale    = errors.New("任务已变化，请重新预览")
)

func (r RenameRule) compile() (*regexp.Regexp, error) {
	if strings.TrimSpace(r.Template) == "" || len(r.Template) > 512 || r.Digits < 1 || r.Digits > 8 || r.Start < 0 || r.Start > 999999 {
		return nil, ErrRenameTemplate
	}
	if strings.Contains(r.Template, "{date}") {
		if _, err := time.Parse(time.DateOnly, r.Date); err != nil {
			return nil, ErrRenameTemplate
		}
	}
	literal := strings.NewReplacer("{name}", "", "{ext}", "", "{n}", "", "{date}", "").Replace(r.Template)
	if strings.ContainsAny(literal, "{}") {
		return nil, ErrRenameTemplate
	}
	if len(r.Pattern) > 512 || len(r.Replacement) > 256 {
		return nil, ErrRenamePattern
	}
	if r.Pattern == "" {
		return nil, nil
	}
	re, err := regexp.Compile(r.Pattern)
	if err != nil || re.NumSubexp() > 32 {
		return nil, ErrRenamePattern
	}
	return re, nil
}

func (r RenameRule) apply(re *regexp.Regexp, name string, index int) string {
	ext := filepath.Ext(name)
	if ext == name { // .env is a name, not an empty stem with an extension.
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	if re != nil {
		stem = re.ReplaceAllString(stem, r.Replacement)
		if len(stem) > 210 {
			return ""
		}
	}
	number := fmt.Sprintf("%0*d", r.Digits, r.Start+index)
	// Replace tokens in one pass; braces in the original name stay literal.
	return strings.TrimSpace(strings.NewReplacer("{name}", stem, "{ext}", ext, "{n}", number, "{date}", r.Date).Replace(r.Template))
}

// This cheap metadata check deliberately does not establish ownership. Only
// Rename, while holding its per-record lease, verifies the saved block hashes.
func renameFiles(t task.Task, name string) (partial string, problem string) {
	if t.Status == task.Completed {
		info, err := os.Lstat(t.Path())
		if !t.Checkpoint.Sealed || t.Downloaded != t.Total || err != nil || !info.Mode().IsRegular() ||
			t.Downloaded != info.Size() || t.Checkpoint.ModTime == 0 || t.Checkpoint.ModTime != info.ModTime().UnixNano() {
			return "", "file"
		}
	} else if t.Checkpoint.PartialPath == "" {
		info, err := os.Lstat(t.Partial())
		if errors.Is(err, os.ErrNotExist) {
			t.Name = name
			partial = t.Partial()
		} else if err != nil || !info.Mode().IsRegular() {
			return "", "file"
		}
	}
	return partial, ""
}

func (m *Manager) PreviewRename(ids []string, rule RenameRule) ([]RenameRow, error) {
	if len(ids) == 0 || len(ids) > 100 {
		return nil, ErrRenameCount
	}
	re, err := rule.compile()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			return nil, ErrRenameCount
		}
		seen[id] = true
	}
	rows := make([]RenameRow, len(ids))
	tasks := make([]task.Task, len(ids))
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, closing
	}
	reserved := make(map[string]bool, 2*len(m.items))
	for _, item := range m.items {
		reserved[strings.ToLower(item.task.Path())] = true
		reserved[strings.ToLower(item.task.Partial())] = true
	}
	for i, id := range ids {
		rows[i].ID = id
		item := m.items[id]
		if item == nil || item.task.Trashed {
			rows[i].Problem = "missing"
			continue
		}
		tasks[i] = item.task
		if active(item.task.Status) || item.fileOp {
			rows[i].Problem = "busy"
		}
	}
	m.mu.Unlock()

	claims := make(map[string]int, len(ids))
	for i, t := range tasks {
		row := &rows[i]
		if row.Problem == "missing" {
			continue
		}
		row.Revision, row.Before = t.Revision, t.Name
		row.After = rule.apply(re, t.Name, i)
		if row.Problem != "" {
			continue
		}
		if task.Protocol(t.URL) == "bt" {
			row.Problem = "bt"
			continue
		}
		if row.After == row.Before {
			continue
		}
		in := t.Input
		in.Name = row.After
		next, err := task.New(in)
		if err != nil || row.After == "" || next.Name != row.After {
			row.Problem = "invalid"
			continue
		}
		partial, issue := renameFiles(t, row.After)
		if issue != "" {
			row.Problem = issue
			continue
		}
		for _, path := range [...]string{next.Path(), partial} {
			if path == "" {
				continue
			}
			key := strings.ToLower(path)
			if other, exists := claims[key]; exists {
				rows[other].Problem, row.Problem = "duplicate", "duplicate"
				break
			}
			claims[key] = i
			if _, err := os.Lstat(path); reserved[key] || !errors.Is(err, os.ErrNotExist) {
				row.Problem = "occupied"
				break
			}
		}
	}
	return rows, nil
}

// Recompute and compare EVERY row before changing the first one. A lost file
// or concurrent edit during the subsequent verified renames stops the batch;
// report the committed prefix rather than trying to overwrite it on rollback.
func (m *Manager) RenameBatch(rule RenameRule, preview []RenameRow) (RenameResult, error) {
	result := RenameResult{Renamed: []string{}}
	if len(preview) < 1 || len(preview) > 100 {
		return result, ErrRenameCount
	}
	ids := make([]string, len(preview))
	for i, row := range preview {
		ids[i] = row.ID
	}
	rows, err := m.PreviewRename(ids, rule)
	if err != nil {
		return result, err
	}
	for i, row := range rows {
		if row.Problem != "" || row != preview[i] {
			result.Failed, result.Problem = row.ID, row.Problem
			if row.Problem == "" {
				result.Problem = "changed"
			}
			return result, nil
		}
	}
	for _, row := range rows {
		if row.After == row.Before {
			continue
		}
		if err := m.renameAtRevision(row.ID, row.After, row.Revision, ""); err != nil {
			result.Failed = row.ID
			switch err {
			case nameTaken:
				result.Problem = "occupied"
			case unknownFile:
				result.Problem = "file"
			case errRenameStale, notFound, inTrash, running:
				result.Problem = "changed"
			default:
				result.Problem = "failed"
			}
			return result, nil
		}
		result.Renamed = append(result.Renamed, row.ID)
	}
	return result, nil
}
