package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLANModuleStartupDoesNotOpenStoreOrListen(t *testing.T) {
	svc := &TaskService{}
	dir := t.TempDir()
	stop, err := svc.startLAN(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := svc.LANStatus(); got.State != "idle" {
		t.Fatalf("unexpected initial LAN state: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "lan.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("startup opened the LAN store: %v", err)
	}
	stop()
	stop()
	if _, err := svc.LANDevices(); err == nil {
		t.Fatal("closed LAN module remained available")
	}
}
