package runtimeapp

import (
	"bytes"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strconv"
	"testing"
	"time"

	httpengine "downplus/internal/engine/http"
	"downplus/internal/task"
)

// Use only on the designated test network. The operator supplies the address
// of a static Range server and the independently measured available bandwidth.
// Its /downplus-512m.bin must be 512 MiB of zeros. No credentials or redirects.
func TestLANThroughput(t *testing.T) {
	address := os.Getenv("DOWNPLUS_LAN_ADDR")
	if address == "" {
		t.Skip("set DOWNPLUS_LAN_ADDR=private-IP:port and DOWNPLUS_LAN_MBPS on the test rig")
	}
	peer, err := netip.ParseAddrPort(address)
	if err != nil || !peer.Addr().IsPrivate() || peer.Addr().Zone() != "" || peer.Port() == 0 {
		t.Fatal("expected the private IP and port of the dedicated test server")
	}
	available, err := strconv.Atoi(os.Getenv("DOWNPLUS_LAN_MBPS"))
	if err != nil || available <= 0 || available > 1000 {
		t.Fatal("expected independently measured available bandwidth in Mbit/s on the 1 Gbit/s link")
	}
	speed := measureTransfer(t, "http://"+peer.String()+"/downplus-512m.bin", 512<<20)
	ratio := speed / float64(available)
	t.Logf("%.2f Mbit/s, %.1f%% of %d Mbit/s available", speed, 100*ratio, available)
	if ratio < 0.9 {
		t.Error("less than 90% of available bandwidth")
	}
}

// Keep accidental wrong fixtures (including unbounded chunked responses)
// out of the benchmark's temporary directory.
type sizedFixture struct {
	*http.Transport
	size int64
}

func (f sizedFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := f.Transport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.ContentLength <= 0 || resp.ContentLength > f.size || (req.Header.Get("Range") == "" && resp.ContentLength != f.size) {
		resp.Body.Close()
		return nil, io.ErrUnexpectedEOF
	}
	return resp, nil
}

func measureTransfer(t *testing.T, url string, size int64) float64 {
	t.Helper()
	eng := httpengine.New()
	transport := eng.Client.Transport.(*http.Transport)
	transport.Proxy = nil // This benchmark measures only the direct lab link.
	eng.Client.Transport = sizedFixture{transport, size}
	eng.Client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	a, err := Open(t.TempDir(), t.TempDir(), eng.Client, eng, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	start := time.Now()
	if err := a.Create(task.Input{URL: url, Name: "fixture.bin"}); err != nil {
		t.Fatal(err)
	}
	x := waitForDownload(t, a, a.List().Tasks[0].ID)
	elapsed := time.Since(start)
	if !x.Segmented || x.Downloaded != size || !x.Checkpoint.Sealed {
		t.Fatal("expected a complete, segmented fixture")
	}
	// Check the actual saved bytes outside the timed interval.
	file, err := os.Open(x.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	h, zeros := sha256.New(), sha256.New()
	block := make([]byte, 64<<10)
	for left := size; left > 0; left -= int64(len(block)) {
		zeros.Write(block[:min(left, int64(len(block)))])
	}
	if n, err := io.Copy(h, file); err != nil || n != size || !bytes.Equal(h.Sum(nil), zeros.Sum(nil)) {
		t.Fatal("unexpected test file content")
	}
	return float64(size) * 8 / elapsed.Seconds() / 1e6
}

func TestBandwidthFixture(t *testing.T) {
	data := make([]byte, 16<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"fixture"`)
		http.ServeContent(w, r, "fixture.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	if measureTransfer(t, srv.URL+"/fixture.bin", int64(len(data))) <= 0 {
		t.Fatal("missing measurement")
	}
}
