//go:build !linux && !darwin && !windows

package httpengine

import (
	"errors"
	"os"
)

func allocatedBytes(_ *os.File, st os.FileInfo) int64 { return st.Size() }
func reserveFile(*os.File, int64, int64) error        { return errors.ErrUnsupported }
func diskFull(error) bool                             { return false }
func availableSpace(string) (uint64, error)           { return 0, errors.ErrUnsupported }
