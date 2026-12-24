package update

import (
	"regexp"
	"strings"
)

// Version is overridden by the production build, not by settings or the WebView.
var Version = "2.0.0-dev.2"

// SemVer 2.0.0. Compare decimal strings rather than overflowing machine integers.
var semver = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

func parseVersion(v string) []string {
	if len(v) > 80 {
		return nil
	}
	m := semver.FindStringSubmatch(v)
	if m == nil {
		return nil
	}
	parts := m[1:4:4]
	if m[4] != "" {
		for _, part := range strings.Split(m[4], ".") {
			if len(part) > 1 && part[0] == '0' && decimal(part) {
				return nil
			}
			parts = append(parts, part)
		}
	}
	return parts
}

func decimal(s string) bool { return strings.Trim(s, "0123456789") == "" }

func newer(next, current []string) bool {
	for i := 0; i < min(len(next), len(current)); i++ {
		a, b := next[i], current[i]
		if a == b {
			continue
		}
		numA, numB := decimal(a), decimal(b)
		if numA != numB {
			return !numA
		}
		if numA && len(a) != len(b) {
			return len(a) > len(b)
		}
		return a > b
	}
	if len(next) == 3 || len(current) == 3 {
		return len(next) < len(current) // A final release outranks its prereleases.
	}
	return len(next) > len(current)
}
