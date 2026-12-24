package metrics

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"downplus/internal/task"
)

func testTask(id string, status task.Status, revision, downloaded, created int64) task.Task {
	return task.Task{ID: id, Status: status, Revision: revision, Downloaded: downloaded, CreatedAt: created}
}

func openTest(t *testing.T, now time.Time, initial ...task.Task) *Tracker {
	t.Helper()
	dir := t.TempDir()
	m, err := Open(dir, now, 10, initial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m
}

func dayReport(t *testing.T, m *Tracker, now time.Time) Report {
	t.Helper()
	r, err := m.Report(now, 7)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestObserveDeduplicatesRevisionAndCountsOnlyPositiveDeltas(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.FixedZone("local", -8*60*60))
	m := openTest(t, now)
	m.Observe(now, 11, []task.Task{testTask("a", task.Downloading, 2, 100, now.UnixMilli())}, nil)
	m.Observe(now.Add(time.Second), 11, []task.Task{testTask("a", task.Downloading, 2, 200, now.UnixMilli())}, nil)
	m.Observe(now.Add(2*time.Second), 12, []task.Task{testTask("a", task.Downloading, 3, 350, now.UnixMilli())}, nil)
	m.Observe(now.Add(3*time.Second), 13, []task.Task{testTask("a", task.Downloading, 4, 300, now.UnixMilli())}, nil)
	r := dayReport(t, m, now)
	if r.Total.Bytes != 350 {
		t.Fatalf("bytes = %d, want 350", r.Total.Bytes)
	}
}

func TestStartupInventoryIsSeparateFromObservedTraffic(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	initial := testTask("old", task.Paused, 7, 900, now.Add(-24*time.Hour).UnixMilli())
	m := openTest(t, now, initial)
	m.Observe(now.Add(time.Minute), 11, []task.Task{testTask("old", task.Downloading, 8, 1000, initial.CreatedAt)}, nil)
	r := dayReport(t, m, now.Add(time.Minute))
	if r.Total.Bytes != 100 {
		t.Fatalf("bytes = %d, want 100", r.Total.Bytes)
	}
}

func TestOutcomesAreCountedOnceAndRetryCanFailAgain(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	m := openTest(t, now)
	m.Observe(now, 11, []task.Task{
		testTask("success", task.Downloading, 1, 0, now.UnixMilli()),
		testTask("retry", task.Downloading, 1, 0, now.UnixMilli()),
	}, nil)
	m.Observe(now.Add(time.Second), 12, []task.Task{
		testTask("success", task.Completed, 2, 100, now.UnixMilli()),
		testTask("retry", task.Failed, 2, 20, now.UnixMilli()),
	}, nil)
	m.Observe(now.Add(2*time.Second), 13, []task.Task{
		testTask("success", task.Completed, 3, 100, now.UnixMilli()),
		testTask("retry", task.Downloading, 3, 20, now.UnixMilli()),
	}, nil)
	m.Observe(now.Add(3*time.Second), 14, []task.Task{testTask("retry", task.Failed, 4, 20, now.UnixMilli())}, nil)
	r := dayReport(t, m, now)
	if r.Total.Successes != 1 || r.Total.Failures != 2 || r.Total.SuccessRate == nil || *r.Total.SuccessRate != 1.0/3.0 {
		t.Fatalf("outcomes = %#v", r.Total)
	}
}

func TestRatesDoNotCrossDayAndReportDoesNotInventEmptyDays(t *testing.T) {
	dayOne := time.Date(2026, 12, 12, 23, 59, 59, 0, time.UTC)
	dayTwo := dayOne.Add(2 * time.Second)
	m := openTest(t, dayOne)
	m.Observe(dayOne, 11, []task.Task{testTask("a", task.Downloading, 1, 10, dayOne.UnixMilli())}, nil)
	sample := testTask("a", task.Downloading, 2, 20, dayOne.UnixMilli())
	sample.Speed = 100
	m.Observe(dayTwo, 12, []task.Task{sample}, nil)
	r := dayReport(t, m, dayTwo)
	if len(r.Days) != 2 || r.Days[0].Date != dayTwo.Format(time.DateOnly) || r.Days[1].Date != dayOne.Format(time.DateOnly) {
		t.Fatalf("days = %#v", r.Days)
	}
	if r.Days[0].Average == nil || *r.Days[0].Average != 100 || r.Days[1].Average != nil {
		t.Fatalf("averages = %#v, %#v", r.Days[0].Average, r.Days[1].Average)
	}
}

func TestSpeedsExcludePausedRemovedAndExpiredRates(t *testing.T) {
	now := time.Date(2026, 12, 12, 23, 59, 55, 0, time.UTC)
	m := openTest(t, now)
	a := task.Task{ID: "a", Status: task.Downloading, Speed: 100, Downloaded: 20, Revision: 1}
	b := task.Task{ID: "b", Status: task.Downloading, Speed: 200, Downloaded: 40, Revision: 1}
	m.Observe(now, 11, []task.Task{a, b}, nil) // 300
	a.Revision, a.Status, a.Downloaded = 2, task.Paused, 15
	b.Revision, b.Speed, b.Downloaded = 2, 150, 50
	m.Observe(now.Add(time.Second/4), 12, []task.Task{a, b}, nil) // 150
	a.Revision, a.Status, a.Downloaded = 3, task.Downloading, 20
	m.Observe(now.Add(time.Second/2), 13, []task.Task{a}, []string{"b"}) // 100
	m.Observe(now.Add(time.Second/2), 14, []task.Task{a}, nil)           // unchanged revision
	c := task.Task{ID: "c", Status: task.Downloading, Speed: 50, Downloaded: 10, Revision: 1}
	m.Observe(now.Add(4750*time.Millisecond), 15, []task.Task{c}, nil) // 50, a expired
	a.Revision, a.Speed, a.Downloaded = 4, 400, 25
	tomorrow := now.Add(5 * time.Second)
	m.Observe(tomorrow, 16, []task.Task{a}, nil) // 400, c yesterday
	r := dayReport(t, m, tomorrow)
	if len(r.Days) != 2 || *r.Days[0].Average != 400 || *r.Days[1].Average != 150 ||
		*r.Total.Average != 200 || *r.Total.Peak != 400 || r.Total.Bytes != 85 || r.Total.SuccessRate != nil {
		t.Fatalf("incorrect samples, bytes or outcomes: %+v", r)
	}
}

func TestOnlyObservedOutcomesAndDates(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	done := task.Task{ID: "prior", Revision: 1, Status: task.Completed, Downloaded: 500}
	m := openTest(t, now, done)
	done.Revision++
	m.Observe(now, 11, []task.Task{done, {ID: "cancel", Status: task.Cancelled},
		{ID: "blocked", Status: task.NeedsAction}, {ID: "waiting", Status: task.RetryWait},
		{ID: "imported", Status: task.Paused, Downloaded: 500}}, nil)
	if r := dayReport(t, m, now); len(r.Days) != 0 || r.Total != (Summary{}) {
		t.Fatalf("unexpected historical totals: %+v", r)
	}
	m.Observe(now, 12, []task.Task{{ID: "imported", Status: task.Seeding, Downloaded: 510}}, nil)
	m.Observe(now, 13, []task.Task{{ID: "imported", Status: task.Pausing, Downloaded: 510}}, nil)
	m.Observe(now, 14, []task.Task{{ID: "imported", Status: task.Completed, Downloaded: 510}}, nil)
	m.Observe(now, 15, []task.Task{{ID: "imported", Status: task.Completed, Downloaded: 510, Trashed: true}}, nil)
	m.Observe(now, 16, []task.Task{{ID: "imported", Status: task.Completed, Downloaded: 510}}, nil)
	r := dayReport(t, m, now)
	if len(r.Days) != 1 || r.Total.Bytes != 10 || r.Total.Successes != 1 || r.Total.Failures != 0 || r.Total.Peak != nil {
		t.Fatalf("unexpected result: %+v", r)
	}
	for _, days := range []int{0, -1, 91} {
		if _, err := m.Report(now, days); err == nil {
			t.Errorf("accepted period: %d", days)
		}
	}
}

func TestUnreadableHistoryIsNotReplacedWithAnEmptyReport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "metrics.db")
	invalid := []byte("not a database")
	if err := os.WriteFile(path, invalid, 0600); err != nil {
		t.Fatal(err)
	}
	if m, err := Open(dir, time.Now(), 0, nil); err == nil {
		m.Close()
		t.Fatal("corrupt storage accepted as an empty history")
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, invalid) {
		t.Fatal("original data was lost")
	}
}

func TestRestartLoadsDailyCountersWithoutRecountingSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	m, err := Open(filepath.Clean(dir), now, 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.Observe(now, 11, []task.Task{testTask("a", task.Downloading, 1, 80, now.UnixMilli())}, nil)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m, err = Open(dir, now.Add(time.Hour), 20, []task.Task{testTask("a", task.Downloading, 1, 80, now.UnixMilli())})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	r := dayReport(t, m, now.Add(time.Hour))
	if r.Total.Bytes != 80 {
		t.Fatalf("bytes = %d, want 80", r.Total.Bytes)
	}
	if _, err := os.Stat(filepath.Join(dir, "metrics.db")); err != nil {
		t.Fatal(err)
	}
}

func TestRestartRetainsHighWaterAcrossCheckpointRollbackWithoutSensitiveData(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 12, 23, 55, 0, 0, time.FixedZone("local", 8*3600))
	m, err := Open(dir, now, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	x := testTask("private-task-id", task.Downloading, 15, 120, now.UnixMilli())
	x.URL, x.Name = "https://example.org/file?token=secret-value", "private-file-name"
	x.Speed = 130
	m.Observe(now, 1, []task.Task{x}, nil)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "metrics.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{x.ID, x.Name, "secret-value", "example.org"} {
		if bytes.Contains(data, []byte(text)) {
			t.Fatal("unexpected task information in metrics.db")
		}
	}

	// A previous live count was ahead of the last durable checkpoint. Neither
	// that progress nor the old sample should be counted again today.
	now = now.Add(10 * time.Minute)
	x.Status, x.Downloaded, x.Revision, x.Speed = task.Paused, 70, 8, 0
	m, err = Open(dir, now, 0, []task.Task{x})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	x.Status, x.Downloaded, x.Revision = task.Downloading, 120, 9
	m.Observe(now, 1, []task.Task{x}, nil)
	x.Status, x.Downloaded, x.Revision = task.Completed, 140, 10
	m.Observe(now, 2, []task.Task{x}, nil)
	r := dayReport(t, m, now)
	if len(r.Days) != 2 || r.Days[0].Bytes != 20 || r.Days[0].Average != nil || r.Total.Bytes != 140 || r.Total.Successes != 1 || r.Total.Peak == nil || *r.Total.Peak != 130 {
		t.Fatalf("unexpected restart report: %+v", r)
	}
}
