package core

import (
	"bytes"
	"encoding/binary"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"downplus/internal/aftercare"
)

func renderTaskPreview(kind, name string, data []byte, thumbnail bool) (TaskPreview, error) {
	ext := strings.ToLower(filepath.Ext(name))
	switch kind {
	case "image":
		return readerImage(ext, data, thumbnail)
	case "audio":
		if mime := readerAudio(ext, data); mime != "" {
			return TaskPreview{Kind: kind, MIME: mime, Data: data}, nil
		}
	case "pdf":
		if len(data) >= 12 && bytes.HasPrefix(data, []byte("%PDF-")) && data[5] >= '1' && data[5] <= '2' &&
			data[6] == '.' && data[7] >= '0' && data[7] <= '9' && bytes.HasSuffix(bytes.TrimSpace(data), []byte("%%EOF")) {
			return TaskPreview{Kind: kind, MIME: "application/pdf", Data: data}, nil
		}
	case "text":
		if !utf8.Valid(data) || bytes.IndexFunc(data, func(r rune) bool {
			return unicode.IsControl(r) && r != '\r' && r != '\n' && r != '\t' && r != '\f'
		}) >= 0 {
			break
		}
		data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
		n := min(len(data), 128<<10)
		for n < len(data) && !utf8.RuneStart(data[n]) {
			n--
		}
		return TaskPreview{Kind: kind, Text: string(data[:n]), Truncated: n < len(data)}, nil
	case "archive":
		entries, count, err := aftercare.ArchiveDirectory(name, data)
		if err == nil {
			return TaskPreview{Kind: kind, Entries: entries, Count: count, Truncated: count > len(entries)}, nil
		}
	}
	return TaskPreview{}, errTaskPreview
}

func readerImage(ext string, data []byte, thumbnail bool) (TaskPreview, error) {
	r := bytes.NewReader(data)
	cfg, format, err := image.DecodeConfig(r)
	if ext == ".jpg" {
		ext = ".jpeg"
	}
	if err != nil || "."+format != ext || cfg.Width <= 0 || cfg.Height <= 0 || max(cfg.Width, cfg.Height) > 8192 || cfg.Width*cfg.Height > 16<<20 {
		return TaskPreview{}, errTaskPreview
	}
	if !thumbnail {
		return TaskPreview{Kind: "image", MIME: "image/" + format, Data: data}, nil
	}
	// Cards get only a static thumbnail. Do not transfer a full photo,
	// animated GIF or embedded metadata to every visible card.
	r.Reset(data)
	src, _, err := image.Decode(r)
	if err != nil {
		return TaskPreview{}, errTaskPreview
	}
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return TaskPreview{}, errTaskPreview
	}
	long := max(w, h, 256)
	dst := image.NewNRGBA(image.Rect(0, 0, max(1, w*256/long), max(1, h*256/long)))
	for y := 0; y < dst.Rect.Dy(); y++ {
		for x := 0; x < dst.Rect.Dx(); x++ {
			dst.Set(x, y, src.At(bounds.Min.X+x*w/dst.Rect.Dx(), bounds.Min.Y+y*h/dst.Rect.Dy()))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return TaskPreview{}, errTaskPreview
	}
	return TaskPreview{Kind: "image", MIME: "image/png", Data: buf.Bytes()}, nil
}

// Match both the extension and a local stream signature. In particular, never
// pass playlists, HTML, or an arbitrary server-provided MIME type to <audio>.
func readerAudio(ext string, data []byte) string {
	if len(data) < 12 {
		return ""
	}
	switch ext {
	case ".wav":
		if string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
			return "audio/wav"
		}
	case ".flac":
		if string(data[:4]) == "fLaC" {
			return "audio/flac"
		}
	case ".ogg", ".opus":
		head := data[:min(len(data), 512)]
		if string(data[:5]) == "OggS\x00" && (bytes.Contains(head, []byte("OpusHead")) || bytes.Contains(head, []byte("\x01vorbis"))) {
			return "audio/ogg"
		}
	case ".m4a":
		if n := binary.BigEndian.Uint32(data); n >= 16 && uint64(n) <= uint64(len(data)) && string(data[4:8]) == "ftyp" {
			switch string(data[8:12]) {
			case "M4A ", "isom", "iso2", "mp41", "mp42":
				return "audio/mp4"
			}
		}
	case ".mp3", ".aac":
		if string(data[:3]) == "ID3" {
			// Skip the bounded ID3v2 metadata and check an actual frame sync.
			n := 0
			for _, b := range data[6:10] {
				if b >= 128 {
					return ""
				}
				n = n<<7 | int(b)
			}
			if n+14 > len(data) {
				return ""
			}
			data = data[n+10:]
		}
		if ext == ".mp3" && data[0] == 0xff && data[1]&0xe6 == 0xe2 && data[1]&0x18 != 0x08 && data[2]&0x0c != 0x0c {
			return "audio/mpeg"
		}
		if ext == ".aac" && data[0] == 0xff && data[1]&0xf6 == 0xf0 {
			return "audio/aac"
		}
	}
	return ""
}
