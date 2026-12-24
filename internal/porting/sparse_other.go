//go:build !windows

package porting

import "os"

// Positioned writes to a new file naturally leave holes on Unix.
func markSparse(*os.File) bool { return true }
