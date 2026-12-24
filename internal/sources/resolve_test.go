package sources

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"downplus/internal/task"
)

func TestResolveMetalink(t *testing.T) {
	sha256, sha512 := strings.Repeat("0A", 32), strings.Repeat("8B", 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/dir/set.meta4" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		fmt.Fprintf(w, `<metalink xmlns="urn:ietf:params:xml:ns:metalink">
		<file name="下载.bin"><size>5</size><hash type="sha-256"> %s </hash><hash type="sha-512">%s</hash>
		<pieces length="1" type="sha-256"><hash>irrelevant</hash></pieces>
		<url>https://cdn.example.org/late</url><url priority="9">/backup</url>
		<url priority="2">a.bin</url><url priority="7">/backup</url>
		<url priority="1">http://127.0.0.1:1111/wrong</url><url priority="1">/bad?sig=hidden</url></file>
		<file name="b.bin"><url>/b</url></file></metalink>`, sha256, sha512)
	}))
	defer srv.Close()
	m := newManager(t, t.TempDir(), srv.Client(), nil)
	inputs, err := m.Resolve(t.Context(), srv.URL+"/dir/set.meta4?Signature=one-use")
	if err != nil || len(inputs) != 2 {
		t.Fatalf("%v %v", inputs, err)
	}
	a := inputs[0]
	if !a.SameOriginOnly || a.Name != "下载.bin" || a.URL != srv.URL+"/dir/a.bin" || a.ExpectedSHA256 != strings.ToLower(sha256) || a.ExpectedSHA512 != strings.ToLower(sha512) || len(a.Mirrors) != 2 || a.Mirrors[0] != srv.URL+"/backup" || a.Mirrors[1] != "https://cdn.example.org/late" || inputs[1].URL != srv.URL+"/b" {
		t.Fatalf("unexpected parse: %+v", inputs)
	}
	a.Directory = t.TempDir()
	if _, err := task.New(a); err != nil {
		t.Fatalf("not a valid task: %v", err)
	}
}

func TestInvalidManifestIsRejectedAsAUnit(t *testing.T) {
	for _, extra := range []string{
		`<file name="../x"><url>/b</url></file>`,
		`<file name="a"><url>/a</url></file>`,
		`<file name="aux.txt"><url>/x</url></file>`,
		`<file name="b"><url priority="0">/b</url></file>`,
		`<file name="b"><url>file:///secret</url></file>`,
		`<file name="b"><url>/b</url><hash type="sha-256">00</hash></file>`,
		`<file name="b"><url>/b</url><hash type="sha-1">x</hash></file>`,
		`<file name="b"><url>/b</url><hash type="sha-256">` + strings.Repeat("0", 64) + `</hash><hash type="sha256">` + strings.Repeat("1", 64) + `</hash></file>`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `<metalink><file name="A"><url>/valid</url></file>`+extra+`</metalink>`)
		}))
		m := newManager(t, t.TempDir(), srv.Client(), nil)
		in, err := m.Resolve(t.Context(), srv.URL+"/x.meta4")
		srv.Close()
		if err == nil || in != nil {
			t.Fatalf("unsafe partial result for %s: %v", extra, in)
		}
	}
}

func TestResolvePublicObjects(t *testing.T) {
	m := newManager(t, t.TempDir(), nil, nil)
	for raw, want := range map[string]string{
		"s3://books-store/a%20b/file.zip":     "https://books-store.s3.amazonaws.com/a%20b/file.zip",
		"s3://books.store/a":                  "https://s3.amazonaws.com/books.store/a",
		"webdavs://books.example.org/files/a": "https://books.example.org/files/a",
	} {
		in, err := m.Resolve(t.Context(), raw)
		if err != nil || len(in) != 1 || in[0].URL != want {
			t.Errorf("%s: %v %v", raw, in, err)
		}
	}
	for _, raw := range []string{"s3://a/", "s3://bucket/%2e%2e/x", "webdavs://user:pw@server/x", "https://example.org/file?X-Amz-Signature=secret", "file:///local", "s3://invalid:88/b"} {
		if _, err := m.Resolve(t.Context(), raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Resolve(ctx, "s3://bucket/a"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// RFC 1320, Appendix A.5.
func TestMD4Vectors(t *testing.T) {
	for msg, want := range map[string]string{
		"":                           "31d6cfe0d16ae931b73c59d7e0c089c0",
		"a":                          "bde52cb31de33e46245e05fbdbd6fb24",
		"abc":                        "a448017aaf21d8525fc10ae87aa6729d",
		"message digest":             "d9130a8164549fe818874806e1c7014b",
		"abcdefghijklmnopqrstuvwxyz": "d79e1c308aa5bbcdeea8ed63df412da9",
		"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789": "043f8582f241db351ce627e153e7f0e4",
		strings.Repeat("1234567890", 8):                                  "e33b4ddc9c38f2199c3e7b164fcc0536",
	} {
		got := md4sum([]byte(msg))
		if hex.EncodeToString(got[:]) != want {
			t.Fatalf("%q: %x", msg, got)
		}
	}
}

func TestED2KAuthorizedWebSource(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/abc":
			io.WriteString(w, "abc")
		case "/bad":
			io.WriteString(w, "abd")
		case "/redirect":
			http.Redirect(w, r, "/abc", http.StatusTemporaryRedirect)
		case "/extra":
			w.(http.Flusher).Flush()
			io.WriteString(w, "abcd")
		default:
			t.Errorf("unexpected source: %v", r.URL.Path)
		}
	}))
	defer srv.Close()
	m := newManager(t, t.TempDir(), srv.Client(), nil)
	const link = "ed2k://|file|a%20file.txt|3|A448017AAF21D8525FC10AE87AA6729D|"
	for _, invalid := range []string{link + "/", link + "/|sources,localhost:1234|/", link + "s=ftp://invalid/file|/", link + "s=" + srv.URL + "/abc?token=secret|/", strings.Replace(link, "a%20file.txt", "..%2Fx", 1) + "s=" + srv.URL + "/abc|/", strings.Replace(link, "|3|", "|335544320|", 1) + "s=" + srv.URL + "/abc|/"} {
		if got, err := m.Resolve(t.Context(), invalid); err == nil || got != nil {
			t.Fatal("unverifiable source accepted")
		}
	}
	if requests.Load() != 0 {
		t.Fatal("contacted unauthorized endpoint")
	}
	for _, bad := range []string{"/bad", "/extra", "/redirect"} {
		if got, err := m.Resolve(t.Context(), link+"s="+srv.URL+bad+"|/"); err == nil || got != nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if requests.Load() != 3 {
		t.Fatal("unexpected follow-up request")
	}
	in, err := m.Resolve(t.Context(), link+"s="+srv.URL+"/bad|s="+url.QueryEscape(srv.URL+"/abc")+"|/")
	if err != nil || len(in) != 1 || in[0].Name != "a file.txt" || !in[0].SameOriginOnly || in[0].URL != srv.URL+"/abc" || in[0].ExpectedSHA256 != fingerprint("abc") {
		t.Fatalf("%+v %v", in, err)
	}
	in[0].Directory = t.TempDir()
	if _, err := task.New(in[0]); err != nil {
		t.Fatalf("cannot create task: %v", err)
	}
}

func TestED2KParts(t *testing.T) {
	data := make([]byte, ed2kPart+1)
	data[ed2kPart] = 'a'
	first := md4sum(data[:ed2kPart])
	empty := md4sum(nil)
	withEmpty := md4sum(append(first[:], empty[:]...))
	if !matchesED2K(first[:], ed2kPart, first[:]) || !matchesED2K(first[:], ed2kPart, withEmpty[:]) || matchesED2K(first[:], ed2kPart-1, withEmpty[:]) {
		t.Fatal("bad exact-length final part behaviour")
	}
	last := md4sum([]byte("a"))
	root := md4sum(append(first[:], last[:]...))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(data) }))
	defer srv.Close()
	m := newManager(t, t.TempDir(), srv.Client(), nil)
	link := fmt.Sprintf("ed2k://|file|parts|%d|%x|s=%s/data|/", len(data), root, srv.URL)
	if in, err := m.Resolve(t.Context(), link); err != nil || len(in) != 1 || in[0].ExpectedSHA256 != fingerprint(string(data)) {
		t.Fatalf("invalid multipart result %v %v", in, err)
	}
}
