package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLANExchangeBridgeLifecycle(t *testing.T) {
	svc := &TaskService{}
	dir := t.TempDir()
	stop, err := svc.startLAN(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	l := &svc.lan
	if l.store != nil || l.exchange != nil || l.pairing != nil || l.identity != nil {
		t.Fatal("LAN startup initialized state eagerly")
	}
	status, err := svc.LANExchangeStatus()
	if err != nil {
		t.Fatal(err)
	}
	if status.Active || status.Address != "" || status.Peer != "" || status.Library != "" || len(status.Items)+len(status.History) != 0 {
		t.Fatalf("unexpected default exchange status: %+v", status)
	}
	e := l.exchange
	if l.store == nil || e == nil || l.pairing != nil || l.identity != nil {
		t.Fatal("status should open the journal without loading an identity")
	}
	for range 2 {
		if err := svc.LANExchangeStop(); err != nil {
			t.Fatal(err)
		}
		if status, err := svc.LANExchangeStatus(); err != nil || status.Active || l.exchange != e {
			t.Fatalf("stop did not retain the inactive exchange: %+v, %v", status, err)
		}
	}
	stop()
	if l.exchange != nil || l.store != nil || !l.closed {
		t.Fatal("LAN shutdown retained exchange resources")
	}
	if _, err := e.Status(); err == nil {
		t.Fatal("detached exchange was not closed")
	}
	if _, err := svc.LANExchangeStatus(); err != errLANUnavailable {
		t.Fatalf("status after shutdown: %v", err)
	}
	if err := svc.LANExchangeStart("net", "fingerprint", "", 64); err != errLANUnavailable {
		t.Fatalf("start after shutdown: %v", err)
	}
}

func TestLANExchangeBridgeRejectsDisconnectedCalls(t *testing.T) {
	svc := &TaskService{}
	if err := svc.LANExchangeStart("net", "fingerprint", "", 64); err != errLANUnavailable {
		t.Fatalf("start before LAN initialization: %v", err)
	}
	stop, err := svc.startLAN(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	// No Wails app or OS keyring is needed to reject stale UI commands.
	calls := []struct {
		name string
		run  func() error
	}{
		{"send text", func() error { return svc.LANSendText("hello") }},
		{"copy text", func() error { return svc.LANDecideText("id", true) }},
		{"reject text", func() error { return svc.LANDecideText("id", false) }},
		{"send files", func() error { return svc.LANSendFiles(false) }},
		{"send directories", func() error { return svc.LANSendFiles(true) }},
		{"send task", func() error { return svc.LANSendTask("task") }},
		{"send sync", func() error { return svc.LANSendSync(true) }},
		{"preview", func() error { _, err := svc.LANPreview("id"); return err }},
		{"accept", func() error { return svc.LANAccept("id", nil, false) }},
		{"reply", func() error { return svc.LANAccept("id", nil, true) }},
		{"action", func() error { return svc.LANAction("id", "cancel") }},
		{"import task", func() error { return svc.LANImportTask("id") }},
		{"share library", func() error { return svc.LANShareLibrary(true) }},
		{"unshare library", func() error { return svc.LANShareLibrary(false) }},
		{"browse library", func() error { _, err := svc.LANBrowseLibrary(0); return err }},
		{"pull", func() error { return svc.LANPull("id") }},
	}
	for _, call := range calls {
		t.Run(call.name, func(t *testing.T) {
			if err := call.run(); err != errLANUnavailable {
				t.Fatalf("expected fixed unavailable error, got %v", err)
			}
		})
	}
	status, err := svc.LANExchangeStatus()
	if err != nil || status.Active || len(status.Items)+len(status.History) != 0 || svc.lan.pairing != nil || svc.lan.identity != nil {
		t.Fatalf("rejected commands changed LAN state: %+v, %v", status, err)
	}
}

func TestLANExchangeBridgeRedactsStoreErrors(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(dir, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := &TaskService{}
	stop, err := svc.startLAN(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if _, err := svc.LANExchangeStatus(); err != errLANUnavailable {
		t.Fatalf("expected a generic store error, got %v", err)
	}
}
