package httpengine

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"downplus/internal/engine"
	"downplus/internal/limiter"
	"downplus/internal/task"
)

// Byte intervals are half-open internally. Only the HTTP adapter uses inclusive ends.
type interval struct{ start, end int64 } // end == -1 is open-ended
func (i interval) header() string {
	if i.end < 0 {
		return fmt.Sprintf("bytes=%d-", i.start)
	}
	return fmt.Sprintf("bytes=%d-%d", i.start, i.end-1)
}

var contentRange = regexp.MustCompile(`(?i)^bytes ([0-9]+)-([0-9]+)/(\*|[0-9]+)$`)
var unsatisfied = regexp.MustCompile(`(?i)^bytes \*/([0-9]+)$`)

func badRange() error {
	return engine.ProblemFor("range", "服务器返回的字节范围无效，已保留原有进度")
}
func conflict(reason string) error {
	return engine.ProblemFor("conflict", reason+"，已停止拼接并保留已有数据")
}
func network() error { return engine.ProblemFor("network", "连接中断或服务器暂时不可用") }

// Never forward url.Error.Error() to the UI or task DB. It can include signed URLs.
func requestFailure(err error) error {
	var dns *net.DNSError
	var op *net.OpError
	var cert *tls.CertificateVerificationError
	var timeout net.Error
	switch {
	case errors.Is(err, errProxyConfig), errors.Is(err, errProxyAuth):
		if errors.Is(err, errProxyAuth) {
			return engine.ProblemFor("proxy", errProxyAuth.Error())
		}
		return engine.ProblemFor("proxy", errProxyConfig.Error())
	case errors.As(err, &cert):
		return engine.ProblemFor("certificate", "TLS 证书验证失败，请检查系统时间及证书信任设置")
	case errors.As(err, &dns):
		return engine.ProblemFor("network", "DNS 域名解析失败，请检查网络和 DNS 设置")
	case errors.As(err, &op) && op.Op == "proxyconnect":
		return engine.ProblemFor("network", "无法连接代理服务器，请检查代理是否正在运行")
	case errors.As(err, &timeout) && timeout.Timeout():
		if op != nil && op.Op == "dial" {
			return engine.ProblemFor("network", "连接超时，请检查网络或代理设置")
		}
		if strings.Contains(err.Error(), "TLS handshake timeout") {
			return engine.ProblemFor("network", "TLS 握手超时")
		}
		return engine.ProblemFor("network", "等待服务器响应超时")
	case op != nil && op.Op == "dial":
		return engine.ProblemFor("network", "无法建立网络连接，请检查网络或代理设置")
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return engine.ProblemFor("network", "服务器提前关闭了连接")
	default:
		return network()
	}
}
func disk() error {
	return engine.ProblemFor("io", "临时文件读写失败，请检查目录权限和磁盘空间")
}

func parseRange(h string, want interval, length int64) (end, total int64, err error) {
	m := contentRange.FindStringSubmatch(h)
	if m == nil {
		return 0, 0, badRange()
	}
	first, e1 := strconv.ParseInt(m[1], 10, 64)
	last, e2 := strconv.ParseInt(m[2], 10, 64)
	if e1 != nil || e2 != nil || first != want.start || last < first || last == math.MaxInt64 {
		return 0, 0, badRange()
	}
	end = last + 1
	total = -1
	if m[3] != "*" {
		total, err = strconv.ParseInt(m[3], 10, 64)
		if err != nil || end > total {
			return 0, 0, badRange()
		}
	}
	if (want.end >= 0 && end != want.end) || (length >= 0 && length != end-first) {
		return 0, 0, badRange()
	}
	return end, total, nil
}

func strong(tag string) bool {
	if len(tag) < 2 || tag[0] != '"' || tag[len(tag)-1] != '"' {
		return false
	}
	for _, b := range []byte(tag[1 : len(tag)-1]) {
		if b < 0x21 || b == '"' || b == 0x7f {
			return false
		}
	}
	return true
}

func fingerprint(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func representation(source string, resp *http.Response) task.Resource {
	r := task.Resource{Source: fingerprint(source), Effective: fingerprint(resp.Request.URL.String()), ETag: resp.Header.Get("ETag"), Modified: resp.Header.Get("Last-Modified")}
	// Repr-Digest covers the entire selected representation even for a 206.
	// A Content-Digest on a 206 would only describe the requested slice.
	for _, line := range resp.Header.Values("Repr-Digest") {
		for _, pair := range strings.Split(line, ",") {
			k, v, ok := strings.Cut(strings.TrimSpace(pair), "=:")
			if !ok || !strings.HasSuffix(v, ":") {
				continue
			}
			data, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(v, ":"))
			if err != nil {
				continue
			}
			switch {
			case k == "sha-256" && len(data) == 32:
				r.SHA256 = hex.EncodeToString(data)
			case k == "sha-512" && len(data) == 64:
				r.SHA512 = hex.EncodeToString(data)
			}
		}
	}
	return r
}

func different(a, b string) bool { return a != "" && b != "" && a != b }
func (s *session) validate(r task.Resource, total int64) error {
	if total >= 0 && ((s.total >= 0 && total != s.total) || total < s.high) {
		return conflict("远程文件的完整大小已变化")
	}
	if different(s.t.ExpectedSHA256, r.SHA256) || different(s.t.ExpectedSHA512, r.SHA512) {
		return conflict("远程摘要与指定的摘要不同")
	}
	for _, old := range []task.Resource{s.t.Checkpoint.Resource, s.remote} {
		if different(old.ETag, r.ETag) {
			return conflict("服务器文件版本 ETag 已变化")
		}
		if different(old.SHA256, r.SHA256) || different(old.SHA512, r.SHA512) {
			return conflict("远程文件摘要已变化")
		}
	}
	if s.remote.Source != "" && different(r.Modified, s.remote.Modified) {
		return conflict("校验期间远程修改时间再次变化")
	}
	return nil
}

func retryAfter(value string) time.Duration {
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		return max(0, time.Until(when))
	}
	return 0
}

// A server may ignore a bounded sample but honor an open-ended suffix.
var ignoredRange = engine.ProblemFor("range", "服务器未按范围返回数据，无法直接续传。可更新地址或另建副本")

type response struct {
	io.ReadCloser
	end      int64
	complete bool
	cancel   context.CancelFunc
	ctx      context.Context
	limits   limiter.Pair
	noRanges bool
}

func (r *response) Close() error { r.cancel(); return r.ReadCloser.Close() }

// request validates a response before any bytes reach the writer. A nil range
// is used only for a new transfer. Never return a 200 body to a range caller.
func (s *session) request(want *interval) (*response, error) {
	old := s.t.Checkpoint.Resource
	condition := ""
	if want != nil {
		if strong(s.remote.ETag) && s.remote.Source == fingerprint(s.t.URL) {
			condition = s.remote.ETag
		} else if strong(old.ETag) && old.Source == fingerprint(s.t.URL) {
			condition = old.ETag
		}
	}
	for {
		resp, err := s.fetch(want, condition)
		if err != nil {
			return nil, err
		}
		if resp != nil {
			return resp, nil
		}
		// If-Range may be rejected simply because a validator disappeared.
		// Drop this body and re-request the range without the condition once.
		condition = ""
	}
}

func (s *session) fetch(want *interval, condition string) (*response, error) {
	ctx, cancel := context.WithCancel(s.ctx)
	req, err := http.NewRequestWithContext(s.connection(ctx), http.MethodGet, s.t.URL, nil)
	if err != nil {
		cancel()
		return nil, engine.ProblemFor("auth", "请更新下载地址")
	}
	req.Header.Set("Accept-Encoding", "identity")
	if want != nil {
		req.Header.Set("Range", want.header())
	}
	if condition != "" {
		req.Header.Set("If-Range", condition)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		cancel()
		if s.ctx.Err() != nil {
			return nil, s.ctx.Err()
		}
		return nil, requestFailure(err)
	}
	r := &response{ReadCloser: resp.Body, cancel: cancel, end: -1, ctx: ctx, limits: s.limits, noRanges: strings.EqualFold(resp.Header.Get("Accept-Ranges"), "none")}
	keep := false
	defer func() {
		if !keep {
			r.Close()
		}
	}()
	status := resp.StatusCode
	switch {
	case status == http.StatusProxyAuthRequired:
		return nil, requestFailure(errProxyAuth)
	case status == 403 || status == 404 || status == 401 || status == 410:
		return nil, engine.ProblemFor("auth", fmt.Sprintf("HTTP %d，地址不可用，请检查授权或更新下载地址", status))
	case status == 429 || status >= 500 || status == 408:
		return nil, &engine.Problem{Issue: "network", Message: fmt.Sprintf("服务器暂时无法提供下载（HTTP %d）", status), RetryAfter: retryAfter(resp.Header.Get("Retry-After"))}
	case status != 200 && status != 206 && status != 416:
		return nil, engine.ProblemFor("range", fmt.Sprintf("服务器返回 HTTP %d，未写入响应内容", status))
	}
	if encoding := resp.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return nil, badRange()
	}
	total := int64(-1)
	switch status {
	case 200:
		if resp.Header.Get("Content-Range") != "" {
			return nil, badRange()
		}
		total = resp.ContentLength
		r.end = total
	case 206:
		if want == nil || len(resp.Header.Values("Content-Range")) != 1 || strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "multipart/") {
			return nil, badRange()
		}
		r.end, total, err = parseRange(resp.Header.Get("Content-Range"), *want, resp.ContentLength)
		if err != nil {
			return nil, err
		}
		if s.total >= 0 && r.end > s.total && total < 0 {
			return nil, badRange()
		}
	case 416:
		m := unsatisfied.FindStringSubmatch(resp.Header.Get("Content-Range"))
		if m == nil || want == nil || len(resp.Header.Values("Content-Range")) != 1 {
			return nil, badRange()
		}
		total, err = strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return nil, badRange()
		}
		if (s.total >= 0 && s.total != total) || s.high > total {
			return nil, conflict("范围请求返回了不同的文件大小")
		}
		if want.start != total || s.count != total || s.high != total {
			return nil, badRange()
		}
		r.complete = true
		r.end = total
	}
	meta := representation(s.t.URL, resp)
	if err := s.validate(meta, total); err != nil {
		return nil, err
	}
	if status == 200 && want != nil {
		if condition != "" {
			return nil, nil
		}
		return nil, ignoredRange
	}
	if total >= 0 {
		// A resumed stream may first learn the full size from Content-Range.
		// Worker and mirror probes never own the destination file.
		learned := s.total < 0 && want != nil && s.file != nil
		s.total = total
		if learned {
			if err := s.reserveSpace(); err != nil {
				return nil, err
			}
		}
	}
	if s.remote.Source != "" {
		if meta.ETag == "" {
			meta.ETag = s.remote.ETag
		}
		if meta.Modified == "" {
			meta.Modified = s.remote.Modified
		}
		if meta.SHA256 == "" {
			meta.SHA256 = s.remote.SHA256
		}
		if meta.SHA512 == "" {
			meta.SHA512 = s.remote.SHA512
		}
	}
	s.remote = meta
	keep = true
	return r, nil
}

func (r *response) read(buf []byte) (int, error) {
	allowed, err := r.limits.Take(r.ctx, len(buf))
	if err != nil {
		return 0, err
	}
	t := time.AfterFunc(60*time.Second, r.cancel)
	n, err := r.Read(buf[:allowed])
	t.Stop()
	r.limits.Refund(allowed - n)
	if err != nil && err != io.EOF {
		if errors.Is(err, context.Canceled) {
			return n, engine.ProblemFor("network", "接收文件数据超时或连接中断")
		}
		return n, requestFailure(err)
	}
	return n, err
}

// Samples and repairs are bounded and validated in memory before file writes.
func (s *session) readRange(part interval) ([]byte, error) {
	r, err := s.request(&part)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if r.complete {
		return nil, badRange()
	}
	size := int(part.end - part.start)
	buf := make([]byte, size+1)
	for pos := 0; pos <= size; {
		n, err := r.read(buf[pos:])
		pos += n
		if err == io.EOF {
			if pos != size {
				return nil, badRange()
			}
			return buf[:size], nil
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, badRange()
}
