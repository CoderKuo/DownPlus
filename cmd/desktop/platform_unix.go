//go:build darwin || linux

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func openResult(path string) error {
	program := "xdg-open"
	if runtime.GOOS == "darwin" {
		program = "/usr/bin/open"
	}
	cmd := exec.Command(program, path)
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// Do not overwrite or remove an integration belonging to another installation
// or one edited by the user. In particular, never follow a symlink here.
func switchOwnedFile(path string, content []byte, enable bool) (undoChanges, error) {
	if !filepath.IsAbs(path) {
		return nil, errLocalInput
	}
	prev, err := readLocalFile(path, 64<<10)
	if err == nil {
		if !bytes.Equal(prev, content) {
			return nil, errors.New("已有其他配置，未覆盖系统入口")
		}
		if enable {
			return nil, nil
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	} else {
		if !enable {
			return nil, nil
		}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		_, err = f.Write(content)
		if err = errors.Join(err, f.Close()); err != nil {
			os.Remove(path)
			return nil, err
		}
	}
	return undoChanges{func() error {
		_, err := switchOwnedFile(path, content, !enable)
		return err
	}}, nil
}
