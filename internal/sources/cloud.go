package sources

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

const maxObject int64 = 5 << 30 // one PUT, no multipart state or credentials on disk

var (
	errCloud   = errors.New("不支持该云文件操作，请检查协议、对象地址和操作类型")
	errPath    = errors.New("请使用下载目录中有效的相对文件路径，子目录须已存在")
	errKey     = errors.New("无法读取该 WebDAV 地址和用户的系统凭据")
	errConfirm = errors.New("更改远端文件前请先确认操作")
)

// CloudRequest must originate in a trusted local UI, never in a feed or a
// plugin response. URL may contain a short-lived signature. Do not log it.
type CloudRequest struct {
	Protocol    string `json:"protocol"`
	Action      string `json:"action"`
	URL         string `json:"url"`
	Path        string `json:"path"`
	Destination string `json:"destination"`
	Username    string `json:"username"`
	Confirm     bool   `json:"confirm"`
}

type CloudEntry struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	Size      int64  `json:"size"`
	Directory bool   `json:"directory"`
}

func cloudURL(raw string) (*url.URL, error) {
	u, err := httpURL(raw)
	if err != nil || !safePath(u) || (u.Scheme != "https" && !loopback(u)) {
		return nil, errors.New("请使用授权的 HTTPS 云文件地址（仅本机回环 IP 可用 HTTP）")
	}
	return u, nil
}

func (q CloudRequest) validate() (*url.URL, error) {
	if q.Protocol != "s3" && q.Protocol != "webdav" {
		return nil, errCloud
	}
	u, err := cloudURL(q.URL)
	if err != nil {
		return nil, err
	}
	if q.Protocol == "s3" {
		// Authentication is verified by the endpoint, never by collecting
		// long-lived keys here. Require an explicit signed object URL.
		query, parseErr := url.ParseQuery(u.RawQuery)
		signed := false
		for key, values := range query {
			if strings.EqualFold(key, "X-Amz-Signature") || strings.EqualFold(key, "Signature") {
				if signed || len(values) != 1 || strings.TrimSpace(values[0]) == "" {
					return nil, errCloud
				}
				signed = true
			}
		}
		if parseErr != nil || !signed {
			return nil, errors.New("请使用明确授权的 S3 预签名下载或上传地址")
		}
	}
	if q.Username != "" && (q.Protocol != "webdav" || u.Scheme != "https" || u.RawQuery != "" ||
		!validText(q.Username) || strings.Contains(q.Username, ":") || len(q.Username) > 256) {
		return nil, errKey
	}
	if q.Action != "list" && (u.Path == "" || u.Path == "/") {
		return nil, errCloud
	}
	if q.Action != "list" && q.Action != "mkdir" && strings.HasSuffix(u.Path, "/") {
		return nil, errCloud
	}
	switch q.Action {
	case "download", "upload":
		if q.Path == "" {
			return nil, errPath
		}
	case "list", "mkdir", "copy", "move", "delete":
		if q.Protocol != "webdav" || u.RawQuery != "" {
			return nil, errCloud
		}
	default:
		return nil, errCloud
	}
	if q.Action == "move" || q.Action == "copy" {
		dst, err := cloudURL(q.Destination)
		if err != nil || origin(dst) != origin(u) || dst.RawQuery != "" || dst.Path == "" || dst.Path == u.Path || strings.HasSuffix(dst.Path, "/") {
			return nil, errors.New("目标须为同一 WebDAV 服务器上的其他文件地址")
		}
	}
	if q.Action != "download" && q.Action != "list" && !q.Confirm {
		return nil, errConfirm
	}
	return u, nil
}

// Cloud accepts a trusted root separately from the user-supplied path. Use
// an explicit per-object HTTPS URL (including S3 GET/PUT presigned URLs).
// Only list returns entries; all other actions return an empty slice.
func (m *Manager) Cloud(parent context.Context, root string, q CloudRequest) ([]CloudEntry, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	u, err := q.validate()
	if err != nil {
		return nil, err
	}
	timeout := metadataTimeout
	if q.Action == "download" || q.Action == "upload" {
		timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	if err := m.acquire(ctx); err != nil {
		return nil, err
	}
	defer m.release()
	var auth string
	if q.Username != "" {
		auth, err = m.authorize(ctx, origin(u), q.Username)
		if err != nil {
			return nil, err
		}
	}
	if q.Action != "download" && q.Action != "upload" {
		return m.dav(ctx, q, u, auth)
	}
	dir, name, err := localTarget(root, q.Path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	if q.Action == "download" {
		err = m.download(ctx, u, auth, dir, name)
	} else {
		err = m.upload(ctx, u, auth, dir, name)
	}
	return []CloudEntry{}, err
}

// The OS keyring interface does not take a context. Bound even a stuck OS
// prompt to one worker; the caller can still cancel with no subsequent I/O.
func (m *Manager) authorize(parent context.Context, endpoint, username string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	select {
	case m.keys <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	result := make(chan string, 1)
	go func() {
		defer func() { <-m.keys }()
		pw, err := m.lookup("DownPlus WebDAV "+endpoint, username)
		if err != nil || pw == "" {
			result <- ""
			return
		}
		result <- "Basic " + base64.StdEncoding.EncodeToString([]byte(username+":"+pw))
	}()
	select {
	case auth := <-result:
		if auth == "" {
			return "", errKey
		}
		return auth, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func cloudRequest(ctx context.Context, method string, u *url.URL, auth string, body io.Reader) (*http.Request, error) {
	r, err := request(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	return r, nil
}

func localTarget(root, relative string) (*os.Root, string, error) {
	if !filepath.IsAbs(root) || !filepath.IsLocal(relative) || len(relative) > 4096 {
		return nil, "", errPath
	}
	parts := strings.Split(filepath.ToSlash(relative), "/")
	for _, part := range parts {
		if !validName(part) || strings.HasSuffix(strings.ToLower(part), ".downplus") {
			return nil, "", errPath
		}
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, "", errPath
	}
	for _, component := range parts[:len(parts)-1] {
		st, err := dir.Lstat(component)
		if err != nil || !st.IsDir() {
			dir.Close()
			return nil, "", errPath
		}
		sub, err := dir.OpenRoot(component)
		dir.Close()
		if err != nil {
			return nil, "", errPath
		}
		dir = sub
	}
	return dir, parts[len(parts)-1], nil
}

func (m *Manager) download(ctx context.Context, u *url.URL, auth string, dir *os.Root, name string) error {
	if _, err := dir.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return errTarget
	}
	r, err := cloudRequest(ctx, http.MethodGet, u, auth, nil)
	if err != nil {
		return err
	}
	resp, err := m.send(r, http.StatusOK)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.ContentLength > maxObject {
		return errSize
	}
	tmp := "." + rand.Text() + ".downplus"
	f, err := dir.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errIO
	}
	defer dir.Remove(tmp)
	defer f.Close()
	sha := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sha), io.LimitReader(resp.Body, maxObject+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || (resp.ContentLength >= 0 && n != resp.ContentLength) {
		return errIO
	}
	if n > maxObject {
		return errSize
	}
	if sum := resp.Header.Get("X-Amz-Checksum-Sha256"); sum != "" && sum != base64.StdEncoding.EncodeToString(sha.Sum(nil)) {
		return errDigest
	}
	if f.Sync() != nil || f.Close() != nil {
		return errIO
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Publish without replacement even if another task created the destination
	// while this transfer was running. Rename would overwrite it on Unix.
	if err := dir.Link(tmp, name); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errTarget
		}
		return errors.New("本地文件发布失败，请检查目录权限及硬链接支持")
	}
	return nil
}

type uploadBody struct {
	io.Reader
	sent atomic.Int64
}

func (b *uploadBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.sent.Add(int64(n))
	return n, err
}

func (m *Manager) upload(ctx context.Context, u *url.URL, auth string, dir *os.Root, name string) error {
	before, err := dir.Lstat(name)
	if err != nil || !before.Mode().IsRegular() {
		return errPath
	}
	f, err := dir.Open(name)
	if err != nil {
		return errPath
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(before, st) {
		return errPath
	}
	if st.Size() > maxObject {
		return errSize
	}
	body := &uploadBody{Reader: io.LimitReader(f, st.Size())}
	r, err := cloudRequest(ctx, http.MethodPut, u, auth, body)
	if err != nil {
		return err
	}
	r.ContentLength = st.Size()
	if st.Size() == 0 {
		r.Body = http.NoBody
	}
	r.Header.Set("If-None-Match", "*")
	r.Header.Set("Content-Type", "application/octet-stream")
	resp, err := m.send(r, http.StatusOK, http.StatusCreated, http.StatusNoContent)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := ctx.Err(); err != nil {
		return err
	}
	after, err := f.Stat()
	if err != nil || body.sent.Load() != st.Size() || after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) {
		return errors.New("上传读取不完整或本地文件已变化，请核对远端对象")
	}
	return nil
}
