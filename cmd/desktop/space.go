package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type SpaceStatus struct {
	Path  string `json:"path"`
	Free  uint64 `json:"free"`
	Total uint64 `json:"total"`
}
type SpaceWarning struct {
	Threshold uint64 `json:"threshold"`
}

// DiskSpace only probes an existing local directory; it never creates paths.
func (s *TaskService) DiskSpace(path string) (SpaceStatus, error) {
	p := strings.TrimSpace(path)
	if p == "" || !filepath.IsAbs(p) || strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") {
		return SpaceStatus{}, errors.New("请选择有效的本地目录")
	}
	st, err := os.Stat(p)
	if err != nil {
		return SpaceStatus{}, errors.New("无法检查磁盘空间")
	}
	if !st.IsDir() {
		return SpaceStatus{}, errors.New("路径不是目录")
	}
	free, total, err := localDiskSpace(p)
	if err != nil {
		return SpaceStatus{}, errors.New("无法读取剩余磁盘空间")
	}
	return SpaceStatus{Path: p, Free: free, Total: total}, nil
}
func (s *TaskService) GetSpaceWarning() (SpaceWarning, error) {
	path := filepath.Join(filepath.Dir(s.shell.path), "space-warning.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return SpaceWarning{}, nil
	}
	if err != nil {
		return SpaceWarning{}, errors.New("无法读取磁盘预警设置")
	}
	var v SpaceWarning
	if json.Unmarshal(b, &v) != nil || v.Threshold > 1<<60 {
		return SpaceWarning{}, errors.New("磁盘预警设置无效")
	}
	return v, nil
}
func (s *TaskService) SaveSpaceWarning(threshold uint64) error {
	if threshold > 1<<60 {
		return errors.New("预警阈值超出范围")
	}
	path := filepath.Join(filepath.Dir(s.shell.path), "space-warning.json")
	b, err := json.Marshal(SpaceWarning{Threshold: threshold})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".space-warning-*")
	if err != nil {
		return errors.New("无法保存磁盘预警设置")
	}
	name := tmp.Name()
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Sync()
	}
	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		_ = os.Remove(name)
		return errors.New("无法保存磁盘预警设置")
	}
	return nil
}
