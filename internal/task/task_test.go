package task

import (
	"encoding/json"
	"testing"
)

func TestTransferOptions(t *testing.T) {
	in := Input{URL: "https://example.test/a", Directory: t.TempDir()}
	for _, tc := range []struct {
		bps   int64
		valid bool
	}{
		{-1, false}, {0, true}, {1, false}, {1023, false}, {1024, true},
		{10737418240, true}, {10737418241, false},
	} {
		in.SpeedLimit = tc.bps
		got, err := New(in)
		if ValidSpeedLimit(tc.bps) != tc.valid || (err == nil) != tc.valid || tc.valid && got.SpeedLimit != tc.bps {
			t.Errorf("speed limit %d: got %d, err %v", tc.bps, got.SpeedLimit, err)
		}
	}
	in.SpeedLimit = 0
	for _, n := range []int{-1, 0, 1, 8, 9, 16, 32, 64, 65} {
		in.MaxConnections = n
		got, err := New(in)
		valid := n >= 0 && n <= 64
		if (err == nil) != valid || valid && got.MaxConnections != n {
			t.Errorf("max connections %d: got %d, err %v", n, got.MaxConnections, err)
		}
	}
}

func TestExtendedConnectionsHTTPOnly(t *testing.T) {
	for _, url := range []string{"ftp://example.test/file", "sftp://example.test/file", "ftps://example.test/file", "https://example.test/a.m3u8", "https://example.test/a.mpd", "magnet:?xt=urn:btih:0123456789012345678901234567890123456789"} {
		in := Input{URL: url, Directory: t.TempDir(), MaxConnections: 8}
		if _, err := New(in); err != nil {
			t.Errorf("%s rejected original limit: %v", url, err)
		}
		in.MaxConnections = 16
		if _, err := New(in); err == nil {
			t.Errorf("%s accepted HTTP-only limit", url)
		}
	}
}

func TestTransferJSONDefaults(t *testing.T) {
	var old Task
	if err := json.Unmarshal([]byte(`{"id":"old","status":"paused"}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.SpeedLimit != 0 || old.MaxConnections != 0 || old.Connections != 0 || old.Segmented || old.Checkpoint.Sparse {
		t.Fatal("legacy defaults changed")
	}
	data, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["speedLimit"] != float64(0) || fields["maxConnections"] != float64(0) || fields["connections"] != float64(0) || fields["segmented"] != false {
		t.Fatal("missing transfer fields:", fields)
	}
}
