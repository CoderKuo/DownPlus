package sources

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"downplus/internal/task"
)

const (
	maxFeeds      = 64
	maxFeedBytes  = 1 << 20
	maxSeen       = 8192
	maxEntries    = 1000
	maxDeliveries = 50
)

var (
	errStorage     = errors.New("无法读取或保存订阅，请检查应用数据目录")
	errMissing     = errors.New("订阅不存在")
	errBusy        = errors.New("订阅正在检查中")
	errDelivery    = errors.New("订阅任务创建失败，将在下次检查时重试")
	errInterrupted = errors.New("上次任务交付中断，已跳过状态不明的条目，请核对任务列表")
	errLinks       = errors.New("部分订阅条目没有有效的同源公开 HTTP(S) 文件链接")
)

type Subscription struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	Title     string `json:"title"`
	LastCheck int64  `json:"lastCheck"` // Unix milliseconds; zero before first poll
	Error     string `json:"error"`
}

// Only fingerprints of previously delivered GUIDs and URLs are stored. A feed
// reaching its capacity stops creating jobs rather than replaying old entries.
type feedState struct {
	Subscription
	Seen    map[string]bool `json:"seen"`
	Pending bool            `json:"pending,omitempty"`
	cancel  context.CancelFunc
}

// Re-open through the trusted data directory on each commit so a replaced
// subscription subdirectory cannot redirect checkpoint writes outside it.
func (m *Manager) openFeeds() (*os.Root, error) {
	data, err := os.OpenRoot(filepath.Dir(m.dir))
	if err != nil {
		return nil, errStorage
	}
	defer data.Close()
	name := filepath.Base(m.dir)
	if st, err := data.Lstat(name); err != nil || !st.IsDir() {
		return nil, errStorage
	}
	return data.OpenRoot(name)
}

func (m *Manager) load() error {
	root, err := m.openFeeds()
	if err != nil {
		return errStorage
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return errStorage
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if len(m.feeds) >= maxFeeds || !entry.Type().IsRegular() {
			return errStorage
		}
		file, err := root.Open(entry.Name())
		if err != nil {
			return errStorage
		}
		b, err := io.ReadAll(io.LimitReader(file, maxFeedBytes+1))
		file.Close()
		var state feedState
		if err != nil || len(b) > maxFeedBytes || json.Unmarshal(b, &state) != nil || state.Seen == nil || len(state.Seen) > maxSeen {
			return errStorage
		}
		u, err := publicURL(state.URL)
		if err != nil || u.String() != state.URL || state.ID != fingerprint(state.URL) || entry.Name() != state.ID+".json" ||
			len(state.Title) > 1024 || len(state.Error) > 512 || state.LastCheck < 0 {
			return errStorage
		}
		for key, value := range state.Seen {
			if _, err := hex.DecodeString(key); err != nil || len(key) != 64 || !value {
				return errStorage
			}
		}
		if state.Pending {
			// The task DB and this checkpoint are separate commits. A crash
			// between them has an unknown outcome. Never auto-submit it twice.
			state.Pending = false
			state.Error = errInterrupted.Error()
			state.LastCheck = time.Now().UnixMilli()
			if err := m.save(&state); err != nil {
				return err
			}
		}
		m.feeds[state.ID] = &state
	}
	return nil
}

// One independent, atomically replaced checkpoint per feed. Never truncate
// the previous record, even if a short write or disk-full error occurs.
func (m *Manager) save(s *feedState) error {
	b, err := json.Marshal(s)
	if err != nil || len(b) > maxFeedBytes {
		return errStorage
	}
	root, err := m.openFeeds()
	if err != nil {
		return errStorage
	}
	defer root.Close()
	tmp := "." + rand.Text() + ".tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errStorage
	}
	defer root.Remove(tmp)
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if f.Close() != nil || err != nil || root.Rename(tmp, s.ID+".json") != nil {
		return errStorage
	}
	return nil
}

func (m *Manager) List() []Subscription {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Subscription, 0, len(m.feeds))
	for _, state := range m.feeds {
		out = append(out, state.Subscription)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].URL < out[j].URL })
	return out
}

func (m *Manager) Subscribe(raw string) error {
	u, err := publicURL(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	id := fingerprint(u.String())
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.feeds[id] != nil {
		return errors.New("已订阅该地址")
	}
	if len(m.feeds) >= maxFeeds {
		return errors.New("订阅数量已达上限")
	}
	s := &feedState{Subscription: Subscription{ID: id, URL: u.String(), Title: u.Host}, Seen: make(map[string]bool)}
	if err := m.save(s); err != nil {
		return err
	}
	m.feeds[id] = s
	select {
	case m.wake <- struct{}{}:
	default:
	}
	return nil
}

func (m *Manager) Unsubscribe(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.feeds[id]
	if s == nil {
		return errMissing
	}
	root, err := m.openFeeds()
	if err != nil {
		return errStorage
	}
	defer root.Close()
	if err := root.Remove(s.ID + ".json"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errStorage
	}
	if s.cancel != nil {
		s.cancel()
	}
	delete(m.feeds, id)
	return nil
}

// Run can be stopped by cancelling ctx; its two feed workers are joined
// before it returns. A manual poll and a scheduled poll never overlap by ID.
func (m *Manager) Run(ctx context.Context) {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return
	}
	m.running = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.running = false
		m.mu.Unlock()
	}()
	ticker := time.NewTicker(min(m.interval, time.Minute))
	defer ticker.Stop()
	for ctx.Err() == nil {
		jobs := make(chan string, maxFeeds)
		for _, s := range m.List() {
			if s.LastCheck == 0 || time.Since(time.UnixMilli(s.LastCheck)) >= m.interval {
				jobs <- s.ID
			}
		}
		close(jobs)
		var workers sync.WaitGroup
		for range min(2, len(jobs)) {
			workers.Go(func() {
				for id := range jobs {
					if ctx.Err() != nil {
						return
					}
					_ = m.Poll(ctx, id) // poll errors are exposed by List
				}
			})
		}
		workers.Wait()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-m.wake:
		}
	}
}

type feedDocument struct {
	XMLName xml.Name
	Channel *struct {
		Title string     `xml:"title"`
		Items []feedItem `xml:"item"`
	} `xml:"channel"`
	Title   string     `xml:"title"`
	Entries []feedItem `xml:"entry"`
	Items   []feedItem `xml:"item"` // RSS 1.0 RDF
}

type feedItem struct {
	GUID       string `xml:"guid"`
	ID         string `xml:"id"`
	Enclosures []struct {
		URL string `xml:"url,attr"`
	} `xml:"enclosure"`
	Links []struct {
		Rel  string `xml:"rel,attr"`
		Href string `xml:"href,attr"`
		Text string `xml:",chardata"`
	} `xml:"link"`
}

func (d feedDocument) parse() (string, []feedItem, error) {
	var title string
	var items []feedItem
	switch {
	case d.XMLName.Local == "rss" && d.Channel != nil:
		title, items = d.Channel.Title, d.Channel.Items
	case d.XMLName.Local == "RDF" && d.Channel != nil:
		title, items = d.Channel.Title, d.Items
	case d.XMLName.Local == "feed" && (d.XMLName.Space == "" || d.XMLName.Space == "http://www.w3.org/2005/Atom"):
		title, items = d.Title, d.Entries
	default:
		return "", nil, errData
	}
	if len(items) > maxEntries {
		return "", nil, errSize
	}
	title = strings.Join(strings.Fields(title), " ")
	if len(title) > 256 || !validText(title) || strings.ContainsAny(title, "<>?=") || strings.Contains(title, "://") {
		title = ""
	}
	return title, items, nil
}

func (item feedItem) link(base *url.URL) string {
	var enclosures, links []string
	for _, e := range item.Enclosures {
		enclosures = append(enclosures, e.URL)
	}
	for _, link := range item.Links {
		raw := link.Href
		if raw == "" {
			raw = link.Text
		}
		switch strings.ToLower(link.Rel) {
		case "enclosure":
			enclosures = append(enclosures, raw)
		case "", "alternate":
			links = append(links, raw)
		}
	}
	if len(enclosures) != 0 {
		links = enclosures
	}
	for _, raw := range links {
		u, err := publicReference(base, raw)
		if err == nil && origin(u) == origin(base) && u.String() != base.String() && task.Protocol(u.String()) == "http" {
			return u.String()
		}
	}
	return ""
}

func (m *Manager) Poll(parent context.Context, id string) (result error) {
	if err := parent.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	s := m.feeds[id]
	if s == nil {
		m.mu.Unlock()
		return errMissing
	}
	if s.cancel != nil {
		m.mu.Unlock()
		return errBusy
	}
	ctx, cancel := context.WithTimeout(parent, metadataTimeout)
	s.cancel = cancel
	m.mu.Unlock()
	defer cancel()
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		s.cancel = nil
		if m.feeds[id] != s || parent.Err() != nil {
			return
		}
		s.LastCheck = time.Now().UnixMilli()
		s.Error = ""
		if result != nil {
			s.Error = result.Error()
		}
		if m.save(s) != nil {
			s.Error = errStorage.Error()
			result = errStorage
		}
	}()

	if err := m.acquire(ctx); err != nil {
		return err
	}
	u, _ := publicURL(s.URL) // validated before registration and on load
	var doc feedDocument
	err := m.getXML(ctx, u, &doc)
	m.release()
	if err != nil {
		return err
	}
	title, items, err := doc.parse()
	if err != nil {
		return err
	}
	if title != "" {
		m.mu.Lock()
		s.Title = title
		m.mu.Unlock()
	}
	var skipped bool
	delivered := 0
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		link := item.link(u)
		if link == "" {
			skipped = true
			continue
		}
		urlKey := fingerprint("url:" + link)
		idKey := urlKey
		guid := strings.TrimSpace(item.GUID)
		if guid == "" {
			guid = strings.TrimSpace(item.ID)
		}
		if guid != "" {
			idKey = fingerprint("id:" + guid)
		}
		// Only the current poll writes this feed's Seen map. Do not run the
		// callback under m.mu: the task manager may publish events or query List.
		if s.Seen[urlKey] || s.Seen[idKey] {
			continue
		}
		if len(s.Seen)+2 > maxSeen {
			return errors.New("订阅历史已满，已暂停交付以防重复下载")
		}
		if delivered == maxDeliveries {
			return errors.New("本轮已创建 50 个任务，其余条目将在下次检查时处理")
		}
		if err := m.deliver(ctx, s, link, urlKey, idKey); err != nil {
			return err
		}
		delivered++
	}
	if skipped {
		return errLinks
	}
	return ctx.Err()
}

// Persist an in-flight marker before entering the external task manager. A
// normal callback failure rolls back both fingerprints. On an abrupt stop,
// load reports the ambiguous handoff instead of duplicating a download.
func (m *Manager) deliver(ctx context.Context, s *feedState, link, urlKey, idKey string) error {
	if m.create == nil {
		return errDelivery
	}
	m.mu.Lock()
	if m.feeds[s.ID] != s || ctx.Err() != nil {
		m.mu.Unlock()
		return context.Canceled
	}
	rollback := func() {
		delete(s.Seen, urlKey)
		delete(s.Seen, idKey)
		s.Pending = false
	}
	s.Seen[urlKey], s.Seen[idKey], s.Pending = true, true, true
	if err := m.save(s); err != nil {
		rollback()
		m.mu.Unlock()
		return err
	}
	m.mu.Unlock()
	result := ctx.Err()
	if result == nil && m.create(task.Input{URL: link, SameOriginOnly: true}) != nil {
		result = errDelivery
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.feeds[s.ID] != s {
		return context.Canceled
	}
	s.Pending = false
	if result != nil {
		rollback()
	}
	if err := m.save(s); err != nil {
		return err
	}
	return result
}
