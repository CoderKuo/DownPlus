package task

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestSources(t *testing.T) {
	h := strings.Repeat("01", 20)
	for raw, want := range map[string]string{
		h: "bt", "magnet:?xt=bad&xt=urn:btih:" + h: "bt", "torrent://" + h: "bt", "sftp://server/a": "sftp", "ftps://server:2121/a": "ftps", "ftp://server/a": "ftp",
		"https://host/a.mpd?t=2": "media", "https://host/a.M3U8": "media", "ipfs://Qm" + strings.Repeat("a", 44) + "/pkg.zip": "http", "thunder://" + base64.StdEncoding.EncodeToString([]byte("AAhttps://host/a?value=1ZZ")): "http",
	} {
		x, err := New(Input{URL: raw, Directory: t.TempDir()})
		if err != nil || Protocol(x.URL) != want || !validName(x.Name) {
			t.Errorf("%s: %+v %v", raw, x, err)
		}
	}
	for _, raw := range []string{"ftp://abc:pass@server/a", "ftp://server/a%0d%0aX", "magnet:?xt=urn:btih:abc", "ipfs://Qm" + strings.Repeat("a", 44) + "/%2e%2e/file", "https://host:65536/file", "torrent://" + h + "/x", "thunder://AA", "file:///C:/data", "sftp://server/"} {
		if _, err := ParseSource(raw); err == nil {
			t.Error("invalid URL accepted", raw)
		}
	}
	if _, err := ParseURL("ftp://host/a"); err == nil {
		t.Fatal("legacy HTTP validator broadened")
	}
}
