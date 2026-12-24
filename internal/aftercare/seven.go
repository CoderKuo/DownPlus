package aftercare

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Resolve once at startup, never from user input or an archive member. Reject
// relative PATH entries and Windows script wrappers.
func Find7Zip() string {
	names := []string{"7zz", "7z"}
	if runtime.GOOS == "windows" {
		names = []string{"7z.exe", "7zz.exe"}
		if dir := os.Getenv("ProgramFiles"); filepath.IsAbs(dir) {
			names = append([]string{filepath.Join(dir, "7-Zip", "7z.exe")}, names...)
		}
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) && strings.EqualFold(filepath.Base(path), filepath.Base(name)) {
			return path
		}
	}
	return ""
}

type sevenRun func(context.Context, io.Writer, ...string) error

type cancelOutput struct {
	io.Writer
	cancel context.CancelFunc
	err    error
}

func (w *cancelOutput) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err != nil {
		w.err = err
		w.cancel()
	}
	return n, err
}

func command(path string) sevenRun {
	return func(ctx context.Context, out io.Writer, args ...string) error {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		output := &cancelOutput{Writer: out, cancel: cancel}
		cmd := exec.CommandContext(ctx, path, args...)
		quietWindow(cmd)
		cmd.Dir = filepath.Dir(path)
		cmd.WaitDelay = 2 * time.Second
		cmd.Stdout = output // no stdin, no shell and no destination directory argument
		err := cmd.Run()
		if output.err != nil {
			return output.err
		}
		return err
	}
}

// A bounded technical listing, then exactly one literal path per stdout stream.
// Force the container type rather than letting 7-Zip choose a nested decoder.
func sevenPlan(ctx context.Context, f io.Reader, path string, run sevenRun) ([]member, error) {
	var magic [8]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return nil, err
	}
	var format string
	switch strings.ToLower(filepath.Ext(path)) {
	case ".rar":
		switch {
		case string(magic[:7]) == "Rar!\x1a\x07\x00":
			format = "-trar"
		case string(magic[:]) == "Rar!\x1a\x07\x01\x00":
			format = "-trar5"
		default:
			return nil, ErrUnsafe
		}
	case ".7z":
		if string(magic[:6]) != "7z\xbc\xaf\x27\x1c" {
			return nil, ErrUnsafe
		}
		format = "-t7z"
	default:
		return nil, ErrUnsafe
	}
	var listing bytes.Buffer
	if err := run(ctx, &boundedWriter{ctx, &listing, maxIndex}, "l", "-slt", "-ba", "-bd", "-spd", "-sccUTF-8", format, "--", path); err != nil {
		return nil, err
	}
	var items []member
	text := strings.ReplaceAll(listing.String(), "\r\n", "\n")
	for block := range strings.SplitSeq(strings.Trim(text, "\n"), "\n\n") {
		if len(items) >= 256 {
			return nil, ErrLimit
		}
		m, raw, err := parseMember(block)
		if err != nil {
			return nil, err
		}
		m.write = func(w io.Writer) error {
			return run(ctx, w, "x", "-so", "-bd", "-bb0", "-spd", "-ssc", "-mmt=1", "-sccUTF-8", format, "--", path, raw)
		}
		items = append(items, m)
	}
	return items, nil
}

func parseMember(block string) (member, string, error) {
	fields := map[string]string{}
	for line := range strings.SplitSeq(block, "\n") {
		key, value, ok := strings.Cut(line, " = ")
		if _, dup := fields[key]; !ok || dup || len(fields) >= 64 || strings.ContainsRune(line, '\r') {
			return member{}, "", ErrUnsafe
		}
		if len(fields) == 0 && key != "Path" {
			return member{}, "", ErrUnsafe
		}
		k := strings.ToLower(key)
		if (strings.Contains(k, "link") || strings.Contains(k, "reparse")) && value != "" {
			return member{}, "", ErrUnsafe
		}
		if strings.Contains(k, "stream") || k == "encrypted" || k == "anti" || k == "split before" || k == "split after" {
			if value != "" && value != "-" {
				return member{}, "", ErrUnsafe
			}
		}
		fields[key] = value
	}
	raw := fields["Path"]
	name := strings.ReplaceAll(raw, `\`, "/")
	if !validName(name) || strings.HasPrefix(raw, "-") || strings.HasPrefix(raw, "@") {
		return member{}, "", ErrUnsafe
	}
	size, err := strconv.ParseUint(fields["Size"], 10, 64)
	if err != nil {
		return member{}, "", ErrUnsafe
	}
	attrs := fields["Attributes"]
	dir := fields["Folder"] == "+"
	for _, word := range strings.Fields(attrs) {
		if len(word) >= 10 && strings.Contains(word, "-") {
			// Unix mode alongside DOS attributes: allow regular files and folders only.
			if word[0] != '-' && word[0] != 'd' {
				return member{}, "", ErrUnsafe
			}
			dir = dir || word[0] == 'd'
		} else {
			if strings.ContainsAny(word, "Ll") {
				return member{}, "", ErrUnsafe
			}
			dir = dir || strings.ContainsRune(word, 'D')
		}
	}
	return member{name: name, dir: dir, size: size}, raw, nil
}
