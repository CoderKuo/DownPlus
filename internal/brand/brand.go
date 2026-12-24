// Package brand shares the offline DownPlus mark between the web surfaces.
package brand

import (
	_ "embed"
	"strings"
)

//go:embed downplus.svg
var SVG string

// Inline keeps pairing pages self-contained, without adding a public asset
// endpoint or relaxing their Content-Security-Policy.
func Inline(page string) string {
	return strings.Replace(page, "<!-- downplus-logo -->", SVG, 1)
}
