//go:build windows || linux || darwin

package httpengine

import (
	"context"
	"errors"
	"os"
	"testing"

	"downplus/internal/engine"
	"downplus/internal/task"
)

func TestReservationBeforeFirstWrite(t *testing.T) {
	data := contents(9<<20 + 37)
	const tag = `"same"`
	for _, tc := range []struct {
		name         string
		prefix       int
		known, split bool
	}{
		{"new", 0, false, false},
		{"segmented", 0, false, true},
		{"resume", 12345, true, false},
		{"size from 206", 12345, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, _ := server(t, data, tag)
			p := partial(t, url, data, tc.prefix, tag)
			p.Task.MaxConnections = 1
			if tc.split {
				p.Task.MaxConnections = 2
			}
			if !tc.known {
				p.Task.Total = -1
			}
			// Some volumes cannot reserve space. Probe a separate file so a
			// missing reservation in the engine itself cannot skip this test.
			probe, err := os.CreateTemp(p.Task.Directory, "probe")
			if err != nil {
				t.Fatal(err)
			}
			err = reserveFile(probe, 1<<20, 0)
			probe.Close()
			if errors.Is(err, errors.ErrUnsupported) {
				t.Skip("test volume does not support allocation")
			}
			if err != nil {
				t.Fatal(err)
			}

			// The first connection report is serialized before any worker can
			// write. Read the OS allocation on a second handle while it is live:
			// Windows may reclaim space beyond EOF on last close.
			var observed int64
			err = New().Run(t.Context(), p, func(ev engine.Progress) error {
				if ev.Downloaded != int64(tc.prefix) || len(ev.Blocks) != 0 || ev.Checkpoint != nil && ev.Checkpoint.Sealed {
					t.Errorf("reserved bytes became progress: %+v", ev)
				}
				if ev.Status != task.Downloading {
					return nil
				}
				if ev.Segmented != tc.split || ev.Total != int64(len(data)) {
					t.Errorf("unexpected first report: %+v", ev)
				}
				f, err := os.Open(p.Task.Partial())
				if err != nil {
					return err
				}
				defer f.Close()
				st, err := f.Stat()
				if err != nil {
					return err
				}
				observed = allocatedBytes(f, st)
				if st.Size() != int64(tc.prefix) {
					t.Errorf("reservation changed EOF from %d to %d", tc.prefix, st.Size())
				}
				return context.Canceled
			})
			if !errors.Is(err, context.Canceled) || observed < int64(len(data)) {
				t.Fatalf("reserved %d, want at least %d, err=%v", observed, len(data), err)
			}
			checkFile(t, p.Task.Partial(), data[:tc.prefix])
			if _, err := os.Stat(p.Task.Path()); !os.IsNotExist(err) {
				t.Fatalf("published on reservation: %v", err)
			}
			if err := run(p); err != nil {
				t.Fatal(err)
			}
			checkFile(t, p.Task.Path(), data)
		})
	}
}
