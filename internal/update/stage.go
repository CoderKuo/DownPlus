package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// Stage downloads to a private application cache, never the installation
// directory. A retry (including after a restart and a fresh Check) can reuse
// an intact package. Failed downloads never replace an earlier installer.
func Stage(ctx context.Context, client *http.Client, release Release, dir string) (string, error) {
	return configured().stage(ctx, client, release, dir)
}

func (s source) stage(ctx context.Context, client *http.Client, r Release, dir string) (string, error) {
	m, err := s.recheck(r)
	if err != nil {
		return "", err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if dir == "" {
		return "", errors.New("缺少更新缓存目录")
	}
	base, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	if info, err := os.Lstat(base); err != nil {
		return "", err
	} else if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("更新缓存目录无效")
	}
	cache := filepath.Join(base, m.SHA256)
	if err := os.Mkdir(cache, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	dest := filepath.Join(cache, m.filename())
	switch err := m.checkFile(ctx, dest); {
	case err == nil:
		return dest, nil
	case !errors.Is(err, os.ErrNotExist) && !errors.Is(err, errIntegrity):
		return "", err
	}

	body, err := s.get(ctx, client, m.filename(), m.Size, 15*time.Minute)
	if err != nil {
		return "", err
	}
	defer body.Close()
	f, err := os.CreateTemp(cache, ".partial-*")
	if err != nil {
		return "", err
	}
	temp := f.Name()
	defer os.Remove(temp)
	err = m.copyVerified(ctx, f, body)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !m.Expires.After(time.Now()) {
		return "", errManifest
	}
	if err := os.Rename(temp, dest); err != nil {
		return "", err
	}
	return dest, nil
}

// Enforce the signed length even for chunked responses. Check cancellation
// between reads when verifying a cached file as well as when downloading.
func (m manifest) copyVerified(ctx context.Context, dst io.Writer, src io.Reader) error {
	h := sha256.New()
	out := io.MultiWriter(dst, h)
	buf := make([]byte, 64<<10)
	limited := io.LimitReader(src, m.Size+1)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := limited.Read(buf)
		// Cancellation can race with the final read, which may still return EOF.
		if cancelErr := ctx.Err(); cancelErr != nil {
			return cancelErr
		}
		total += int64(n)
		if total > m.Size {
			return errIntegrity
		}
		if _, writeErr := out.Write(buf[:n]); writeErr != nil {
			return writeErr
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if total != m.Size || hex.EncodeToString(h.Sum(nil)) != m.SHA256 {
		return errIntegrity
	}
	return nil
}

func (m manifest) checkFile(ctx context.Context, name string) error {
	dir := filepath.Dir(name)
	if !filepath.IsAbs(name) || filepath.Clean(name) != name || filepath.Base(name) != m.filename() || filepath.Base(dir) != m.SHA256 {
		return errors.New("更新包路径无效")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return errors.New("需要私有的更新缓存目录")
	}
	before, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() {
		return errors.New("更新包必须是普通文件")
	}
	if before.Size() != m.Size {
		return errIntegrity
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	if actual, err := f.Stat(); err != nil || !os.SameFile(before, actual) {
		return errIntegrity
	}
	return m.copyVerified(ctx, io.Discard, f)
}

// RequestInstall must only be called in response to a fresh confirmation for
// this version. Success means handoff, not installation. The native installer
// owns the transaction; cancelling or failing leaves the cache for a retry.
func RequestInstall(ctx context.Context, release Release, path string, authorized bool) error {
	return configured().requestInstall(ctx, release, path, authorized, openInstaller)
}

func (s source) requestInstall(ctx context.Context, r Release, path string, authorized bool, open func(context.Context, string) error) error {
	if !authorized {
		return ErrUnauthorized
	}
	m, err := s.recheck(r)
	if err != nil {
		return err
	}
	if installed := parseVersion(Version); installed == nil || !newer(parseVersion(m.Version), installed) {
		return ErrNoUpdate
	}
	if err := m.checkFile(ctx, path); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !m.Expires.After(time.Now()) {
		return errManifest
	}
	return open(ctx, path)
}

func openInstaller(ctx context.Context, path string) error {
	// No shell, elevation, unattended switches, or executable chosen by the feed.
	switch runtime.GOOS {
	case "windows":
		// The installer must outlive the desktop app while its files are in use.
		cmd := exec.Command(path)
		cmd.Dir = filepath.Dir(path)
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	case "darwin":
		return exec.CommandContext(ctx, "/usr/bin/open", path).Run()
	case "linux":
		return exec.CommandContext(ctx, "/usr/bin/xdg-open", path).Run()
	default:
		return ErrDisabled
	}
}
