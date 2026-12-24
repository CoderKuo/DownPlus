package handoff

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var loopback = netip.MustParsePrefix("127.0.0.1/8")

func selection(t *testing.T, directory bool) *Selection {
	t.Helper()
	path := t.TempDir()
	if !directory {
		path = filepath.Join(path, "电脑文件 01.txt")
		if err := os.WriteFile(path, []byte("hello from desktop"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := Select(path, directory)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func localSession(t *testing.T, file, folder *Selection, ttl time.Duration) *Session {
	t.Helper()
	s, err := listen(loopback, file, folder, ttl)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func post(t *testing.T, s *Session, path, key, name, data string) *http.Request {
	t.Helper()
	origin := "http://" + s.listener.Addr().String()
	r, err := http.NewRequest(http.MethodPost, origin+path, strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Origin", origin)
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	if path == "/upload" {
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("X-Handoff-Name", url.PathEscape(name))
	}
	return r
}

func submit(t *testing.T, r *http.Request, status int) (http.Header, string) {
	t.Helper()
	client := &http.Client{Timeout: 4 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != status || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%s: status %d, want %d, read error %v", r.URL.Path, resp.StatusCode, status, err)
	}
	return resp.Header, string(b)
}

func pair(t *testing.T, s *Session) string {
	t.Helper()
	before := s.Status()
	_, code, ok := strings.Cut(before.PairURL, "#")
	if !ok || len(code) < 26 {
		t.Fatal("missing pairing capability")
	}
	_, body := submit(t, post(t, s, "/pair", code, "", ""), http.StatusOK)
	var result struct {
		Key, Name string
		Receive   bool
		Max       int64
	}
	if json.Unmarshal([]byte(body), &result) != nil || result.Key == "" || result.Name != before.File ||
		result.Receive != (before.Directory != "") || result.Max != MaxBytes || strings.Contains(body, code) ||
		(before.Directory != "" && strings.Contains(body, filepath.Base(before.Directory))) {
		t.Fatal("incorrect pairing response")
	}
	if st := s.Status(); st.Peer != "127.0.0.1" || st.PairURL != "" {
		t.Fatal("paired session still offers QR or lacks peer")
	}
	submit(t, post(t, s, "/pair", code, "", ""), http.StatusForbidden)
	return result.Key
}

func TestPrivateInterfaceAndPeer(t *testing.T) {
	for _, prefix := range []string{"127.0.0.1/8", "0.0.0.0/0", "203.0.113.2/24", "169.254.1.1/16", "fc00::1/64", "192.168.1.8/32"} {
		if eligible(net.FlagUp, netip.MustParsePrefix(prefix)) {
			t.Errorf("ineligible address %s", prefix)
		}
	}
	s := Session{prefix: netip.MustParsePrefix("192.168.1.8/24")}
	if !eligible(net.FlagUp, s.prefix) || eligible(0, s.prefix) || eligible(net.FlagUp|net.FlagLoopback, s.prefix) {
		t.Fatal("interface flags not respected")
	}
	for address, allowed := range map[string]bool{"192.168.1.10": true, "192.168.2.10": false, "192.168.1.8": false, "127.0.0.1": false} {
		if s.allowed(netip.MustParseAddr(address)) != allowed {
			t.Errorf("unexpected peer decision for %s", address)
		}
	}
}

func TestSelectedFilesOnly(t *testing.T) {
	for _, name := range []string{"", ".secret", "../escape", `a\b`, "CON.txt", "com1", "LPT².txt", "report:1.txt", "bad\nname", "note.", "a.downplus", "a\u202etxt"} {
		if validName(name) {
			t.Errorf("accepted unsafe name %q", name)
		}
	}
	file, dir := selection(t, false), selection(t, true)
	if _, err := Select(dir.path, false); err == nil {
		t.Fatal("directory accepted for sending")
	}
	if _, err := Select(file.path, true); err == nil {
		t.Fatal("file accepted as folder")
	}
	if err := os.Rename(dir.path, dir.path+"-old"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(dir.path + "-old") })
	if err := os.Mkdir(dir.path, 0700); err != nil {
		t.Fatal(err)
	}
	var h handles
	defer h.close()
	if h.open(nil, nil) == nil || h.open(nil, dir) == nil {
		t.Fatal("accepted empty or replaced selection")
	}
	if err := os.WriteFile(file.path, []byte("different length"), 0600); err != nil {
		t.Fatal(err)
	}
	if h.open(file, nil) == nil {
		t.Fatal("accepted changed file")
	}
	if err := os.Truncate(file.path, MaxBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := Select(file.path, false); err == nil {
		t.Fatal("accepted oversized file")
	}
}

func TestPhoneRoundTripAndLimits(t *testing.T) {
	file, dir := selection(t, false), selection(t, true)
	s := localSession(t, file, dir, time.Minute)
	landing := post(t, s, "/", "", "", "")
	landing.Method = http.MethodGet
	header, page := submit(t, landing, http.StatusOK)
	if strings.Contains(page, file.Label) || strings.Contains(page, filepath.Base(dir.path)) || !strings.Contains(page, "location.hash") || header.Get("Content-Security-Policy") == "" {
		t.Fatal("unexpected public page")
	}
	if !strings.Contains(page, `<svg xmlns=`) || strings.Contains(page, "<!-- downplus-logo -->") {
		t.Fatal("missing inline phone logo")
	}
	submit(t, post(t, s, "/pair", "invalid", "", ""), http.StatusForbidden)
	r := post(t, s, "/pair", "", "", "")
	r.Header.Del("Origin")
	submit(t, r, http.StatusForbidden)
	key := pair(t, s)
	submit(t, post(t, s, "/download", "", "", "key=incorrect"), http.StatusForbidden)
	h, body := submit(t, post(t, s, "/download", "", "", "key="+key), http.StatusOK)
	disp, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
	if err != nil || disp != "attachment" || params["filename"] != file.Label || body != "hello from desktop" {
		t.Fatal("wrong attachment or contents")
	}
	submit(t, post(t, s, "/download", "", "", "key="+key), http.StatusConflict)
	submit(t, post(t, s, "/upload", key, "../outside", "bad"), http.StatusBadRequest)
	existing := filepath.Join(dir.path, "old.txt")
	if err := os.WriteFile(existing, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	submit(t, post(t, s, "/upload", key, "old.txt", "replace"), http.StatusConflict)
	if got, err := os.ReadFile(existing); err != nil || string(got) != "keep" {
		t.Fatal("overwrote existing file")
	}
	name := "手机照片 + 1.jpg"
	submit(t, post(t, s, "/upload", key, name, "phone"), http.StatusCreated)
	submit(t, post(t, s, "/upload", key, "next.txt", "next"), http.StatusConflict)
	if data, err := os.ReadFile(filepath.Join(dir.path, name)); err != nil || string(data) != "phone" {
		t.Fatal("unexpected received file")
	}
	if status := s.Status(); !status.Sent || status.Received != name {
		t.Fatal("missing desktop transfer result")
	}
}

func TestNoImplicitPermissionOrAlternatePaths(t *testing.T) {
	s := localSession(t, nil, selection(t, true), time.Minute)
	key := pair(t, s)
	submit(t, post(t, s, "/download", "", "", "key="+key), http.StatusForbidden)
	submit(t, post(t, s, "/upload?name=a", key, "a", "data"), http.StatusNotFound)
	submit(t, post(t, s, "/folder/", key, "", ""), http.StatusNotFound)
	submit(t, post(t, s, "/upload", "wrong", "a", "data"), http.StatusForbidden)
	for _, c := range []struct {
		ip   string
		size int64
		want int
	}{{"127.0.0.2:1234", 1, 403}, {"127.0.0.1:1234", MaxBytes + 1, 413}, {"127.0.0.1:1234", -1, 413}} {
		r := post(t, s, "/upload", key, "a", "data")
		r.RemoteAddr, r.RequestURI, r.ContentLength = c.ip, "/upload", c.size
		w := httptest.NewRecorder()
		s.handle(w, r)
		if w.Code != c.want {
			t.Errorf("got %d, want %d", w.Code, c.want)
		}
	}
	out := localSession(t, selection(t, false), nil, time.Minute)
	submit(t, post(t, out, "/upload", pair(t, out), "a", "data"), http.StatusForbidden)
}

// Pause the sender after one byte, then stop the session or create the target
// independently. Neither a partial file nor a replacement may be published.
func TestPendingUploadCleanup(t *testing.T) {
	for _, interrupt := range []bool{true, false} {
		dir := selection(t, true)
		s := localSession(t, nil, dir, time.Minute)
		key := pair(t, s)
		addr := s.listener.Addr().String()
		conn, err := net.DialTimeout("tcp4", addr, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		deadline := time.Now().Add(4 * time.Second)
		conn.SetDeadline(deadline)
		_, err = fmt.Fprintf(conn, "POST /upload HTTP/1.1\r\nHost: %s\r\nOrigin: http://%s\r\nAuthorization: Bearer %s\r\nContent-Type: application/octet-stream\r\nX-Handoff-Name: dest.txt\r\nContent-Length: 2\r\nConnection: close\r\n\r\nx", addr, addr, key)
		if err != nil {
			t.Fatal(err)
		}
		for {
			entries, err := os.ReadDir(dir.path)
			if err != nil || time.Now().After(deadline) {
				t.Fatal("transfer did not start")
			}
			if len(entries) == 1 && strings.HasSuffix(entries[0].Name(), ".downplus") {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if interrupt {
			s.Close()
			if files, err := os.ReadDir(dir.path); err != nil || len(files) != 0 {
				t.Fatal("stopping left a partial file")
			}
			continue
		}
		path := filepath.Join(dir.path, "dest.txt")
		if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(conn, "y"); err != nil {
			t.Fatal(err)
		}
		if data, err := io.ReadAll(conn); err != nil || !strings.HasPrefix(string(data), "HTTP/1.1 409") {
			t.Fatal("concurrent conflict not reported")
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != "keep" {
			t.Fatal("destination replaced during transfer")
		}
		if files, err := os.ReadDir(dir.path); err != nil || len(files) != 1 {
			t.Fatal("conflict left a partial file")
		}
	}
}

func TestStopAndExpiry(t *testing.T) {
	for _, stop := range []bool{false, true} {
		s := localSession(t, nil, selection(t, true), 60*time.Millisecond)
		if stop {
			s.Close()
		}
		deadline := time.Now().Add(2 * time.Second)
		for {
			conn, err := net.DialTimeout("tcp4", s.listener.Addr().String(), 100*time.Millisecond)
			if err != nil {
				break
			}
			conn.Close()
			if time.Now().After(deadline) {
				t.Fatal("listener not closed")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if s.Status().Active {
			t.Fatal("session not cleared")
		}
	}
}

func TestPhoneAbortsUploadThenRetries(t *testing.T) {
	dir := selection(t, true)
	s := localSession(t, nil, dir, time.Minute)
	key := pair(t, s)
	addr := s.listener.Addr().String()
	conn, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline := time.Now().Add(5 * time.Second)
	conn.SetDeadline(deadline)
	if _, err := fmt.Fprintf(conn, "POST /upload HTTP/1.1\r\nHost: %s\r\nOrigin: http://%s\r\nAuthorization: Bearer %s\r\nContent-Type: application/octet-stream\r\nX-Handoff-Name: test.txt\r\nContent-Length: 1000000\r\n\r\nx", addr, addr, key); err != nil {
		t.Fatal(err)
	}
	for !s.Status().Receiving {
		if time.Now().After(deadline) {
			t.Fatal("upload did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	conn.Close()
	for s.Status().Receiving {
		if time.Now().After(deadline) {
			t.Fatal("canceled upload still running")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if files, err := os.ReadDir(dir.path); err != nil || len(files) != 0 || s.Status().Received != "" {
		t.Fatal("partial file published or retained")
	}
	submit(t, post(t, s, "/upload", key, "test.txt", "retry"), http.StatusCreated)
}
