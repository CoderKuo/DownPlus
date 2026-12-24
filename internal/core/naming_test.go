package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

func TestNamingDuplicatesLocalHistoryAndBatch(t *testing.T) {
	dir := t.TempDir()
	m := openManager(t, dir)
	hash := strings.Repeat("ab", 32)
	must(t, m.Create(task.Input{URL: "https://EXAMPLE.test:443/a?sig=private", Name: "original.txt", ExpectedSHA256: hash, StartPaused: true}))
	history := m.List().Tasks[0]
	must(t, m.Trash(history.ID))
	local := filepath.Join(dir, "local.txt")
	must(t, os.WriteFile(local, []byte("keep"), 0600))
	must(t, os.Mkdir(filepath.Join(dir, "local (1).txt"), 0700))
	inputs := []task.Input{
		{URL: "https://example.test/a?sig=private#part", Name: "other.txt"},
		{URL: "https://example.test/a?sig=different", Name: "fresh.txt"},
		{URL: "https://other.test/file", ExpectedSHA256: hash},
		{URL: "https://other.test/Original.txt"},
		{URL: "https://other.test/local.txt"},
		{URL: "https://mirror.test/both.txt"},
		{URL: "https://other.test/BOTH.txt"},
	}
	hits, err := m.CheckDuplicates(inputs)
	must(t, err)
	if len(hits) != 5 || hits[0].Index != 0 || hits[0].Reason != "url" || hits[0].HistoryID != history.ID || hits[0].Suggested != "other.txt" ||
		hits[1].Index != 2 || hits[1].Reason != "digest" || hits[2].Reason != "reserved" || hits[2].Suggested != "Original (1).txt" ||
		!hits[3].Local || hits[3].Suggested != "local (2).txt" || hits[4].Reason != "batch" || hits[4].Index != 6 {
		t.Fatalf("incorrect hints: %+v", hits)
	}
	data, err := json.Marshal(hits)
	must(t, err)
	if strings.Contains(string(data), "private") || strings.Contains(string(data), hash) || strings.Contains(string(data), "example.test") {
		t.Fatal("history details escaped the lookup")
	}
	if len(m.List().Tasks) != 1 || inputs[4].Name != "" {
		t.Fatal("preview changed input or created tasks")
	}
	// A different program can claim the suggested name before confirmation.
	path := filepath.Join(dir, hits[3].Suggested)
	must(t, os.WriteFile(path, []byte("keep"), 0600))
	inputs[4].Name, inputs[4].StartPaused = hits[3].Suggested, true
	must(t, m.Create(inputs[4]))
	for _, name := range []string{local, path} {
		b, err := os.ReadFile(name)
		if err != nil || string(b) != "keep" {
			t.Fatal("overwrote a local file")
		}
	}
	for _, item := range m.List().Tasks {
		if item.ID != history.ID && item.Name == hits[3].Suggested {
			t.Fatal("created task for an occupied target")
		}
	}
}

func TestNamingSuggestionsRespectOtherDestinations(t *testing.T) {
	dir := t.TempDir()
	m := openManager(t, dir)
	must(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("keep"), 0600))
	hits, err := m.CheckDuplicates([]task.Input{{URL: "https://example.test/a.txt"}, {URL: "https://example.test/b", Name: "a (1).txt"}})
	must(t, err)
	if len(hits) != 1 || !hits[0].Local || hits[0].Suggested != "a (2).txt" {
		t.Fatal("suggestion took an unrelated destination", hits)
	}
}

func TestNamingDuplicateBTIdentity(t *testing.T) {
	m := openManager(t, t.TempDir())
	hash := strings.Repeat("ab", 20)
	must(t, m.Create(task.Input{URL: "torrent://" + hash, StartPaused: true}))
	hits, err := m.CheckDuplicates([]task.Input{{URL: "magnet:?xt=urn:btih:" + hash + "&dn=other&tr=private"}})
	must(t, err)
	if len(hits) != 1 || hits[0].Reason != "url" || hits[0].Name != "other" {
		t.Fatal(hits)
	}
}

func namingPair(t *testing.T) (*Manager, []string, RenameRule) {
	t.Helper()
	m := openManager(t, t.TempDir())
	must(t, m.CreateBatch([]task.Input{
		{URL: "https://example.test/img1", Name: "IMG_01.png", StartPaused: true},
		{URL: "https://example.test/img2", Name: "IMG_{n}.png", StartPaused: true},
	}))
	items := m.List().Tasks
	if items[0].Name != "IMG_01.png" {
		items[0], items[1] = items[1], items[0]
	}
	rule := RenameRule{Template: "{date}-{n}_{name}{ext}", Pattern: `^IMG_(.+)$`, Replacement: "Photo $1", Start: 99, Digits: 3, Date: "2024-02-29"}
	return m, []string{items[0].ID, items[1].ID}, rule
}

func TestNamingRenamePreviewAndCommit(t *testing.T) {
	m, ids, rule := namingPair(t)
	first, err := m.Get(ids[0])
	must(t, err)
	must(t, os.WriteFile(first.Partial(), []byte("half"), 0600))
	preview, err := m.PreviewRename(ids, rule)
	must(t, err)
	if preview[0].After != "2024-02-29-099_Photo 01.png" || preview[1].After != "2024-02-29-100_Photo {n}.png" {
		t.Fatalf("regex/number/template/date: %+v", preview)
	}
	if current, _ := m.Get(first.ID); current.Name != first.Name || current.Revision != first.Revision {
		t.Fatal("preview mutated record")
	}
	result, err := m.RenameBatch(rule, preview)
	must(t, err)
	if len(result.Renamed) != 2 || result.Failed != "" {
		t.Fatal(result)
	}
	for i, id := range ids {
		item, err := m.Get(id)
		must(t, err)
		if item.Name != preview[i].After || item.Status != task.Paused || i == 0 && item.Partial() != first.Partial() {
			t.Fatal("rename did not preserve original partial or status")
		}
	}
	if err := m.renameAtRevision(first.ID, "stale", first.Revision, ""); !errors.Is(err, errRenameStale) {
		t.Fatal("stale preview was accepted", err)
	}
}

func TestNamingRejectConflictsBeforeFirstRename(t *testing.T) {
	m, ids, rule := namingPair(t)
	original, _ := m.Get(ids[0])
	same := rule
	same.Template = "same{ext}"
	rows, err := m.PreviewRename(ids, same)
	must(t, err)
	if rows[0].Problem != "duplicate" || rows[1].Problem != "duplicate" {
		t.Fatal(rows)
	}
	if result, err := m.RenameBatch(same, rows); err != nil || result.Problem != "duplicate" || len(result.Renamed) != 0 {
		t.Fatal(result, err)
	}
	rows, err = m.PreviewRename(ids, rule)
	must(t, err)
	blocked := filepath.Join(original.Directory, rows[1].After)
	must(t, os.WriteFile(blocked, []byte("keep"), 0600))
	result, err := m.RenameBatch(rule, rows)
	must(t, err)
	if result.Failed != ids[1] || result.Problem != "occupied" || len(result.Renamed) != 0 {
		t.Fatal(result)
	}
	if b, err := os.ReadFile(blocked); err != nil || string(b) != "keep" {
		t.Fatal("destination overwritten")
	}
	must(t, os.Remove(blocked))
	must(t, m.Rename(ids[1], "external.png"))
	result, err = m.RenameBatch(rule, rows)
	must(t, err)
	if result.Failed != ids[1] || result.Problem != "changed" || len(result.Renamed) != 0 {
		t.Fatal(result)
	}
	if item, _ := m.Get(ids[0]); item.Name != original.Name || item.Revision != original.Revision {
		t.Fatal("first task changed despite a conflict in a later item")
	}
}

func TestNamingRejectInvalidAndUnavailable(t *testing.T) {
	m, ids, rule := namingPair(t)
	bad := rule
	bad.Pattern = "("
	if _, err := m.PreviewRename(ids, bad); err != ErrRenamePattern {
		t.Fatal("expected invalid pattern", err)
	}
	bad = rule
	bad.Date = "2023-02-29"
	if _, err := m.PreviewRename(ids, bad); err != ErrRenameTemplate {
		t.Fatal("expected invalid date", err)
	}
	bad = rule
	bad.Template = "{unknown}"
	if _, err := m.PreviewRename(ids, bad); err != ErrRenameTemplate {
		t.Fatal("expected invalid template", err)
	}
	if _, err := m.PreviewRename([]string{ids[0], ids[0]}, rule); err != ErrRenameCount {
		t.Fatal("accepted duplicate IDs", err)
	}
	must(t, m.Trash(ids[1]))
	bad.Template = "../{name}"
	rows, err := m.PreviewRename(ids, bad)
	must(t, err)
	if rows[0].Problem != "invalid" || rows[1].Problem != "missing" {
		t.Fatal(rows)
	}
	bad.Template = "IMG_{n}.png"
	bad.Start, bad.Digits = 1, 2
	rows, err = m.PreviewRename([]string{ids[0]}, bad)
	must(t, err)
	if rows[0].After != rows[0].Before || rows[0].Problem != "" {
		t.Fatal(rows)
	}
}

func TestNamingRejectBusyBTReservedAndModifiedPreview(t *testing.T) {
	m, ids, rule := namingPair(t)
	must(t, m.Create(task.Input{URL: "torrent://" + strings.Repeat("12", 20), StartPaused: true}))
	must(t, m.Create(task.Input{URL: "https://example.test/later", StartAt: 4102444800000}))
	var btID, scheduledID string
	for _, item := range m.List().Tasks {
		if task.Protocol(item.URL) == "bt" {
			btID = item.ID
		} else if item.Status == task.Scheduled {
			scheduledID = item.ID
		}
	}
	rows, err := m.PreviewRename([]string{btID, scheduledID}, rule)
	must(t, err)
	if rows[0].Problem != "bt" || rows[1].Problem != "busy" {
		t.Fatal("cannot change a torrent directory or scheduled task", rows)
	}
	original, _ := m.Get(ids[0])
	reserved := rule
	reserved.Template = filepath.Base(original.Partial())
	rows, err = m.PreviewRename(ids[1:], reserved)
	must(t, err)
	if rows[0].Problem != "occupied" {
		t.Fatal("partial name not protected", rows)
	}
	rows, err = m.PreviewRename(ids, rule)
	must(t, err)
	rows[1].After = "different.txt"
	result, err := m.RenameBatch(rule, rows)
	must(t, err)
	if result.Problem != "changed" || len(result.Renamed) != 0 {
		t.Fatal("unconfirmed change accepted", result)
	}
}

func TestNamingBatchVerifiesOwnershipEvenForMatchingMetadata(t *testing.T) {
	m, ids, rule := namingPair(t)
	for _, id := range ids {
		item, _ := m.Get(id)
		data := []byte("original")
		must(t, os.WriteFile(item.Path(), data, 0600))
		info, err := os.Stat(item.Path())
		must(t, err)
		item.Status, item.Total, item.Downloaded = task.Completed, info.Size(), info.Size()
		item.Checkpoint = task.Checkpoint{Sealed: true, ModTime: info.ModTime().UnixNano()}
		m.mu.Lock()
		err = m.persist(m.items[id], item, task.Block{Length: info.Size(), Hash: blake3.Sum256(data)})
		m.mu.Unlock()
		must(t, err)
	}
	rows, err := m.PreviewRename(ids, rule)
	must(t, err)
	second, _ := m.Get(ids[1])
	info, err := os.Stat(second.Path())
	must(t, err)
	must(t, os.WriteFile(second.Path(), []byte("replaced"), 0600))
	must(t, os.Chtimes(second.Path(), info.ModTime(), info.ModTime()))
	result, err := m.RenameBatch(rule, rows)
	must(t, err)
	if result.Failed != ids[1] || result.Problem != "file" || len(result.Renamed) != 1 || result.Renamed[0] != ids[0] {
		t.Fatal("did not report verified prefix", result)
	}
	if b, err := os.ReadFile(second.Path()); err != nil || string(b) != "replaced" {
		t.Fatal("moved a replacement file")
	}
	if b, err := os.ReadFile(filepath.Join(second.Directory, rows[0].After)); err != nil || string(b) != "original" {
		t.Fatal("verified rename lost content", err)
	}
}
