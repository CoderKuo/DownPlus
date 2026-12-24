package filecare

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanReportsContentDuplicatesAndExpectedHashWithoutWriting(t *testing.T) {
	dir := t.TempDir()
	one, two := filepath.Join(dir, "one.txt"), filepath.Join(dir, "two.txt")
	for _, path := range []string{one, two} {
		if err := os.WriteFile(path, []byte("same bytes"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	before, err := os.Stat(one)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("same bytes"))
	digest512 := sha512.Sum512([]byte("same bytes"))
	report, err := Scan(context.Background(), []Candidate{{TaskID: "one", Revision: 4, Path: one, ExpectedSHA256: hex.EncodeToString(digest[:]), ExpectedSHA512: hex.EncodeToString(digest512[:])}, {TaskID: "two", Revision: 8, Path: two}})
	if err != nil {
		t.Fatal(err)
	}
	if report.TotalBytes != 20 || len(report.Items) != 2 || len(report.Duplicates) != 1 || len(report.Duplicates[0]) != 2 {
		t.Fatalf("unexpected scan: %#v", report)
	}
	if report.Items[0].ExpectedMatch == nil || !*report.Items[0].ExpectedMatch || report.Items[0].SHA256 != hex.EncodeToString(digest[:]) || report.Items[0].SHA512 != hex.EncodeToString(digest512[:]) {
		t.Fatalf("expected hashes were not verified: %#v", report.Items[0])
	}
	if !report.Items[0].CanModify || report.Items[0].SuggestedName != "文档 - one.txt" || report.Items[0].Directory != dir {
		t.Fatalf("missing safe organization preview: %#v", report.Items[0])
	}
	mismatch, err := Scan(context.Background(), []Candidate{{TaskID: "bad", Revision: 1, Path: one, ExpectedSHA256: strings.Repeat("0", 64)}})
	if err != nil || len(mismatch.Items) != 1 || mismatch.Items[0].ExpectedMatch == nil || *mismatch.Items[0].ExpectedMatch || mismatch.Items[0].CanModify {
		t.Fatalf("expected hash mismatch should block modifications: %#v, %v", mismatch, err)
	}
	after, err := os.Stat(one)
	if err != nil {
		t.Fatal(err)
	}
	if !before.ModTime().Equal(after.ModTime()) || before.Size() != after.Size() {
		t.Fatal("scan changed source file metadata")
	}
}

func TestScanRejectsSymlinkAndHonorsCancellation(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	link := filepath.Join(dir, "link.txt")
	if err := os.WriteFile(target, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	report, err := Scan(context.Background(), []Candidate{{TaskID: "link", Revision: 1, Path: link}})
	if err != nil || len(report.Items) != 0 || report.Skipped != 1 {
		t.Fatalf("symlink should be reported as skipped: %#v, %v", report, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Scan(ctx, []Candidate{{TaskID: "target", Path: target}}); err != context.Canceled {
		t.Fatalf("cancellation not returned: %v", err)
	}
}
