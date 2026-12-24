package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"downplus/internal/storage"
)

type profilePaths struct {
	dir, downloads, instance string
	portable                 bool
}

// Only an explicit leading flag switches storage. Never infer it from the
// working directory, a file next to a download or an association argument.
func chooseProfile(version string, args []string) (profilePaths, error) {
	if len(args) > 0 && args[0] == "--portable" {
		exe, err := os.Executable()
		if err != nil {
			return profilePaths{}, err
		}
		return portablePaths(version, exe)
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return profilePaths{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return profilePaths{}, err
	}
	folder, instance := desktopProfile(version)
	return profilePaths{dir: filepath.Join(config, folder), downloads: filepath.Join(home, "Downloads"), instance: instance}, nil
}

func portablePaths(version, exe string) (profilePaths, error) {
	if !filepath.IsAbs(exe) {
		return profilePaths{}, errors.New("无法确定便携版程序目录")
	}
	exe, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return profilePaths{}, err
	}
	folder, instance := desktopProfile(version)
	dir := filepath.Join(filepath.Dir(exe), folder+"Data")
	key := dir
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	hash := sha256.Sum256([]byte(key))
	return profilePaths{dir: dir, downloads: filepath.Join(dir, "Downloads"), instance: fmt.Sprintf("%s.portable.%x", instance, hash[:12]), portable: true}, nil
}

func (p profilePaths) prepare() error {
	if !p.portable {
		return nil
	}
	// Never silently fall back to the installed profile when the removable
	// drive is read-only, the database is damaged, or a directory is a link.
	for _, path := range []string{p.dir, p.downloads} {
		if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
			return errors.New("无法创建便携数据目录，请检查程序目录的写入权限")
		}
		if st, err := os.Lstat(path); err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return errors.New("便携数据目录必须为本地独立目录")
		}
	}
	path := filepath.Join(p.dir, "downplus.db")
	if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() || err != nil && !os.IsNotExist(err) {
		return errors.New("便携数据库路径无效")
	}
	db, err := storage.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(db.RebasePortable(p.dir), db.Close())
}

func launchArguments(args []string, portable bool) []string {
	if portable && len(args) > 0 && args[0] == "--portable" {
		return args[1:]
	}
	return args
}
