package control

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"downplus/internal/control/protocol"
	"downplus/internal/task"
)

const (
	maxLinkChecks = 100
	checkTimeout  = 8 * time.Second
)

type LinkCheckInput struct {
	URL string `json:"url"`
}
type LinkCheckResult struct {
	Status string `json:"status"`
	Size   *int64 `json:"size,omitempty"`
}

// LinkChecker only issues bounded HEAD requests. The production client must be
// DownloadClient; an injected client is available for deterministic tests.
type LinkChecker struct {
	client        *http.Client
	limit         chan struct{}
	allowLoopback bool
}

func NewLinkChecker(client *http.Client) *LinkChecker {
	if client == nil {
		client = DownloadClient()
	}
	return &LinkChecker{client: client, limit: make(chan struct{}, 6)}
}

// NewLoopbackTestLinkChecker is deliberately separate from production wiring.
func NewLoopbackTestLinkChecker(client *http.Client) *LinkChecker {
	if client == nil {
		client = http.DefaultClient
	}
	return &LinkChecker{client: client, limit: make(chan struct{}, 6), allowLoopback: true}
}

func (c *LinkChecker) Check(ctx context.Context, inputs []LinkCheckInput) ([]LinkCheckResult, error) {
	if len(inputs) == 0 || len(inputs) > maxLinkChecks {
		return nil, errors.New("每次检查 1 到 100 个链接")
	}
	results := make([]LinkCheckResult, len(inputs))
	var wg sync.WaitGroup
	for i, in := range inputs {
		wg.Add(1)
		go func(i int, raw string) {
			defer wg.Done()
			select {
			case c.limit <- struct{}{}:
				defer func() { <-c.limit }()
			case <-ctx.Done():
				results[i] = LinkCheckResult{Status: "unknown"}
				return
			}
			results[i] = c.checkOne(ctx, raw)
		}(i, in.URL)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return results, err
	}
	return results, nil
}

func loopbackTarget(u *url.URL) bool {
	if u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return false
	}
	host := strings.Trim(u.Hostname(), "[]")
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func (c *LinkChecker) checkOne(parent context.Context, raw string) LinkCheckResult {
	result := LinkCheckResult{Status: "unknown"}
	u, err := task.ParseURL(raw)
	if err != nil || len(raw) > protocol.MaxURL || !(allowedTarget(u) || c.allowLoopback && loopbackTarget(u)) {
		return result
	}
	ctx, cancel := context.WithTimeout(parent, checkTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u.String(), nil)
	if err != nil {
		return result
	}
	req.Header.Set("User-Agent", "DownPlus-LinkCheck/1")
	resp, err := c.client.Do(req)
	if err != nil {
		if parent.Err() != nil {
			result.Status = "unknown"
		} else {
			result.Status = "unknown"
		}
		return result
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 {
		size := resp.ContentLength
		result.Size = &size
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		result.Status = "available"
	} else if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusForbidden {
		result.Status = "unavailable"
	}
	return result
}

// IsPublicFileURL is exported for the desktop bridge's explicit user-triggered checks.
func IsPublicFileURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= protocol.MaxURL && allowedTarget(u)
}
