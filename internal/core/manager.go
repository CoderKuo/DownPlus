package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"downplus/internal/engine"
	"downplus/internal/limiter"
	"downplus/internal/storage"
	"downplus/internal/task"
)

const maxTransfers = 5
const maxRetries = 5

var notFound = errors.New("找不到该任务")
var running = errors.New("请先暂停任务并等待写入完成")
var closing = errors.New("程序正在退出")
var databaseError = errors.New("无法保存检查点，已保留临时文件")

type Snapshot struct {
	Sequence         int64       `json:"sequence"`
	Tasks            []task.Task `json:"tasks"`
	Directory        string      `json:"directory"`
	GlobalSpeedLimit int64       `json:"globalSpeedLimit"`
	Concurrency      int         `json:"concurrency"`
	Queue            []string    `json:"queue"`
}

type Delta struct {
	Sequence         int64       `json:"sequence"`
	Tasks            []task.Task `json:"tasks"`
	Removed          []string    `json:"removed"`
	Directory        string      `json:"directory"`
	GlobalSpeedLimit int64       `json:"globalSpeedLimit"`
	Concurrency      int         `json:"concurrency"`
	Queue            []string    `json:"queue"`
}

type entry struct {
	task                 task.Task // only confirmed bytes and block hashes may be saved
	live                 *engine.Progress
	control              *engine.TransferControl
	lastTransfer         engine.TransferStats
	limit                *limiter.Bucket // allocated only while a worker owns this entry
	cancel               context.CancelFunc
	timer                *time.Timer
	retries              int
	full, allow          bool
	cancelled, refreshed bool
	finishSeeding        bool
	mirror               int
	fileOp               bool
}

func (e *entry) view() task.Task {
	t := cloneTask(e.task)
	if e.live != nil {
		t.Downloaded = e.live.Downloaded
		t.Total = e.live.Total
		if t.Status == task.Seeding || t.Status == task.Downloading {
			t.UploadSpeed = e.live.UploadSpeed
		}
		if t.Status == task.Downloading {
			t.Speed = e.live.Speed
			t.Connections = e.live.Connections
		}
	}
	return t
}

func active(status task.Status) bool {
	switch status {
	case task.Queued, task.Connecting, task.Verifying, task.Downloading, task.Pausing, task.RetryWait,
		task.Scheduled, task.Processing, task.Seeding:
		return true
	}
	return false
}

type Manager struct {
	mu               sync.Mutex
	wg               sync.WaitGroup
	store            *storage.Store
	engine           engine.Engine
	directory        string
	items            map[string]*entry
	queue            []string
	working          int
	concurrency      int
	refresh          func(context.Context, task.Task) (string, error)
	seq              int64
	dirty            map[string]bool
	globalLimit      *limiter.Bucket
	globalSpeedLimit int64
	scheduledLimit   int64
	scheduledActive  bool
	settingsDirty    bool
	wake             chan struct{}
	stop             chan struct{}
	closed           bool
}

// New takes ownership of the store. Interrupted work is offered for explicit
// resumption, preserving the user's decision to pause across process restarts.
func New(db *storage.Store, downloader engine.Engine, directory string, emit func(Delta)) (*Manager, error) {
	records, err := db.Load()
	if err != nil {
		return nil, err
	}
	bps, err := db.GlobalSpeedLimit()
	if err != nil {
		return nil, err
	}
	concurrency, savedDir, err := db.SchedulerSettings()
	if err != nil {
		return nil, err
	}
	if concurrency < 1 || concurrency > maxConcurrency {
		concurrency = maxTransfers
	}
	if filepath.IsAbs(savedDir) {
		directory = filepath.Clean(savedDir)
	}
	m := &Manager{
		store: db, engine: downloader, directory: directory, concurrency: concurrency,
		items: map[string]*entry{}, dirty: map[string]bool{}, wake: make(chan struct{}, 1), stop: make(chan struct{}),
		globalSpeedLimit: bps, globalLimit: limiter.New(bps),
	}
	for _, t := range records {
		planned := t.Status == task.Scheduled && !t.Trashed && t.StartAt > 0
		if active(t.Status) && !planned {
			t.Checkpoint.Interrupted = true
			t.Status = task.Paused
			t.Revision++
			t.StartAt = 0
			t.Error = ""
			t.Issue = ""
			if err := db.SaveWithEvent(t, "已保留中断任务，等待继续"); err != nil {
				return nil, err
			}
		}
		m.items[t.ID] = &entry{task: t}
	}
	// Do not start timers until recovery has successfully committed for all rows.
	m.mu.Lock()
	m.wg.Add(1)
	go m.events(emit)
	for _, e := range m.items {
		if e.task.Status == task.Scheduled {
			m.arm(e)
		}
	}
	m.mu.Unlock()
	return m, nil
}

func (m *Manager) List() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := Snapshot{Sequence: m.seq, Directory: m.directory, GlobalSpeedLimit: m.effectiveLimit(),
		Concurrency: m.concurrency, Queue: append([]string{}, m.queue...), Tasks: make([]task.Task, 0, len(m.items))}
	for _, e := range m.items {
		out.Tasks = append(out.Tasks, e.view())
	}
	return out
}
func (m *Manager) Get(id string) (task.Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.items[id]; e != nil {
		return e.view(), nil
	}
	return task.Task{}, notFound
}

func (m *Manager) changed(id string, immediate bool) {
	m.dirty[id] = true
	if immediate {
		m.wakeEvents()
	}
}

func (m *Manager) wakeEvents() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) events(emit func(Delta)) {
	defer m.wg.Done()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
		case <-m.wake:
		}
		m.mu.Lock()
		if m.closed || len(m.dirty) == 0 && !m.settingsDirty {
			m.mu.Unlock()
			continue
		}
		m.seq++
		d := Delta{Sequence: m.seq, GlobalSpeedLimit: m.effectiveLimit(), Directory: m.directory,
			Concurrency: m.concurrency, Queue: append([]string{}, m.queue...), Tasks: []task.Task{}, Removed: []string{}}
		m.settingsDirty = false
		for id := range m.dirty {
			if e := m.items[id]; e != nil {
				d.Tasks = append(d.Tasks, e.view())
			} else {
				d.Removed = append(d.Removed, id)
			}
		}
		clear(m.dirty)
		m.mu.Unlock()
		if emit != nil {
			emit(d)
		}
	}
}

func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	close(m.stop)
	for _, e := range m.items {
		if e.cancel != nil {
			e.cancel()
		}
		if e.timer != nil {
			e.timer.Stop()
		}
	}
	m.mu.Unlock()
	m.wg.Wait()
	return m.store.Close()
}

func (m *Manager) Create(in task.Input) error {
	return m.create([]task.Input{in}, false)
}

func (m *Manager) CreateBatch(inputs []task.Input) error {
	if len(inputs) == 0 || len(inputs) > 100 {
		return errors.New("每批请输入 1 到 100 个链接")
	}
	return m.create(inputs, true)
}

func (m *Manager) create(inputs []task.Input, batch bool) error {
	itemError := func(i int, err error) error {
		if batch {
			return fmt.Errorf("第 %d 项：%w", i+1, err)
		}
		return err
	}
	m.mu.Lock()
	directory := m.directory
	closed := m.closed
	m.mu.Unlock()
	if closed {
		return closing
	}
	tasks := make([]task.Task, len(inputs))
	seen := make(map[string]int, len(inputs))
	for i, in := range inputs {
		if in.Directory == "" {
			in.Directory = directory
		}
		t, err := task.New(cloneInput(in))
		if err != nil {
			return itemError(i, err)
		}
		if batch {
			key := batchURLKey(t.URL)
			if first, ok := seen[key]; ok {
				return fmt.Errorf("第 %d 项与第 %d 项链接重复", i+1, first+1)
			}
			seen[key] = i
		}
		switch {
		case t.StartPaused:
			t.Status, t.StartAt = task.Paused, 0
		case t.StartAt > time.Now().UnixMilli():
			t.Status = task.Scheduled
		default:
			t.StartAt = 0
		}
		tasks[i] = t
	}
	checked := make(map[string]bool)
	for i, t := range tasks {
		if checked[t.Directory] {
			continue
		}
		if t.Directory == directory {
			if err := os.MkdirAll(t.Directory, 0700); err != nil {
				return itemError(i, errors.New("无法创建默认下载目录"))
			}
		}
		if st, err := os.Stat(t.Directory); err != nil || !st.IsDir() {
			return itemError(i, errors.New("请选择有效的下载目录"))
		}
		checked[t.Directory] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return closing
	}
	reserved := make(map[string]bool, len(m.items)+len(tasks))
	for _, item := range m.items {
		reserved[strings.ToLower(item.task.Path())] = true
		reserved[strings.ToLower(item.task.Partial())] = true
	}
	nextSuffix := make(map[string]int)
	for i := range tasks {
		if err := reserveName(&tasks[i], reserved, nextSuffix); err != nil {
			return itemError(i, err)
		}
	}
	if err := m.store.InsertBatch(tasks); err != nil {
		return databaseError
	}
	for _, t := range tasks {
		e := &entry{task: t}
		m.items[t.ID] = e
		m.changed(t.ID, true)
		m.arm(e)
	}
	m.schedule()
	return nil
}

// Compare validated, fragment-free URLs without rewriting signed paths or queries.
func batchURLKey(raw string) string {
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

func reserveName(t *task.Task, reserved map[string]bool, nextSuffix map[string]int) error {
	ext := filepath.Ext(t.Name)
	stem := strings.TrimSuffix(t.Name, ext)
	original := strings.ToLower(t.Path())
	for n := nextSuffix[original]; n <= 10000; n++ {
		if n > 0 {
			t.Name = fmt.Sprintf("%s (%d)%s", stem, n, ext)
		}
		key := strings.ToLower(t.Path())
		if reserved[key] {
			continue
		}
		_, err := os.Lstat(t.Path())
		reserved[key] = true
		if errors.Is(err, os.ErrNotExist) {
			nextSuffix[original] = n + 1
			reserved[strings.ToLower(t.Partial())] = true
			return nil
		}
		if err != nil {
			break
		}
	}
	return errors.New("无法分配文件名，请另选目录或文件名")
}

// persist is called under the manager lock. In-memory state follows SQLite,
// never the reverse; an unsuccessful transaction cannot advance the checkpoint.
func (m *Manager) persist(e *entry, t task.Task, blocks ...task.Block) error {
	t.Revision = e.task.Revision + 1
	if err := m.store.SaveWithEvent(t, eventLabel(e.task, t), blocks...); err != nil {
		slog.Error("保存任务状态失败", "id", t.ID)
		return databaseError
	}
	changed := t.Status != e.task.Status
	e.task = t
	// A speed edit or checkpoint must not reset the current transfer sample.
	if changed {
		e.live = nil
	}
	m.changed(t.ID, changed || !active(t.Status))
	return nil
}
func (m *Manager) failedSave(e *entry) {
	e.live = nil
	e.task.Revision++
	e.task.Status = task.Failed
	e.task.Issue = "io"
	e.task.Error = databaseError.Error()
	m.changed(e.task.ID, true)
}

func (m *Manager) Pause(id string) error  { return m.requestStop(id, false) }
func (m *Manager) Cancel(id string) error { return m.requestStop(id, true) }

// FinishSeeding is not a pause. The BT engine enters Seeding only after
// successful publication, and must still flush its last upload counters.
func (m *Manager) FinishSeeding(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.editable(id)
	if err != nil {
		return err
	}
	t := e.task
	if t.Status != task.Seeding || task.Protocol(t.URL) != "bt" || !t.Seed || e.cancel == nil || !t.Checkpoint.Sealed || t.Total < 0 || t.Downloaded != t.Total {
		return errors.New("只能结束已发布文件的做种任务")
	}
	t.Status = task.Pausing
	t.Seed = false
	if err = m.persist(e, t); err != nil {
		return err
	}
	e.finishSeeding = true
	e.cancel()
	return nil
}
func (m *Manager) requestStop(id string, cancel bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.editable(id)
	if err != nil {
		return err
	}
	t := e.task
	if t.Status == task.Completed || t.Status == task.Cancelled || !cancel && !active(t.Status) {
		return nil
	}
	if t.Status == task.Pausing {
		e.cancelled = e.cancelled || cancel
		return nil
	}
	t.Status = task.Paused
	t.Error, t.Issue, t.StartAt = "", "", 0
	if e.cancel != nil {
		t.Status = task.Pausing
	} else if cancel {
		t.Status = task.Cancelled
	}
	if err := m.persist(e, t); err != nil {
		return err
	}
	m.unqueue(id)
	e.stopTimer()
	e.cancelled = cancel
	if e.cancel != nil {
		e.cancel()
	}
	return nil
}

func (m *Manager) Resume(id string) error    { return m.enqueue(id, false, false, nil) }
func (m *Manager) Recheck(id string) error   { return m.enqueue(id, true, false, nil) }
func (m *Manager) TryResume(id string) error { return m.enqueue(id, false, true, nil) }
func (m *Manager) UpdateURL(id, raw string) error {
	return m.enqueue(id, false, false, func(t *task.Task) error {
		address, err := newAddress(*t, raw)
		if err != nil {
			return err
		}
		t.URL = address
		return nil
	})
}
func (m *Manager) Relocate(id, path string) error {
	return m.enqueue(id, true, false, func(t *task.Task) error {
		if task.Protocol(t.URL) != "http" {
			return errors.New("仅支持重新定位 HTTP 文件")
		}
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || !filepath.IsAbs(path) || filepath.Base(path) != filepath.Base(t.Partial()) {
			return errors.New("请选择该任务原来的 .downplus 临时文件（请保留原文件名）")
		}
		t.Checkpoint.PartialPath = filepath.Clean(path)
		t.Checkpoint.ModTime = 0
		return nil
	})
}
func (m *Manager) enqueue(id string, full, allow bool, edit func(*task.Task) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.editable(id)
	if err != nil {
		return err
	}
	t := e.task
	if active(t.Status) && t.Status != task.Scheduled || t.Status == task.Completed {
		if edit == nil && !full && !allow {
			return nil
		}
		return running
	}
	if allow && (t.Status != task.NeedsAction || t.Issue != "uncertain" || t.Policy == task.Strict || t.Checkpoint.Conflict) {
		return errors.New("不能跳过已确认的冲突或范围错误")
	}
	if edit != nil {
		if err := edit(&t); err != nil {
			return err
		}
	}
	t.Status = task.Queued
	t.StartAt, t.StartPaused = 0, false
	t.Retry = nil
	t.Route = ""
	t.Error = ""
	t.Issue = ""
	if err := m.persist(e, t); err != nil {
		return err
	}
	e.resetAttempt()
	e.full = full
	e.allow = allow
	m.queueTask(t)
	m.schedule()
	return nil
}

func (m *Manager) SetGlobalSpeedLimit(bps int64) error {
	if !task.ValidSpeedLimit(bps) {
		return task.ErrInvalidSpeedLimit
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return closing
	}
	if bps == m.globalSpeedLimit {
		return nil
	}
	if err := m.store.SetGlobalSpeedLimit(bps); err != nil {
		return errors.New("无法保存全局限速设置")
	}
	m.globalSpeedLimit = bps
	m.globalLimit.Set(m.effectiveLimit())
	m.settingsDirty = true
	m.wakeEvents()
	return nil
}

func (m *Manager) SetSpeedLimit(id string, bps int64) error {
	if !task.ValidSpeedLimit(bps) {
		return task.ErrInvalidSpeedLimit
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.editable(id)
	if err != nil {
		return err
	}
	t := e.task // never persist the live, not-yet-synced bytes from view()
	if bps == t.SpeedLimit {
		return nil
	}
	t.SpeedLimit = bps
	if err := m.persist(e, t); err != nil {
		return err
	}
	if e.limit != nil {
		e.limit.Set(bps)
	}
	m.wakeEvents()
	return nil
}

func (m *Manager) SetPolicy(id string, p task.Policy) error {
	if !p.Valid() {
		return errors.New("无效的续传模式")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.editable(id)
	if err != nil {
		return err
	}
	t := e.task
	if active(t.Status) || t.Status == task.Completed {
		return running
	}
	t.Policy = p
	return m.persist(e, t)
}
func (m *Manager) Restart(id string) error {
	t, err := m.Get(id)
	if err != nil {
		return err
	}
	if active(t.Status) {
		return running
	}
	if t.Trashed {
		return inTrash
	}
	t.StartPaused, t.StartAt = false, 0
	return m.Create(t.Input)
}
func (m *Manager) Remove(id string) error {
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
	return m.removeLocked(id)
}

func (m *Manager) removeLocked(id string) error {
	if err := m.store.Remove(id); err != nil {
		return databaseError
	}
	delete(m.items, id)
	m.changed(id, true)
	return nil
}
