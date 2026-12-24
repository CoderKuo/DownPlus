package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"downplus/internal/control"
	"downplus/internal/control/protocol"
)

var (
	errShareRequest  = errors.New("在线分享请求无效或未完成")
	shareOperationID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
)

type onlineShareState struct {
	mu     sync.Mutex
	closed bool
	client *http.Client
	ops    map[string]context.CancelFunc
}

func (s *TaskService) CancelShareOperation(id string) {
	state := &s.onlineShares
	state.mu.Lock()
	defer state.mu.Unlock()
	if cancel := state.ops[id]; cancel != nil {
		cancel()
	}
}

func (s *TaskService) closeOnlineShares() {
	state := &s.onlineShares
	state.mu.Lock()
	defer state.mu.Unlock()
	state.closed = true
	for _, cancel := range state.ops {
		cancel()
	}
	if state.client != nil {
		state.client.CloseIdleConnections()
	}
}

func decodeOnlineShare(resp *http.Response, status int, out any) error {
	defer resp.Body.Close()
	if resp.StatusCode != status {
		switch resp.StatusCode {
		case http.StatusGone:
			return errors.New("在线口令已过期或达到读取次数上限")
		case http.StatusNotFound:
			return errors.New("未启用分享服务或口令不存在")
		case http.StatusUnauthorized, http.StatusForbidden:
			return errors.New("分享服务地址或管理令牌无效")
		case http.StatusTooManyRequests, http.StatusRequestEntityTooLarge:
			return errors.New("分享服务容量或频率限制已达到")
		default:
			return errShareRequest
		}
	}
	if status == http.StatusNoContent {
		return nil
	}
	const maxResponse = protocol.MaxShareCode + 1024
	kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || resp.Header.Get("Content-Encoding") != "" || resp.ContentLength > maxResponse {
		return errShareRequest
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse {
		return errShareRequest
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(out) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return errShareRequest
	}
	return nil
}

// Bind each request to the manually entered origin. Neither a short code nor
// a response can choose another server. Anonymous reads never send a token.
func (s *TaskService) shareRequest(ctx context.Context, op, endpoint, token, method, id string, payload *protocol.PublishShare, out any) error {
	if !shareOperationID.MatchString(op) || len(endpoint) > 512 || ctx == nil {
		return errShareRequest
	}
	u, err := protocol.Origin(strings.TrimSpace(endpoint))
	if err != nil || (method != http.MethodGet && !protocol.ValidToken(token)) {
		return errShareRequest
	}
	u.Path = "/api/shares"
	status := http.StatusOK
	var body io.Reader
	if method == http.MethodPost {
		if payload == nil || !payload.Valid() {
			return errShareRequest
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return errShareRequest
		}
		body = bytes.NewReader(data)
		status = http.StatusCreated
	} else {
		if !protocol.ValidShareID(id) {
			return errShareRequest
		}
		u.Path += "/" + id
		if method == http.MethodDelete {
			status = http.StatusNoContent
		}
	}
	state := &s.onlineShares
	state.mu.Lock()
	if state.closed || state.ops[op] != nil || len(state.ops) >= 4 {
		state.mu.Unlock()
		return errShareRequest
	}
	if state.ops == nil {
		state.ops = make(map[string]context.CancelFunc)
		state.client = control.ShareServiceClient()
	}
	child, cancel := context.WithCancel(ctx)
	state.ops[op] = cancel
	client := state.client
	state.mu.Unlock()
	defer func() {
		cancel()
		state.mu.Lock()
		delete(state.ops, op)
		state.mu.Unlock()
	}()
	req, err := http.NewRequestWithContext(child, method, u.String(), body)
	if err != nil {
		return errShareRequest
	}
	req.Header.Set("Accept", "application/json")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err == nil {
		err = decodeOnlineShare(resp, status, out)
	} else {
		err = errShareRequest // never expose a URL, capability or network diagnostic
	}
	if child.Err() != nil {
		return child.Err()
	}
	return err
}

func (s *TaskService) PublishShare(ctx context.Context, op, endpoint, token, code string, ttlSeconds int64, maxReads int) (protocol.PublishedShare, error) {
	in := protocol.PublishShare{Code: code, TTLSeconds: ttlSeconds, MaxReads: maxReads}
	var result protocol.PublishedShare
	err := s.shareRequest(ctx, op, endpoint, token, http.MethodPost, "", &in, &result)
	if err == nil && (!protocol.ValidShareID(result.ID) || result.ExpiresAt <= time.Now().UnixMilli() || result.MaxReads != maxReads) {
		err = errShareRequest
	}
	if err != nil {
		return protocol.PublishedShare{}, err
	}
	return result, nil
}

func (s *TaskService) FetchShare(ctx context.Context, op, endpoint, id string) (protocol.ReceivedShare, error) {
	var result protocol.ReceivedShare
	err := s.shareRequest(ctx, op, endpoint, "", http.MethodGet, id, nil, &result)
	if err == nil && (!protocol.ValidShareCode(result.Code) || result.ExpiresAt <= time.Now().UnixMilli()) {
		err = errShareRequest
	}
	if err != nil {
		return protocol.ReceivedShare{}, err
	}
	return result, err
}

func (s *TaskService) RevokeShare(ctx context.Context, op, endpoint, token, id string) error {
	return s.shareRequest(ctx, op, endpoint, token, http.MethodDelete, id, nil, nil)
}
