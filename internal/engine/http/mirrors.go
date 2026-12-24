package httpengine

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"downplus/internal/engine"
	"downplus/internal/task"
)

// Only the coordinator owns ranges and checkpoints. A pool lives for one split;
// mirror URLs, validators and performance measurements never leave it.
type mirrorPool struct {
	mu      sync.Mutex
	client  *http.Client
	total   int64
	proof   task.Resource
	sites   []*mirrorSite // index zero is the original, already serving seed ranges
	started bool
}

type mirrorSite struct {
	address string
	meta    task.Resource
	active  int
	cost    float64 // measured seconds per logical block
	failed  bool
}

func (m *mirrorPool) count() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for i, site := range m.sites {
		if i > 0 && !site.failed {
			n++
		}
	}
	return n
}

// Use only digests already covered by commit/verify. A mirror cannot supply
// its own trust anchor, and Content-Digest on a 206 is not a file digest.
func mirrorProof(s *session) (task.Resource, bool) {
	proof := task.Resource{SHA256: s.t.ExpectedSHA256, SHA512: s.t.ExpectedSHA512}
	for _, r := range []task.Resource{s.remote, s.t.Checkpoint.Resource} {
		if different(proof.SHA256, r.SHA256) || different(proof.SHA512, r.SHA512) {
			return task.Resource{}, false
		}
		if proof.SHA256 == "" {
			proof.SHA256 = r.SHA256
		}
		if proof.SHA512 == "" {
			proof.SHA512 = r.SHA512
		}
	}
	valid := func(sum string, n int) bool {
		if sum == "" {
			return true
		}
		if len(sum) != n || strings.ToLower(sum) != sum {
			return false
		}
		_, err := hex.DecodeString(sum)
		return err == nil
	}
	return proof, (proof.SHA256 != "" || proof.SHA512 != "") && valid(proof.SHA256, 64) && valid(proof.SHA512, 128)
}

func mirrorOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host)
}

// Retain the task's transport (host budget, proxy, plugin grants and TLS) and
// redirect vetoes. Never send a signed URL as a Referer, even on a plain client.
func mirrorClient(base *http.Client, sameOrigin bool) *http.Client {
	c := *base
	c.Jar = nil
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		r.Header.Del("Referer")
		if len(via) == 0 || len(via) >= 10 || r.URL.User != nil || (r.URL.Scheme != "http" && r.URL.Scheme != "https") ||
			(via[len(via)-1].URL.Scheme == "https" && r.URL.Scheme != "https") || (sameOrigin && !mirrorOrigin(via[0].URL, r.URL)) {
			return http.ErrUseLastResponse
		}
		if !mirrorOrigin(via[0].URL, r.URL) {
			r.Header.Del("If-Range")
		}
		if base.CheckRedirect != nil {
			return base.CheckRedirect(r, via)
		}
		return nil
	}
	return &c
}

func (s *session) mirrorCandidates() []string {
	base, err := task.ParseURL(s.t.URL)
	if err != nil || task.Protocol(s.t.URL) != "http" || len(s.t.Mirrors) > 32 {
		return nil
	}
	seen := map[string]bool{base.String(): true}
	var list []string
	for _, raw := range s.t.Mirrors {
		u, err := task.ParseURL(raw)
		if err != nil || task.Protocol(raw) != "http" || seen[u.String()] ||
			((base.Scheme == "https" || s.t.HTTP3) && u.Scheme != "https") ||
			(s.t.SameOriginOnly && !mirrorOrigin(base, u)) {
			continue
		}
		seen[u.String()] = true
		list = append(list, u.String())
	}
	return list
}

// A fresh session is important: fetch normally inherits missing metadata and
// a known total. Here a missing validator or a '*' total must remain visible.
func (m *mirrorPool) open(ctx context.Context, s *session, site *mirrorSite, part interval) *response {
	t := s.t
	t.URL, t.Checkpoint.Resource = site.address, site.meta
	t.ExpectedSHA256, t.ExpectedSHA512 = m.proof.SHA256, m.proof.SHA512
	probe := session{ctx: ctx, client: m.client, t: t, limits: s.limits, total: -1, count: s.count, report: s.report}
	tag := ""
	if strong(site.meta.ETag) && site.meta.Source == fingerprint(site.address) {
		tag = site.meta.ETag
	}
	r, err := probe.fetch(&part, tag)
	if err != nil || r == nil {
		return nil
	}
	meta := probe.remote
	if r.complete || r.noRanges || probe.total != m.total || different(site.meta.Effective, meta.Effective) || different(site.meta.Modified, meta.Modified) {
		r.Close()
		return nil
	}
	// Cross-origin ETags are never compared. Each mirror needs either a
	// matching whole digest or its own strong validator pinned to sampled bytes.
	matchedDigest := meta.SHA256 != "" && meta.SHA256 == m.proof.SHA256 || meta.SHA512 != "" && meta.SHA512 == m.proof.SHA512
	boundTag := strong(meta.ETag) && (site.meta.Source == "" || tag == meta.ETag)
	if site.address != s.t.URL && !matchedDigest && !boundTag {
		r.Close()
		return nil
	}
	if site.meta.Source == "" {
		site.meta = meta // first probe only; immutable before publishing the pool
	}
	return r
}

// Compare a bounded prefix, middle and suffix before admitting any payload.
// The samples are deliberately not written and share both bandwidth buckets.
func (m *mirrorPool) probe(ctx context.Context, s *session, site *mirrorSite, samples [3][]byte) ([3][]byte, bool) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	start := time.Now()
	n := min(int64(4<<10), m.total/3)
	for i, pos := range []int64{0, (m.total - n) / 2, m.total - n} {
		q := interval{pos, pos + n}
		r := m.open(ctx, s, site, q)
		if r == nil {
			return samples, false
		}
		data := make([]byte, 0, n)
		err := transfer(ctx, r, q, false, func(_ int64, p []byte) error {
			data = append(data, p...)
			return nil
		})
		r.Close()
		if err != nil || samples[i] != nil && !bytes.Equal(data, samples[i]) {
			return samples, false
		}
		samples[i] = data
	}
	site.cost = time.Since(start).Seconds() / 3
	return samples, true
}

// Called only after a real 206 and resume authorization. Do not start payload
// workers until these bounded probes have closed their responses. Slow or
// unreachable candidates cannot stall a healthy primary indefinitely.
func (s *session) prepareMirrors(ctx context.Context) *mirrorPool {
	if len(s.t.Mirrors) == 0 || s.total < 3 || ctx.Err() != nil {
		return nil
	}
	// Reserve both seed responses before probing even the primary. On a live
	// split the size-adjusted ceiling may be lower than the user's maximum.
	ceiling := s.maxConnections()
	if ceiling == 0 {
		ceiling = task.DefaultMaxConnections
	}
	if s.segmented {
		ceiling = min(ceiling, s.workerCount())
	}
	if ceiling <= 2 {
		return nil
	}
	proof, ok := mirrorProof(s)
	if !ok {
		return nil
	}
	addresses := s.mirrorCandidates()
	if len(addresses) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	m := &mirrorPool{client: mirrorClient(s.client, s.t.SameOriginOnly), total: s.total, proof: proof}
	// The task reporter is serial, even when several proxy callbacks arrive
	// together. Never hold this lock across a fetch or a response read.
	var reporting sync.Mutex
	seed := &session{t: s.t, count: s.count, limits: s.limits, report: func(ev engine.Progress) error {
		reporting.Lock()
		defer reporting.Unlock()
		ev.Total = s.total
		return s.report(ev)
	}}
	primary := &mirrorSite{address: s.t.URL, meta: s.remote}
	baseline, ok := m.probe(ctx, seed, primary, [3][]byte{})
	if !ok {
		return nil
	}
	m.sites = append(m.sites, primary)
	verified := make([]*mirrorSite, len(addresses))
	slots := make(chan struct{}, min(4, ceiling-2))
	var wg sync.WaitGroup
	for i, address := range addresses {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			site := &mirrorSite{address: address}
			if _, ok := m.probe(ctx, seed, site, baseline); ok {
				verified[i] = site
			}
		})
	}
	wg.Wait()
	seen := map[string]bool{primary.meta.Effective: true}
	for _, site := range verified {
		if site != nil && !seen[site.meta.Effective] {
			seen[site.meta.Effective] = true
			m.sites = append(m.sites, site)
		}
	}
	if len(m.sites) == 1 {
		return nil
	}
	return m
}

// Give the first new job to the fastest verified mirror, since the primary
// already has the seeds. Prefer idle sites and break load ties by measured cost.
func (m *mirrorPool) reserve() *mirrorSite {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *mirrorSite
	for i, site := range m.sites {
		if site.failed || i == 0 && !m.started {
			continue
		}
		if best == nil || site.active < best.active || site.active == best.active && site.cost < best.cost {
			best = site
		}
	}
	if best != nil {
		best.active++
		m.started = true
	}
	return best
}

func (m *mirrorPool) release(site *mirrorSite, size int64, elapsed time.Duration, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	site.active--
	if !ok {
		site.failed = true
		return
	}
	cost := elapsed.Seconds() * float64(task.BlockSize) / float64(size)
	site.cost = (3*site.cost + cost) / 4
}

// Count header time and actual reads, not waits in the limiter or disk writer.
// A partial body cannot be replayed here: only the coordinator knows the next
// unwritten offset. Retire the site and leave transfer's length checks intact.
type mirrorBody struct {
	io.ReadCloser
	once    sync.Once
	left    int64
	elapsed time.Duration
	done    func(time.Duration, bool)
}

func (b *mirrorBody) Read(p []byte) (int, error) {
	start := time.Now()
	n, err := b.ReadCloser.Read(p)
	b.elapsed += time.Since(start)
	b.left -= int64(n)
	if err != nil {
		b.once.Do(func() { b.done(b.elapsed, err == io.EOF && b.left == 0) })
	}
	return n, err
}

func (b *mirrorBody) Close() error {
	b.once.Do(func() { b.done(0, false) })
	return b.ReadCloser.Close()
}

func (m *mirrorPool) request(ctx context.Context, child *session, part interval) (*response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m == nil || len(m.sites) < 2 || child.total != m.total || child.t.URL != m.sites[0].address ||
		part.start < 0 || part.start >= part.end || part.end > m.total {
		return child.request(&part)
	}
	proof, ok := mirrorProof(child)
	if !ok || proof != m.proof {
		return child.request(&part)
	}
	site := m.reserve()
	if site == nil {
		return child.request(&part)
	}
	start := time.Now()
	var r *response
	var err error
	if site == m.sites[0] {
		r, err = child.request(&part)
	} else {
		// The caller subsequently validates and merges child.remote. Leave it
		// pointing to the primary, including its own ETag and effective URL.
		r = m.open(ctx, child, site, part)
	}
	if r == nil {
		m.release(site, 0, 0, false)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return child.request(&part)
	}
	size := part.end - part.start
	r.ReadCloser = &mirrorBody{ReadCloser: r.ReadCloser, left: size, elapsed: time.Since(start), done: func(d time.Duration, ok bool) {
		m.release(site, size, d, ok)
	}}
	return r, nil
}
