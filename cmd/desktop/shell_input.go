package main

import (
	"crypto/sha256"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"downplus/internal/task"
)

const (
	maxInput = 256 << 10
	maxLink  = 64 << 10
)

// An external argument is data, never a command or a task definition. In
// particular, torrent:// IDs must come from the local metadata importer.
func externalLink(raw string, allowHash bool) string {
	if raw == "" || len(raw) > maxLink || !utf8.ValidString(raw) ||
		strings.ContainsAny(raw, `\"<>`) || strings.IndexFunc(raw, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r) || unicode.Is(unicode.Cf, r)
	}) >= 0 {
		return ""
	}
	scheme, _, ok := strings.Cut(raw, ":")
	if !ok {
		if !allowHash || (len(raw) != 40 && len(raw) != 32) {
			return ""
		}
	} else {
		switch strings.ToLower(scheme) {
		case "http", "https", "ftp", "ftps", "sftp", "magnet":
		default:
			return ""
		}
	}
	u, err := task.ParseSource(raw)
	if err != nil {
		return ""
	}
	return u.String()
}

func launchLink(arg string) string {
	if len(arg) > maxInput {
		return ""
	}
	if u, err := url.Parse(arg); err == nil && u.Scheme == "downplus" {
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil || u.User != nil || u.Host != "add" || u.Path != "" || u.Fragment != "" || len(q) != 1 || len(q["url"]) != 1 {
			return ""
		}
		arg = q.Get("url")
	}
	return externalLink(arg, true)
}

// Reject the whole list on any non-link line. Never forward arbitrary text,
// filenames, partial lines from a truncated file or unrecognised clipboard data.
func linkList(s string, allowHash bool) string {
	if len(s) > maxInput || !utf8.ValidString(s) {
		return ""
	}
	var links []string
	for line := range strings.SplitSeq(strings.TrimPrefix(s, "\ufeff"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		link := externalLink(line, allowHash)
		if link == "" || len(links) >= 100 {
			return ""
		}
		links = append(links, link)
	}
	return strings.Join(links, "\n")
}

type clipboardState struct {
	pending atomic.Bool
	seen    bool
	last    [32]byte
}

func (c *clipboardState) poll(enabled bool, read func() (string, bool)) string {
	if !enabled {
		return ""
	}
	text, ok := read()
	if !ok {
		// A busy clipboard isn't a change, and may contain pre-opt-in text
		// when the read succeeds on the next tick.
		return ""
	}
	// Bare hashes are ambiguous (e.g. random tokens). Permit them in an
	// explicit import, not in passive clipboard recognition.
	links := linkList(text, false)
	hash := sha256.Sum256([]byte(links))
	changed := c.seen && c.last != hash
	c.seen, c.last = true, hash
	if changed {
		return links
	}
	return "" // ignore clipboard content present before opting in
}

var errLocalInput = errors.New("请选择有效的本地文件")

func readLocalFile(path string, limit int64) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, errLocalInput
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if actual, err := f.Stat(); err != nil || !os.SameFile(st, actual) {
		return nil, errLocalInput
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) != st.Size() {
		return nil, errLocalInput
	}
	return b, nil
}

// Validate the spelling before making any filesystem calls. UNC, device
// paths, NTFS streams, bidi controls and path traversal are never imported.
func localPath(name string) bool {
	if len(name) > 4096 || !utf8.ValidString(name) || !filepath.IsAbs(name) || filepath.Clean(name) != name || strings.HasPrefix(name, `\\`) {
		return false
	}
	rel := strings.TrimPrefix(name[len(filepath.VolumeName(name)):], string(filepath.Separator))
	if filepath.Separator == '\\' {
		// Win32 trims trailing periods and spaces, even on intermediate
		// components. Never let it resolve a path other than the one shown.
		for part := range strings.SplitSeq(rel, `\`) {
			stem, _, _ := strings.Cut(part, ".")
			stem = strings.TrimRight(stem, " ")
			// Some Windows versions accept names like NUL.txt. Do not
			// depend on that behaviour when accepting an external path.
			if stem != "" && !filepath.IsLocal(stem) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
				return false
			}
		}
	}
	return filepath.IsLocal(rel) && !strings.ContainsAny(rel, `:"<>|?*`) && strings.IndexFunc(rel, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}) < 0
}

func importPath(name string, drop bool) bool {
	ext := filepath.Ext(name)
	return (strings.EqualFold(ext, ".torrent") || drop && strings.EqualFold(ext, ".txt")) && localPath(name)
}

// Linux launchers using %u may supply a local file URI instead of a path.
func associatedTorrent(arg string) string {
	if strings.HasPrefix(arg, "file:///") && filepath.Separator == '/' {
		u, err := url.Parse(arg)
		if err != nil || u.Host != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return ""
		}
		arg = u.Path
	}
	if !importPath(arg, false) {
		return ""
	}
	return arg
}

type desktopInput struct {
	text      string
	files     []string
	confirmed bool
	show      bool
}

func (sh *desktopShell) enqueue(in desktopInput) {
	if sh.ctx.Err() != nil {
		return
	}
	select {
	case sh.input <- in:
	default: // bounded even when the native app is still starting
	}
}

// Each association is registered for exactly one argument. Ignore switches,
// working directories and ambiguous extra arguments, including argv[0].
func (sh *desktopShell) launch(args []string, show bool) {
	in := desktopInput{show: show}
	if len(args) == 1 && len(args[0]) <= maxInput {
		in.text = launchLink(args[0])
		if in.text == "" && sh.current().Associations {
			if path := associatedTorrent(args[0]); path != "" {
				in.files = []string{path}
			}
		}
	}
	if in.show || in.text != "" || len(in.files) > 0 {
		sh.enqueue(in)
	}
}

func (sh *desktopShell) Activate(args []string) {
	if len(args) > 0 {
		args = args[1:]
	}
	sh.launch(launchArguments(args, sh.current().Portable), true)
}

func (sh *desktopShell) drop(files []string) {
	if len(files) == 0 || len(files) > 8 {
		return
	}
	var total int
	for _, path := range files {
		total += len(path)
		if total > 4096 || !importPath(path, true) {
			return
		}
	}
	sh.enqueue(desktopInput{files: append([]string(nil), files...)})
}

// Even a drop is relayed through the WebView. Require a native user action
// before reading anything. The subsequent download still needs UI confirmation.
func (sh *desktopShell) confirmFiles(files []string) {
	v := sh.current()
	dialog := sh.app.Dialog.Question().AttachToWindow(sh.win).SetTitle("DownPlus").
		SetMessage(v.text("读取并导入下列文件？仅预览下载候选。", "Read these files to preview downloads?") + "\n\n" + strings.Join(files, "\n"))
	dialog.AddButton(v.text("取消", "Cancel")).SetAsCancel().SetAsDefault()
	dialog.AddButton(v.text("导入", "Import")).OnClick(func() {
		sh.enqueue(desktopInput{files: files, confirmed: true})
	})
	dialog.Show()
}

func (sh *desktopShell) importFiles(files []string) (string, error) {
	sh.filesMu.Lock()
	defer sh.filesMu.Unlock()
	var links []string
	total := 0
	for _, path := range files {
		if sh.ctx.Err() != nil || !importPath(path, true) {
			return "", errLocalInput
		}
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 16<<20 {
			return "", errLocalInput
		}
		var text string
		if strings.EqualFold(filepath.Ext(path), ".txt") {
			b, err := readLocalFile(path, maxInput)
			if err != nil {
				return "", errLocalInput
			}
			text = linkList(string(b), true)
		} else if sh.importTorrent != nil {
			result, err := sh.importTorrent(path)
			if err != nil {
				return "", errLocalInput
			}
			u, err := task.ParseSource(result)
			if err == nil && u.Scheme == "torrent" {
				text = u.String()
			}
		}
		total += len(text) + 1
		if text == "" || total > maxInput+1 {
			return "", errLocalInput
		}
		links = append(links, strings.Split(text, "\n")...)
		if len(links) > 100 {
			return "", errLocalInput
		}
	}
	return strings.Join(links, "\n"), nil
}

func (sh *desktopShell) handle(in desktopInput) {
	if in.show {
		sh.onUI(sh.show)
	}
	if len(in.files) > 0 {
		if !in.confirmed {
			sh.onUI(func() { sh.confirmFiles(in.files) })
			return
		}
		var err error
		in.text, err = sh.importFiles(in.files)
		if err != nil {
			sh.onUI(func() {
				sh.app.Dialog.Error().AttachToWindow(sh.win).SetTitle("DownPlus").SetMessage(sh.current().text(
					"无法导入，请选择有效的种子或最多 100 个链接的 UTF-8 文本。", "Choose valid torrent files or UTF-8 text with up to 100 links.")).Show()
			})
			return
		}
	}
	if in.text != "" && sh.ctx.Err() == nil {
		sh.app.Event.Emit("desktop:input", in.text)
	}
}

// Opening a result is a separate, explicit operation. Do not delegate
// executable files, shortcuts or arbitrary extensions to the system shell.
func openableResult(t task.Task) (string, error) {
	if !downloaded(t) || t.Trashed || filepath.Base(t.Name) != t.Name || !localPath(t.Path()) {
		return "", errors.New("仅能打开已下载完成的文件")
	}
	switch strings.ToLower(filepath.Ext(t.Name)) {
	case ".txt", ".md", ".json", ".pdf", ".epub", ".jpg", ".jpeg", ".png", ".gif", ".webp", ".avif", ".bmp",
		".mp3", ".flac", ".wav", ".ogg", ".aac", ".opus", ".m4a", ".mp4", ".mkv", ".avi", ".mov", ".webm", ".mpeg",
		".zip", ".gz", ".tar", ".7z", ".rar":
	default:
		return "", errors.New("为安全起见，请在下载目录中检查该类型文件后自行打开")
	}
	st, err := os.Lstat(t.Path())
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 != 0 || (t.Total >= 0 && t.Total != st.Size()) {
		return "", errors.New("文件已移动、更改或不可安全打开")
	}
	return t.Path(), nil
}

func (s *TaskService) OpenFile(id string) error {
	t, err := s.manager.Get(id)
	if err != nil {
		return err
	}
	path, err := openableResult(t)
	if err != nil {
		return err
	}
	if err := openResult(path); err != nil {
		return errors.New("无法打开文件，请检查系统默认应用")
	}
	return nil
}
