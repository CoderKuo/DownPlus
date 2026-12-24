package media

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"downplus/internal/engine"
	"downplus/internal/task"
)

func network(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var cert *tls.CertificateVerificationError
	if errors.As(err, &cert) {
		return engine.ProblemFor("certificate", "媒体服务器证书验证失败")
	}
	var p *engine.Problem
	if errors.As(err, &p) {
		return p
	}
	// url.Error includes the full request URL, which may carry a signature.
	return engine.ProblemFor("network", "媒体请求中断，已保留有效进度")
}

func badRange() error {
	return engine.ProblemFor("range", "媒体服务器未正确返回请求的字节范围，未拼接错误响应")
}

func statusError(r *http.Response) error {
	switch r.StatusCode {
	case 403, 404, 401, 410:
		return engine.ProblemFor("expired", "媒体地址已失效或访问被拒绝，请检查授权或更新地址")
	case 407:
		return engine.ProblemFor("proxy", "媒体代理要求身份验证，请检查代理设置")
	case 416:
		return badRange()
	}
	if r.StatusCode == 408 || r.StatusCode == 429 || r.StatusCode >= 500 {
		p := engine.ProblemFor("network", fmt.Sprintf("媒体服务器暂不可用（HTTP %d）", r.StatusCode))
		s := r.Header.Get("Retry-After")
		if n, ok := decimal(s); ok && n <= math.MaxInt64/int64(time.Second) {
			p.RetryAfter = time.Duration(n) * time.Second
		} else if at, err := http.ParseTime(s); err == nil {
			p.RetryAfter = max(0, time.Until(at))
		}
		return p
	}
	return invalid(fmt.Sprintf("媒体服务器返回不可用响应（HTTP %d）", r.StatusCode))
}

// Object identifies the entire HTTP representation, not an individual range.
// Store only a fingerprint for the effective URL, never its query parameters.
type object struct {
	Scope string `json:"scope"`
	ETag  string `json:"etag,omitempty"`
	Size  int64  `json:"size"`
}

func strong(tag string) bool { return len(tag) >= 2 && tag[0] == '"' && tag[len(tag)-1] == '"' }
func (o object) compare(other object) error {
	if o.Scope == "" {
		return nil
	}
	if o.Size >= 0 && other.Size >= 0 && o.Size != other.Size || o.Scope == other.Scope && strong(o.ETag) && strong(other.ETag) && o.ETag != other.ETag {
		return conflict("媒体分片长度或版本已变化，已保留原进度")
	}
	return nil
}

type response struct {
	x      *transfer
	cancel context.CancelFunc
	http   *http.Response
	obj    object
	length int64
}

func (r *response) close() { r.cancel(); r.http.Body.Close() }

// Throttled time is intentionally outside the network inactivity timer.
func (r *response) Read(buf []byte) (int, error) {
	allowed, err := r.x.limits.Take(r.x.ctx, len(buf))
	if err != nil {
		return 0, err
	}
	timer := time.AfterFunc(60*time.Second, r.cancel)
	n, err := r.http.Body.Read(buf[:allowed])
	timer.Stop()
	r.x.limits.Refund(allowed - n)
	if err != nil && err != io.EOF {
		err = network(r.x.ctx, err)
	}
	return n, err
}

func (x *transfer) request(s segment, prior object) (*response, error) {
	if _, err := task.ParseURL(s.uri); err != nil || len(s.uri) > maxURL {
		return nil, invalid("媒体请求地址无效")
	}
	ctx, cancel := context.WithCancel(x.ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.uri, nil)
	if err != nil {
		cancel()
		return nil, invalid("媒体请求地址无效")
	}
	req.Header.Set("Accept-Encoding", "identity")
	ranged := s.start > 0 || s.length > 0
	if ranged {
		span := fmt.Sprintf("bytes=%d-", s.start)
		if s.length > 0 {
			span += strconv.FormatInt(s.start+s.length-1, 10)
		}
		req.Header.Set("Range", span)
		if strong(prior.ETag) && prior.Scope == digest(s.uri) {
			req.Header.Set("If-Range", prior.ETag)
		}
	}
	timer := time.AfterFunc(60*time.Second, cancel)
	h, err := x.client.Do(req)
	timer.Stop()
	if err != nil {
		cancel()
		return nil, network(x.ctx, err)
	}
	r := &response{x: x, cancel: cancel, http: h, length: h.ContentLength, obj: object{Scope: digest(h.Request.URL.String()), ETag: h.Header.Get("ETag"), Size: h.ContentLength}}
	if err = r.check(s, prior, ranged); err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

func (r *response) check(s segment, prior object, ranged bool) error {
	h := r.http
	if h.StatusCode != 200 && h.StatusCode != 206 {
		return statusError(h)
	}
	encoding := strings.ToLower(strings.TrimSpace(h.Header.Get("Content-Encoding")))
	if h.Uncompressed || encoding != "" && encoding != "identity" || len(h.Header.Values("Content-Encoding")) > 1 || strings.HasPrefix(strings.ToLower(h.Header.Get("Content-Type")), "multipart/") {
		return badRange()
	}
	if len(h.Header.Values("ETag")) > 1 {
		return badRange()
	}
	if len(r.obj.ETag) > 512 {
		return invalid("媒体分片版本标记过长")
	}
	if h.StatusCode == 200 {
		if err := prior.compare(r.obj); err != nil {
			return err
		}
		if ranged || h.Header.Get("Content-Range") != "" {
			return badRange()
		}
		return nil
	}
	if !ranged || len(h.Header.Values("Content-Range")) != 1 {
		return badRange()
	}
	unit, span, _ := strings.Cut(h.Header.Get("Content-Range"), " ")
	bounds, total, _ := strings.Cut(span, "/")
	left, right, _ := strings.Cut(bounds, "-")
	start, a := decimal(left)
	end, b := decimal(right)
	size, c := decimal(total)
	if !strings.EqualFold(unit, "bytes") || !a || !b || !c || start != s.start || end < start || end >= size {
		return badRange()
	}
	r.length = end - start + 1
	if s.length > 0 && r.length != s.length || s.length == 0 && end != size-1 || h.ContentLength >= 0 && r.length != h.ContentLength {
		return badRange()
	}
	r.obj.Size = size
	return prior.compare(r.obj)
}

func (x *transfer) manifest(raw string) (string, *url.URL, error) {
	r, err := x.request(segment{uri: raw}, object{})
	if err != nil {
		return "", nil, err
	}
	defer r.close()
	if r.length > maxManifest {
		return "", nil, tooLarge()
	}
	data, err := io.ReadAll(io.LimitReader(r, maxManifest+1))
	if err != nil {
		return "", nil, err
	}
	if len(data) > maxManifest {
		return "", nil, tooLarge()
	}
	if r.length >= 0 && int64(len(data)) != r.length {
		return "", nil, network(x.ctx, io.ErrUnexpectedEOF)
	}
	if !utf8.Valid(data) || len(data) == 0 {
		return "", nil, invalid("媒体清单为空或不是 UTF-8")
	}
	return strings.TrimSpace(strings.TrimPrefix(string(data), "\uFEFF")), r.http.Request.URL, nil
}
