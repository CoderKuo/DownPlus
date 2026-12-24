package filecare

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var ErrUnsafeFile = errors.New("仅支持已完成的普通文件")

type Candidate struct {
	TaskID         string `json:"taskId"`
	Revision       int64  `json:"revision"`
	Path           string `json:"-"`
	Directory      string `json:"directory"`
	ExpectedSHA256 string `json:"expectedSHA256,omitempty"`
	ExpectedSHA512 string `json:"expectedSHA512,omitempty"`
}
type Item struct {
	TaskID        string `json:"taskId"`
	Revision      int64  `json:"revision"`
	Name          string `json:"name"`
	Directory     string `json:"directory"`
	Size          int64  `json:"size"`
	SHA256        string `json:"sha256"`
	SHA512        string `json:"sha512"`
	ExpectedMatch *bool  `json:"expectedMatch,omitempty"`
	SuggestedName string `json:"suggestedName,omitempty"`
	CanModify     bool   `json:"canModify"`
}
type Report struct {
	Items      []Item     `json:"items"`
	Duplicates [][]string `json:"duplicates"`
	TotalBytes int64      `json:"totalBytes"`
	Skipped    int        `json:"skipped"`
}

// Scan reads only regular, non-symlink files and never mutates them. Invalid or
// changed candidates are counted as skipped; cancellation aborts the whole report.
func Scan(ctx context.Context, candidates []Candidate) (Report, error) {
	out := Report{Items: []Item{}, Duplicates: [][]string{}}
	byHash := map[string][]string{}
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		if c.TaskID == "" || c.Revision < 0 || !filepath.IsAbs(c.Path) {
			out.Skipped++
			continue
		}
		directory := c.Directory
		if directory == "" {
			directory = filepath.Dir(c.Path)
		}
		if !filepath.IsAbs(directory) || filepath.Clean(filepath.Dir(c.Path)) != filepath.Clean(directory) || !filepath.IsLocal(filepath.Base(c.Path)) {
			out.Skipped++
			continue
		}
		root, err := os.OpenRoot(directory)
		if err != nil {
			out.Skipped++
			continue
		}
		base := filepath.Base(c.Path)
		info, err := root.Lstat(base)
		if err != nil || !info.Mode().IsRegular() {
			_ = root.Close()
			out.Skipped++
			continue
		}
		f, err := root.Open(base)
		if err != nil {
			_ = root.Close()
			out.Skipped++
			continue
		}
		opened, err := f.Stat()
		if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
			_ = f.Close()
			_ = root.Close()
			out.Skipped++
			continue
		}
		h256, h512 := sha256.New(), sha512.New()
		buf := make([]byte, 128*1024)
		readFailed := false
		for {
			if err := ctx.Err(); err != nil {
				_ = f.Close()
				_ = root.Close()
				return Report{}, err
			}
			n, readErr := f.Read(buf)
			if n > 0 {
				_, _ = h256.Write(buf[:n])
				_, _ = h512.Write(buf[:n])
			}
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				readFailed = true
				break
			}
		}
		final, statErr := f.Stat()
		pathInfo, pathErr := root.Lstat(base)
		closeErr := f.Close()
		rootErr := root.Close()
		if readFailed || statErr != nil || pathErr != nil || closeErr != nil || rootErr != nil || !os.SameFile(opened, final) || !os.SameFile(opened, pathInfo) || final.Size() != opened.Size() || !final.ModTime().Equal(opened.ModTime()) {
			out.Skipped++
			continue
		}
		digest256 := hex.EncodeToString(h256.Sum(nil))
		digest512 := hex.EncodeToString(h512.Sum(nil))
		item := Item{
			TaskID: c.TaskID, Revision: c.Revision, Name: base, Directory: directory,
			Size: opened.Size(), SHA256: digest256, SHA512: digest512, CanModify: true,
		}
		if c.ExpectedSHA256 != "" || c.ExpectedSHA512 != "" {
			match := (c.ExpectedSHA256 == "" || strings.EqualFold(digest256, c.ExpectedSHA256)) &&
				(c.ExpectedSHA512 == "" || strings.EqualFold(digest512, c.ExpectedSHA512))
			item.ExpectedMatch = &match
			if !match {
				item.CanModify = false
			}
		}
		item.SuggestedName = SuggestedName(base)
		if item.SuggestedName != "" {
			targetRoot, openErr := os.OpenRoot(directory)
			if openErr != nil {
				item.SuggestedName = ""
			} else {
				target, statErr := targetRoot.Lstat(item.SuggestedName)
				_ = targetRoot.Close()
				if statErr == nil || !errors.Is(statErr, os.ErrNotExist) || target != nil {
					item.SuggestedName = ""
				}
			}
		}
		out.Items = append(out.Items, item)
		out.TotalBytes += item.Size
		byHash[digest256] = append(byHash[digest256], c.TaskID)
	}
	for _, ids := range byHash {
		if len(ids) > 1 {
			sort.Strings(ids)
			out.Duplicates = append(out.Duplicates, ids)
		}
	}
	sort.Slice(out.Items, func(i, j int) bool {
		if out.Items[i].Name == out.Items[j].Name {
			return out.Items[i].TaskID < out.Items[j].TaskID
		}
		return out.Items[i].Name < out.Items[j].Name
	})
	return out, nil
}

func SuggestedName(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	category := ""
	switch ext {
	case ".mp4", ".webm", ".mkv", ".avi", ".ts", ".mov", ".m4v", ".flv", ".mpeg", ".wmv":
		category = "视频"
	case ".mp3", ".m4a", ".flac", ".ogg", ".wav", ".aac", ".opus":
		category = "音频"
	case ".png", ".jpeg", ".jpg", ".webp", ".gif", ".svg", ".avif", ".bmp", ".heic":
		category = "图片"
	case ".doc", ".docx", ".pdf", ".txt", ".epub", ".csv", ".md", ".xlsx", ".pptx", ".xls", ".ppt":
		category = "文档"
	case ".zip", ".gz", ".rar", ".7z", ".tar", ".xz", ".bz2", ".iso":
		category = "压缩包"
	default:
		return ""
	}
	prefix := category + " - "
	if strings.HasPrefix(name, prefix) {
		return ""
	}
	return prefix + name
}
