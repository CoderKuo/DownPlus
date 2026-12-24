package automation

import (
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"downplus/internal/task"
)

// A preview contains only the effective defaults and their provenance. Never
// echo query strings, request headers, plugin metadata or credentials to the UI.
type Preview struct {
	Action Action `json:"action"`
	Steps  []Step `json:"steps"`
}

type Step struct {
	Site    bool     `json:"site"`
	Label   string   `json:"label"`
	State   string   `json:"state"`
	Changes []Change `json:"changes"`
}

type Change struct {
	Field string `json:"field"`
	Owner int    `json:"owner"` // 0 = manual, otherwise 1-based step index.
}

func (r Rule) match(host, name string, size int64) string {
	switch {
	case !r.Enabled:
		return "disabled"
	case strings.HasPrefix(r.Domain, "*."):
		if !strings.HasSuffix(host, r.Domain[1:]) {
			return "domain"
		}
	case r.Domain != "" && host != r.Domain:
		return "domain"
	}
	if len(r.Extensions) > 0 && !slices.ContainsFunc(r.Extensions, func(ext string) bool {
		return strings.HasSuffix(name, "."+ext)
	}) {
		return "type"
	}
	if r.MinBytes != 0 || r.MaxBytes != 0 {
		if size < 0 {
			return "unknown"
		}
		if size < r.MinBytes || r.MaxBytes > 0 && size > r.MaxBytes {
			return "size"
		}
	}
	return "matched"
}

// Evaluate runs the exact same policy for preview and creation. The new-task
// form submits its default directory too; that value and zero options inherit.
func (c Config) Evaluate(in task.Input, defaultDirectory string, size int64) (Preview, error) {
	if size < -1 {
		return Preview{}, errors.New("请检查规则的文件大小范围")
	}
	if in.Directory == "" {
		in.Directory = defaultDirectory
	}
	t, err := task.New(in)
	if err != nil {
		return Preview{}, err
	}
	u, _ := task.ParseSource(t.URL)
	host := ""
	protocol := task.Protocol(t.URL)
	if protocol != "bt" {
		host = hostKey(u.Hostname())
	}
	name := strings.ToLower(t.Name)
	out := Preview{Action: Action{MaxConnections: in.MaxConnections, SpeedLimit: in.SpeedLimit, Directory: t.Directory, Priority: in.Priority}, Steps: []Step{}}
	owners := map[string]int{}
	if in.MaxConnections != 0 {
		owners["connections"] = 0
	}
	if in.SpeedLimit != 0 {
		owners["speed"] = 0
	}
	if in.Priority != 0 {
		owners["priority"] = 0
	}
	base := filepath.Clean(defaultDirectory)
	if t.Directory != base && !(runtime.GOOS == "windows" && strings.EqualFold(t.Directory, base)) {
		owners["directory"] = 0
	}
	visit := func(r Rule, site bool) {
		step := Step{Site: site, Label: r.Name, State: r.match(host, name, size), Changes: []Change{}}
		if site {
			step.Label = r.Domain
		}
		claim := func(field string) bool {
			owner, set := owners[field]
			if !set {
				owner = len(out.Steps) + 1
				owners[field] = owner
			}
			step.Changes = append(step.Changes, Change{Field: field, Owner: owner})
			return !set
		}
		if step.State == "matched" {
			a := r.Action
			if a.MaxConnections != 0 && claim("connections") {
				out.Action.MaxConnections = a.MaxConnections
				if protocol != "http" {
					out.Action.MaxConnections = min(a.MaxConnections, task.DefaultMaxConnections)
				}
			}
			if a.SpeedLimit != 0 && claim("speed") {
				out.Action.SpeedLimit = a.SpeedLimit
			}
			if a.Directory != "" && claim("directory") {
				out.Action.Directory = a.Directory
			}
			if a.Priority != 0 && claim("priority") {
				out.Action.Priority = a.Priority
			}
		}
		out.Steps = append(out.Steps, step)
	}
	for _, r := range c.Rules {
		visit(r, false)
	}
	for _, r := range c.Sites {
		visit(r, true)
	}
	return out, nil
}
