package filecare

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type UsageGroup struct {
	Extension string `json:"extension"`
	Files     int    `json:"files"`
	Bytes     int64  `json:"bytes"`
	Allocated int64  `json:"allocated"`
}

type UsageFile struct {
	Name      string `json:"name"`
	Bytes     int64  `json:"bytes"`
	Allocated int64  `json:"allocated"`
}

type UsageReport struct {
	Directory string       `json:"directory"`
	Groups    []UsageGroup `json:"groups"`
	Largest   []UsageFile  `json:"largest"`
	Skipped   int          `json:"skipped"`
	Links     int          `json:"links"`
	Partial   bool         `json:"partial"`
}

type fileKey struct{ volume, index uint64 }

// MeasureDirectory only reads metadata. Keep the walk inside the selected
// download root, skip links/special files, and bound both work and response size.
func MeasureDirectory(ctx context.Context, directory string) (UsageReport, error) {
	return measure(ctx, directory, 250000)
}

func measure(ctx context.Context, directory string, limit int) (UsageReport, error) {
	var report UsageReport
	if !filepath.IsAbs(directory) || strings.HasPrefix(directory, `\\`) || strings.HasPrefix(directory, "//") || filepath.Dir(filepath.Clean(directory)) == filepath.Clean(directory) {
		return report, errors.New("请选择本地下载目录")
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || isLink(info) {
		return report, errors.New("下载目录不可用")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return report, errors.New("无法读取下载目录")
	}
	defer root.Close()
	report.Directory = directory
	report.Groups = []UsageGroup{}
	report.Largest = []UsageFile{}
	groups := map[string]int{}
	seen := map[fileKey]bool{}
	var walk func(string, int) error
	walk = func(dir string, depth int) error {
		if depth > 64 {
			report.Skipped++
			return nil
		}
		d, err := root.Open(dir)
		if err != nil {
			return err
		}
		defer d.Close()
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			entries, err := d.ReadDir(256)
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if err := ctx.Err(); err != nil {
					return err
				}
				if limit == 0 {
					report.Partial = true
					return nil
				}
				limit--
				name := filepath.Join(dir, entry.Name())
				info, err := root.Lstat(name)
				if err != nil || isLink(info) {
					report.Skipped++
					continue
				}
				if info.IsDir() {
					if err := walk(name, depth+1); err != nil {
						if ctx.Err() != nil {
							return ctx.Err()
						}
						report.Skipped++
					}
					if report.Partial {
						return nil
					}
					continue
				}
				if !info.Mode().IsRegular() {
					report.Skipped++
					continue
				}
				key, allocated, err := fileAllocation(root, name, info)
				if err != nil || allocated < 0 {
					report.Skipped++
					continue
				}
				if seen[key] {
					report.Links++
					continue
				}
				seen[key] = true
				ext := strings.ToLower(filepath.Ext(entry.Name()))
				if _, ok := groups[ext]; !ok && (len(ext) > 20 || len(groups) >= 2048) {
					ext = ""
				}
				if _, ok := groups[ext]; !ok {
					groups[ext] = len(report.Groups)
					report.Groups = append(report.Groups, UsageGroup{Extension: ext})
				}
				group := &report.Groups[groups[ext]]
				group.Files++
				group.Bytes += info.Size()
				group.Allocated += allocated
				report.rank(UsageFile{Name: name, Bytes: info.Size(), Allocated: allocated})
			}
		}
	}
	if err := walk(".", 0); err != nil {
		return UsageReport{}, err
	}
	return report, nil
}

func (r *UsageReport) rank(item UsageFile) {
	at := 0
	for at < len(r.Largest) && (r.Largest[at].Allocated > item.Allocated || (r.Largest[at].Allocated == item.Allocated && r.Largest[at].Bytes >= item.Bytes)) {
		at++
	}
	if at < 8 {
		r.Largest = append(r.Largest, UsageFile{})
		copy(r.Largest[at+1:], r.Largest[at:])
		r.Largest[at] = item
		if len(r.Largest) > 8 {
			r.Largest = r.Largest[:8]
		}
	}
}
