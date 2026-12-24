package aftercare

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"strings"
)

const MaxPreviewArchive = 32 << 20

type ArchiveEntry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
	Size uint64 `json:"size"`
}

// ArchiveDirectory accepts only an authenticated, bounded snapshot. Validate
// the entire index (including hidden rows), never invoke a member's writer,
// open paths named in the archive or launch external tools.
func ArchiveDirectory(name string, data []byte) ([]ArchiveEntry, int, error) {
	if len(data) == 0 || len(data) > MaxPreviewArchive {
		return nil, 0, ErrLimit
	}
	var items []member
	var err error
	switch lower := strings.ToLower(name); {
	case strings.HasSuffix(lower, ".zip"):
		if !bytes.HasPrefix(data, []byte("PK\x03\x04")) && !bytes.HasPrefix(data, []byte("PK\x05\x06")) {
			return nil, 0, ErrUnsafe
		}
		items, err = zipPlan(context.Background(), bytes.NewReader(data), int64(len(data)))
	case strings.HasSuffix(lower, ".tar"):
		items, err = tarDirectory(bytes.NewReader(data))
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		gz, openErr := gzip.NewReader(bytes.NewReader(data))
		if openErr != nil {
			return nil, 0, openErr
		}
		defer gz.Close()
		// A sequential tar index requires skipping the file bodies. Cap the
		// expanded stream separately and reject exhaustion, even at a header.
		r := &io.LimitedReader{R: gz, N: 64 << 20}
		items, err = tarDirectory(r)
		if r.N == 0 {
			return nil, 0, ErrLimit
		}
	default:
		return nil, 0, ErrUnsafe
	}
	if err != nil {
		return nil, 0, err
	}
	if len(items) > 0 {
		if _, err := validate(items, int64(len(data))); err != nil {
			return nil, 0, err
		}
	}
	entries := make([]ArchiveEntry, min(len(items), 256))
	for i := range entries {
		m := items[i]
		entries[i] = ArchiveEntry{Name: m.name, Dir: m.dir, Size: m.size}
	}
	return entries, len(items), nil
}

func tarDirectory(r io.Reader) ([]member, error) {
	tr := tar.NewReader(r)
	var items []member
	for {
		h, err := tr.Next()
		if err == io.EOF && len(items) > 0 {
			return items, nil
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeDir && h.Name == "./" && h.Size == 0 {
			continue
		}
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir || !validName(name) {
			return nil, ErrUnsafe
		}
		if len(items) >= maxEntries || h.Size < 0 || h.Size > maxFile {
			return nil, ErrLimit
		}
		items = append(items, member{name: name, size: uint64(h.Size), dir: h.Typeflag == tar.TypeDir})
	}
}
