package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"downplus/internal/aftercare"
	"downplus/internal/core"
	"downplus/internal/task"
)

// Steps always operate on the tracked download. Extract creates an additional
// directory, never an implicit new source for later file operations.
type WorkflowStep struct {
	Kind  string `json:"kind"`
	Value string `json:"value,omitempty"`
}

type Workflow struct {
	Name          string         `json:"name"`
	Enabled       bool           `json:"enabled"`
	Extensions    []string       `json:"extensions"`
	NotifyFailure bool           `json:"notifyFailure"`
	Steps         []WorkflowStep `json:"steps"`
}

type WorkflowRun struct {
	Name    string `json:"name"`
	File    string `json:"file"`
	Started int64  `json:"started"`
	Step    int    `json:"step"`
	Total   int    `json:"total"`
	Kind    string `json:"kind"`
	Status  string `json:"status"`
	Problem string `json:"problem,omitempty"`
}

type WorkflowView struct {
	Rules   []Workflow    `json:"rules"`
	Recent  []WorkflowRun `json:"recent"`
	Pending int           `json:"pending"`
}

type workflowState struct {
	ctx     context.Context
	path    string
	wake    chan struct{}
	enabled atomic.Bool
	mu      sync.Mutex
	rules   []Workflow
	seen    map[string]bool
	claimed map[string]bool
	pending []workflowJob
	active  *workflowJob
	recent  []WorkflowRun
}

type workflowJob struct {
	id, file string
	revision int64
	rule     Workflow
	ctx      context.Context
	cancel   context.CancelFunc
}

const maxWorkflowFile = 1 << 20

var workflowExtension = regexp.MustCompile(`^[a-z0-9][a-z0-9_+-]{0,19}(\.[a-z0-9][a-z0-9_+-]{0,19})?$`)
var errWorkflow = errors.New("工作流不可用，请检查本机配置")

func workflowBadRune(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }

func validateWorkflows(rules []Workflow) error {
	if rules == nil || len(rules) > 32 {
		return errors.New("最多保存 32 条工作流")
	}
	names := map[string]bool{}
	for _, r := range rules {
		key := strings.ToLower(r.Name)
		if r.Name == "" || names[key] || strings.TrimSpace(r.Name) != r.Name || utf8.RuneCountInString(r.Name) > 60 || strings.IndexFunc(r.Name, workflowBadRune) >= 0 {
			return errors.New("请使用不同的工作流名称，最多 60 个字符")
		}
		names[key] = true
		if len(r.Extensions) < 1 || len(r.Extensions) > 20 {
			return errors.New("请指定 1 至 20 个扩展名")
		}
		for _, ext := range r.Extensions {
			if !workflowExtension.MatchString(ext) {
				return errors.New("扩展名无效，请使用 zip、tar.gz 等格式")
			}
		}
		if len(r.Steps) < 1 || len(r.Steps) > 5 {
			return errors.New("请至少添加一个步骤")
		}
		used := map[string]bool{}
		for _, step := range r.Steps {
			if used[step.Kind] {
				return errors.New("每种步骤只能添加一次")
			}
			used[step.Kind] = true
			switch step.Kind {
			case "verify", "extract":
				if step.Value != "" {
					return errWorkflow
				}
				if step.Kind == "extract" {
					for _, ext := range r.Extensions {
						if !aftercare.Supported("file." + ext) {
							return errors.New("解压步骤仅支持 ZIP、7Z 和 RAR")
						}
					}
				}
			case "rename":
				// Keep the extension; a template cannot turn data into a program.
				template, ok := strings.CutSuffix(step.Value, "{ext}")
				literal := strings.NewReplacer("{name}", "", "{date}", "").Replace(template)
				if !ok || len(template) > 200 || !strings.Contains(template, "{name}") || strings.ContainsAny(literal, `{}<>:"/\|?*`) || strings.IndexFunc(literal, workflowBadRune) >= 0 {
					return errors.New("模板需含 {name}，以 {ext} 结尾，可加入 {date}")
				}
			case "move", "sync":
				if !localPath(step.Value) {
					return errors.New("请选择本机目录或已挂载的网络目录")
				}
			default:
				return errWorkflow
			}
		}
	}
	return nil
}

func loadWorkflows(path string) ([]Workflow, error) {
	data, err := readLocalFile(path, maxWorkflowFile)
	if errors.Is(err, os.ErrNotExist) {
		return []Workflow{}, nil
	}
	var rules []Workflow
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err != nil || dec.Decode(&rules) != nil || dec.Decode(new(any)) != io.EOF || validateWorkflows(rules) != nil {
		return nil, errWorkflow
	}
	return rules, nil
}

func writeWorkflows(path string, rules []Workflow) error {
	data, err := json.Marshal(rules)
	if err != nil || len(data) > maxWorkflowFile {
		return errWorkflow
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".workflows-*")
	if err != nil {
		return errWorkflow
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if errors.Join(err, f.Close()) != nil || os.Rename(f.Name(), path) != nil {
		return errors.New("无法保存工作流，请检查配置目录")
	}
	return nil
}

func (s *TaskService) startWorkflow(dir string) (func(), error) {
	if s.manager == nil || !filepath.IsAbs(dir) {
		return nil, errWorkflow
	}
	path := filepath.Join(dir, "workflows.json")
	rules, err := loadWorkflows(path)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &workflowState{ctx: ctx, path: path, wake: make(chan struct{}, 1), claimed: make(map[string]bool), recent: []WorkflowRun{}}
	w.install(rules, s.manager.List().Tasks)
	s.workflow = w
	if a := s.aftercare; a != nil {
		a.mu.Lock()
		a.workflow = w
		a.mu.Unlock()
	}
	done := make(chan struct{})
	go func() { defer close(done); s.runWorkflow(w) }()
	return sync.OnceFunc(func() {
		cancel()
		w.mu.Lock()
		w.enabled.Store(false)
		w.mu.Unlock()
		<-done
	}), nil
}

func (w *workflowState) install(rules []Workflow, tasks []task.Task) {
	// A successful edit is a new authorization boundary. Preserve unrelated
	// jobs, cancel changed plans and never replay already completed records.
	if w.active != nil && !slices.ContainsFunc(rules, func(r Workflow) bool { return reflect.DeepEqual(r, w.active.rule) }) {
		w.active.cancel()
	}
	for _, job := range w.pending {
		if !slices.ContainsFunc(rules, func(r Workflow) bool { return reflect.DeepEqual(r, job.rule) }) {
			job.cancel()
		}
	}
	w.rules = rules
	w.seen = completedIDs(tasks)
	w.enabled.Store(slices.ContainsFunc(rules, func(r Workflow) bool { return r.Enabled }))
}

func (w *workflowState) view() WorkflowView {
	rules := slices.Clone(w.rules)
	for i := range rules {
		rules[i].Steps = slices.Clone(rules[i].Steps)
		rules[i].Extensions = slices.Clone(rules[i].Extensions)
	}
	return WorkflowView{Rules: rules, Recent: slices.Clone(w.recent), Pending: len(w.pending)}
}

func (s *TaskService) GetWorkflows() (WorkflowView, error) {
	w := s.workflow
	if w == nil {
		return WorkflowView{}, errWorkflow
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.view(), nil
}

func (s *TaskService) SaveWorkflows(rules []Workflow) (WorkflowView, error) {
	w := s.workflow
	if w == nil {
		return WorkflowView{}, errWorkflow
	}
	if err := validateWorkflows(rules); err != nil {
		return WorkflowView{}, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ctx.Err() != nil {
		return WorkflowView{}, errWorkflow
	}
	if err := writeWorkflows(w.path, rules); err != nil {
		return WorkflowView{}, err
	}
	// A completion may still be waiting behind a long-running job. Claim it
	// under the old rules before resetting the baseline for newly enabled ones.
	wasEnabled := w.enabled.Swap(true)
	tasks := s.manager.List().Tasks
	if wasEnabled {
		w.collect(tasks)
	}
	w.install(rules, tasks)
	if len(w.pending) > 0 {
		w.signal()
	}
	return w.view(), nil
}

func (s *TaskService) workflowProgress(d core.Delta) {
	w := s.workflow
	if w == nil || !w.enabled.Load() {
		return
	}
	for _, t := range d.Tasks {
		if t.Status == task.Completed {
			w.signal()
			return
		}
	}
}

func (w *workflowState) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func matchWorkflow(r Workflow, t task.Task) bool {
	if !r.Enabled || t.Status != task.Completed || t.Trashed || t.BT != nil || task.Protocol(t.URL) == "bt" {
		return false
	}
	name := strings.ToLower(t.Name)
	for _, ext := range r.Extensions {
		if strings.HasSuffix(name, "."+ext) {
			return true
		}
	}
	return false
}

// Called under mu. Claim before I/O: even a failed move may have committed.
// Trashing, restoring or renaming the same record never starts another job.
func (w *workflowState) collect(tasks []task.Task) {
	if !w.enabled.Load() || w.ctx.Err() != nil {
		return
	}
	for _, t := range tasks {
		if t.Status != task.Completed || w.seen[t.ID] {
			continue
		}
		w.seen[t.ID] = true
		for _, r := range w.rules {
			if !matchWorkflow(r, t) {
				continue
			}
			ctx, cancel := context.WithCancel(w.ctx)
			w.pending = append(w.pending, workflowJob{t.ID, t.Name, t.Revision, r, ctx, cancel})
			w.claimed[t.ID] = true
			break
		}
	}
}
