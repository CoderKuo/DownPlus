package automation

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"downplus/internal/task"
)

func TestAutomationSites(t *testing.T) {
	base, dest, manual := t.TempDir(), t.TempDir(), t.TempDir()
	preset := Action{Directory: dest, MaxConnections: 64, SpeedLimit: 1024}
	c, err := (Config{Sites: []Rule{
		{Domain: "EXAMPLE.ORG.", Action: preset, Enabled: true},
		{Domain: "*.files.example.org", Action: Action{MaxConnections: 3}, Enabled: true},
		{Domain: "例子.测试", Action: Action{Priority: 0, SpeedLimit: 4096}, Enabled: true},
	}}).Normalize()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		url  string
		want Action
	}{
		{"https://ExaMple.org:443/data", preset},
		{"https://a.b.files.example.org/data", Action{Directory: base, MaxConnections: 3}},
		{"https://files.example.org/data", Action{Directory: base}},
		{"https://evilfiles.example.org/data", Action{Directory: base}},
		{"https://evil.example.org.net/example.org", Action{Directory: base}},
		{"https://xn--fsqu00a.xn--0zwm56d/data", Action{Directory: base, SpeedLimit: 4096}},
		{"sftp://example.org/data", Action{Directory: dest, SpeedLimit: 1024, MaxConnections: 8}},
	} {
		p, err := c.Evaluate(task.Input{URL: tc.url, Directory: base}, base, -1)
		if err != nil || p.Action != tc.want {
			t.Errorf("%q: got %+v, %v, want %+v", tc.url, p.Action, err, tc.want)
		}
	}
	p, err := c.Evaluate(task.Input{URL: "https://example.org/a", MaxConnections: 1, Directory: manual, SpeedLimit: 8192}, base, -1)
	if err != nil || p.Action != (Action{Directory: manual, MaxConnections: 1, SpeedLimit: 8192}) || !slices.Equal(p.Steps[0].Changes, []Change{{"connections", 0}, {"speed", 0}, {"directory", 0}}) {
		t.Fatalf("manual settings lost: %+v, %v", p, err)
	}
}

func TestAutomationRules(t *testing.T) {
	base, dest := t.TempDir(), t.TempDir()
	rules := []Rule{
		{Name: "off", Domain: "cdn.test", Action: Action{MaxConnections: 1}},
		{Name: "large archives", Enabled: true, Domain: "cdn.test", Extensions: []string{".ZIP", "zip", "Tar.Gz"}, MinBytes: 10, MaxBytes: 20, Action: Action{MaxConnections: 16, Priority: -1}},
		{Name: "other files", Enabled: true, Domain: "cdn.test", Action: Action{MaxConnections: 4, SpeedLimit: 2048}},
	}
	c, err := (Config{Rules: rules, Sites: []Rule{{Domain: "cdn.test", Enabled: true, Action: Action{SpeedLimit: 4096, Directory: dest}}}}).Normalize()
	if err != nil || !slices.Equal(c.Rules[1].Extensions, []string{"zip", "tar.gz"}) {
		t.Fatal("normalization", c.Rules, err)
	}
	rules[1].Extensions[0] = "mp3"
	rules[1].Enabled = false
	in := task.Input{URL: "https://cdn.test/view?token=private&ext=.zip", Name: "Data.tar.GZ", Priority: 1}
	for _, tc := range []struct {
		size        int64
		state       string
		connections int
	}{{-1, "unknown", 4}, {0, "size", 4}, {9, "size", 4}, {10, "matched", 16}, {20, "matched", 16}, {21, "size", 4}} {
		p, err := c.Evaluate(in, base, tc.size)
		if err != nil || p.Action != (Action{Directory: dest, SpeedLimit: 2048, MaxConnections: tc.connections, Priority: 1}) || len(p.Steps) != 4 || p.Steps[0].State != "disabled" || p.Steps[1].State != tc.state {
			t.Fatalf("%d: %+v, %v", tc.size, p, err)
		}
		if tc.connections == 16 && (!slices.Equal(p.Steps[1].Changes, []Change{{"connections", 2}, {"priority", 0}}) || p.Steps[2].Changes[0].Owner != 2 || p.Steps[3].Changes[0].Owner != 3) {
			t.Fatalf("incorrect conflict provenance: %+v", p.Steps)
		}
		b, _ := json.Marshal(p)
		if strings.Contains(string(b), "private") {
			t.Fatal("preview leaked source URL")
		}
	}
	in.Name = ""
	if p, err := c.Evaluate(in, base, 12); err != nil || p.Steps[1].State != "type" {
		t.Fatal("query affected type", p, err)
	}
	in.URL = "https://other.test/file.zip"
	if p, err := c.Evaluate(in, base, 12); err != nil || p.Steps[1].State != "domain" {
		t.Fatal("domain condition ignored", p, err)
	}
	in.URL = "https://cdn.test/file.ZIP"
	c.Rules[1], c.Rules[2] = c.Rules[2], c.Rules[1]
	if p, err := c.Evaluate(in, base, 12); err != nil || p.Action.MaxConnections != 4 || p.Steps[2].State != "matched" || p.Steps[2].Changes[0].Owner != 2 {
		t.Fatal("order ignored", p, err)
	}
}

func TestAutomationSchedule(t *testing.T) {
	c, err := (Config{Schedules: []Schedule{
		{Enabled: false, Weekdays: []int{0}, Start: "00:00", End: "23:59", SpeedLimit: 1024},
		{Enabled: true, Weekdays: []int{6, 0}, Start: "23:30", End: "02:00", SpeedLimit: 4096},
		{Enabled: true, Weekdays: []int{1}, Start: "01:00", End: "08:30", SpeedLimit: 0},
	}}).Normalize()
	if err != nil {
		t.Fatal(err)
	}
	loc := time.FixedZone("local", 5*3600+1800)
	for _, tc := range []struct{ day, hour, minute, want int }{
		{4, 23, 29, -1}, {4, 23, 30, 1}, {5, 0, 0, 1}, {5, 2, 0, -1}, {5, 23, 58, 1},
		{6, 0, 10, 1}, {6, 1, 59, 1}, {6, 2, 0, 2}, {6, 8, 29, 2}, {6, 8, 30, -1}, {6, 23, 31, -1}, {7, 0, 10, -1},
	} {
		now := time.Date(2025, 1, tc.day, tc.hour, tc.minute, 30, 0, loc)
		if got := c.ActiveSchedule(now); got != tc.want {
			t.Errorf("%v: got %d, want %d", now, got, tc.want)
		}
	}
}

func TestAutomationInvalid(t *testing.T) {
	for _, domain := range []string{"", "*", "*.*.test", "a..b", "a:443", "https://host", "host/path", "x@y.com", "*.127.0.0.1", "bad host", "-bad.test"} {
		if _, err := (Config{Sites: []Rule{{Domain: domain, Action: Action{SpeedLimit: 1024}}}}).Normalize(); err == nil {
			t.Errorf("accepted domain %q", domain)
		}
	}
	for _, a := range []Action{{}, {MaxConnections: 65}, {SpeedLimit: 1}, {Directory: filepath.Join("..", "tmp")}, {Priority: -2}} {
		if _, err := (Config{Rules: []Rule{{Name: "x", Domain: "a.test", Action: a}}}).Normalize(); err == nil {
			t.Errorf("accepted action %+v", a)
		}
	}
	for _, r := range []Rule{{Name: "none"}, {Name: "bad", MinBytes: 3, MaxBytes: 2}, {Name: "bad", Extensions: []string{"*.zip"}}, {Name: "bad", MinBytes: -1}, {Name: "bad", MaxBytes: 1 << 53}} {
		r.Action.Priority = 1
		if _, err := (Config{Rules: []Rule{r}}).Normalize(); err == nil {
			t.Errorf("accepted rule %+v", r)
		}
	}
	for _, win := range []Schedule{
		{Start: "08:00", End: "10:30"}, {Weekdays: []int{7}, Start: "08:00", End: "10:30"},
		{Weekdays: []int{0, 0}, Start: "08:00", End: "10:30"}, {Weekdays: []int{1}, Start: "8:00", End: "10:30"},
		{Weekdays: []int{1}, Start: "24:00", End: "10:30"}, {Weekdays: []int{1}, Start: "08:00", End: "08:00"},
		{Weekdays: []int{1}, Start: "08:00", End: "10:30", SpeedLimit: 1},
	} {
		if _, err := (Config{Schedules: []Schedule{win}}).Normalize(); err == nil {
			t.Errorf("accepted schedule %+v", win)
		}
	}
}
