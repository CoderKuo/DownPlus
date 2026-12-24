package foldersync

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"
)

var (
	ErrRules = errors.New("cannot read or save sync rules")
	ErrRule  = errors.New("invalid sync rule")
)

const maxRules = 32

type Rule struct {
	ID        string `json:"id"`
	Source    string `json:"source"`
	Target    string `json:"target"`
	Recursive bool   `json:"recursive"`
	Minutes   int    `json:"minutes"`
	Next      int64  `json:"next"`
	Last      int64  `json:"last"`
	Failed    bool   `json:"failed"`
	Result    Report `json:"result"`
}

func validMinutes(n int) bool { return n == 0 || n == 15 || n == 60 || n == 360 || n == 1440 }

func (r *Rule) schedule(now time.Time, minutes int) {
	r.Minutes = minutes
	r.Next = 0
	if minutes != 0 {
		r.Next = now.Add(time.Duration(minutes) * time.Minute).UnixMilli()
	}
}

type Store struct {
	Dir string
	Now func() time.Time
}

func (s Store) path() string { return filepath.Join(s.Dir, "folder-sync.json") }

func (s Store) List() ([]Rule, error) {
	info, err := os.Lstat(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return []Rule{}, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return nil, ErrRules
	}
	data, err := os.ReadFile(s.path())
	var rules []Rule
	if err != nil || json.Unmarshal(data, &rules) != nil || rules == nil || len(rules) > maxRules {
		return nil, ErrRules
	}
	ids := make(map[string]bool)
	for _, r := range rules {
		if r.ID == "" || ids[r.ID] || !validPath(r.Source) || !validPath(r.Target) || !validMinutes(r.Minutes) ||
			(r.Minutes > 0) != (r.Next > 0) || r.Last < 0 || r.Next < 0 || max(r.Next, r.Last) > 253402300799999 {
			return nil, ErrRules
		}
		ids[r.ID] = true
	}
	return rules, nil
}

func (s Store) save(rules []Rule) error {
	data, err := json.Marshal(rules)
	if err != nil || len(data) > 4<<20 {
		return ErrRules
	}
	f, err := os.CreateTemp(s.Dir, ".folder-sync-*")
	if err != nil {
		return ErrRules
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = os.Rename(f.Name(), s.path())
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return ErrRules
	}
	return nil
}

// Do not allow a second rule to feed files back into a source tree. Compare
// directory identities, including ancestors, to catch mapped-drive aliases.
func (s Store) check(rule Rule, rules []Rule) error {
	src, err := ancestors(rule.Source)
	if err != nil {
		return err
	}
	dst, err := ancestors(rule.Target)
	if err != nil {
		return err
	}
	if overlaps(src, dst) {
		return ErrOverlap
	}
	// A sync must not write rules or export the application's private data.
	dataPath, err := filepath.EvalSymlinks(s.Dir)
	if err != nil {
		return ErrRules
	}
	data, err := ancestors(dataPath)
	if err != nil {
		return ErrRules
	}
	if overlaps(src, data) || overlaps(dst, data) {
		return ErrOverlap
	}
	for _, other := range rules {
		if rule.ID == other.ID {
			continue
		}
		a, ea := ancestors(other.Source)
		b, eb := ancestors(other.Target)
		if ea != nil || eb != nil {
			// An offline rule cannot run. Recheck both sides before each run.
			continue
		}
		if overlaps(src, b) || overlaps(dst, a) || (os.SameFile(src[len(src)-1], a[len(a)-1]) && os.SameFile(dst[len(dst)-1], b[len(b)-1])) {
			return ErrOverlap
		}
	}
	return nil
}

func (s Store) Add(rule Rule) error {
	rules, err := s.List()
	if err != nil {
		return err
	}
	if len(rules) >= maxRules || !validMinutes(rule.Minutes) {
		return ErrRule
	}
	r := Rule{ID: rand.Text(), Source: rule.Source, Target: rule.Target, Recursive: rule.Recursive}
	if err := s.check(r, rules); err != nil {
		return err
	}
	r.schedule(s.Now(), rule.Minutes)
	return s.save(append(rules, r))
}

func (s Store) Change(id string, minutes int, remove bool) error {
	rules, err := s.List()
	if err != nil {
		return err
	}
	for i := range rules {
		if rules[i].ID != id {
			continue
		}
		if remove {
			return s.save(slices.Delete(rules, i, i+1))
		}
		if !validMinutes(minutes) {
			return ErrRule
		}
		rules[i].schedule(s.Now(), minutes)
		return s.save(rules)
	}
	return ErrRule
}

func (s Store) Preview(ctx context.Context, rule Rule) (Report, error) {
	rules, err := s.List()
	if err != nil {
		return Report{}, err
	}
	if rule.ID != "" {
		i := slices.IndexFunc(rules, func(r Rule) bool { return r.ID == rule.ID })
		if i < 0 {
			return Report{}, ErrRule
		}
		rule = rules[i]
	}
	if err = s.check(rule, rules); err != nil {
		return Report{}, err
	}
	return Sync(ctx, rule, true)
}

func (s Store) run(ctx context.Context, rules []Rule, i int) (Report, error) {
	r := &rules[i]
	var report Report
	err := s.check(*r, rules)
	if err == nil {
		report, err = Sync(ctx, *r, false)
	}
	if ctx.Err() != nil {
		return report, ctx.Err()
	}
	now := s.Now()
	r.Last = now.UnixMilli()
	r.schedule(now, r.Minutes)
	r.Failed = err != nil
	r.Result = report
	r.Result.Changes = nil // Never persist individual filenames.
	if e := s.save(rules); e != nil {
		return report, e
	}
	return report, err
}

func (s Store) Run(ctx context.Context, id string) (Report, error) {
	rules, err := s.List()
	if err != nil {
		return Report{}, err
	}
	for i := range rules {
		if rules[i].ID == id {
			return s.run(ctx, rules, i)
		}
	}
	return Report{}, ErrRule
}

// The desktop clock only requests a tick. Deadlines, including retry after
// failure, are owned by Go and survive a webview reload or application exit.
func (s Store) Tick(ctx context.Context) (bool, error) {
	rules, err := s.List()
	if err != nil {
		return false, err
	}
	now := s.Now().UnixMilli()
	changed := false
	for i, r := range rules {
		if r.Minutes == 0 || r.Next > now {
			continue
		}
		changed = true
		_, err := s.run(ctx, rules, i)
		if errors.Is(err, ErrRules) || ctx.Err() != nil {
			return changed, err
		}
	}
	return changed, nil
}
