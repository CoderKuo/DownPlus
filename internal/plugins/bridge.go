package plugins

import (
	"encoding/json"
	"encoding/xml"
	"io"
	"net/url"
	"path"
	"strings"

	"golang.org/x/net/html"
)

type bridge struct {
	req             request
	out             response
	fetch           func(string) (string, error)
	calls, requests int
	fatal           error
}

func (b *bridge) call(method, args string) string {
	if b.fatal != nil {
		return ""
	}
	b.calls++
	if b.calls > 512 || len(args) > maxFrame {
		b.fatal = ErrLimit
		return ""
	}
	var params []string
	if strictJSON([]byte(args), &params) != nil || len(params) < 1 || len(params) > 2 {
		return ""
	}
	v, err := b.handle(method, params)
	if err != nil {
		if err == ErrDenied || err == ErrLimit {
			b.fatal = err
		}
		return ""
	}
	data, err := json.Marshal(v)
	if err != nil || len(data) > maxFrame {
		b.fatal = ErrLimit
		return ""
	}
	return string(data)
}

func (b *bridge) handle(method string, params []string) (any, error) {
	key := params[0]
	p := b.req.Permissions
	if len(key) > maxBody {
		return nil, ErrLimit
	}
	switch method {
	case "http":
		if !p.allows(key) {
			return nil, ErrDenied
		}
		b.requests++
		if b.requests > maxRequests {
			return nil, ErrLimit
		}
		return b.fetch(key)
	case "url":
		if len(params) != 2 {
			return nil, ErrRuntime
		}
		return urlFields(key, params[1])
	case "read", "write", "delete":
		if !p.Storage || !keyPattern.MatchString(key) {
			return nil, ErrDenied
		}
		switch method {
		case "write":
			if len(params) != 2 || len(params[1]) > 8192 {
				return nil, ErrLimit
			}
			b.out.Storage[key] = params[1]
			if !validKV(b.out.Storage) {
				return nil, ErrLimit
			}
		case "delete":
			delete(b.out.Storage, key)
		case "read":
			if v, ok := b.out.Storage[key]; ok {
				return v, nil
			}
		}
	case "setting":
		if !p.Settings || !keyPattern.MatchString(key) {
			return nil, ErrDenied
		}
		if v, ok := b.req.Settings[key]; ok {
			return v, nil
		}
	case "translation":
		if v, ok := b.req.Translations[key]; ok {
			return v, nil
		}
		return key, nil
	case "message":
		if !p.UI || !plain(key, 512) || len(b.out.Effects.Messages) >= 8 || strings.ContainsAny(key, "<>") {
			return nil, ErrDenied
		}
		b.out.Effects.Messages = append(b.out.Effects.Messages, key)
	case "task":
		var f Format
		if !p.Task || len(b.out.Effects.Tasks) >= 16 || strictJSON([]byte(key), &f) != nil || !p.validFormat(f) {
			return nil, ErrDenied
		}
		b.out.Effects.Tasks = append(b.out.Effects.Tasks, f)
	case "info":
		b.out.Info++
	case "warn":
		b.out.Warnings++
	case "text", "links":
		return parseHTML(key, method == "links")
	case "xml":
		if len(params) != 2 || !keyPattern.MatchString(params[1]) {
			return nil, ErrRuntime
		}
		return xmlValues(key, params[1])
	case "media":
		return media(key), nil
	default:
		return nil, ErrDenied
	}
	return nil, nil
}

func urlFields(raw, base string) (map[string]any, error) {
	if base != "" {
		b, ok := secureURL(base)
		if !ok || len(raw) > maxURL {
			return nil, ErrRuntime
		}
		ref, err := url.Parse(raw)
		if err != nil {
			return nil, ErrRuntime
		}
		raw = b.ResolveReference(ref).String()
	}
	u, ok := secureURL(raw)
	if !ok {
		return nil, ErrRuntime
	}
	params, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, ErrRuntime
	}
	search := ""
	if u.RawQuery != "" {
		search = "?" + u.RawQuery
	}
	return map[string]any{"href": u.String(), "protocol": "https:", "host": u.Host, "hostname": u.Host, "origin": "https://" + u.Host, "pathname": u.EscapedPath(), "search": search, "params": params}, nil
}

func parseHTML(src string, links bool) (any, error) {
	tokens := html.NewTokenizer(strings.NewReader(src))
	var text strings.Builder
	urls := []string{}
	skip := false
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			if tokens.Err() != io.EOF {
				return nil, ErrRuntime
			}
			if links {
				return urls, nil
			}
			return strings.TrimSpace(text.String()), nil
		case html.StartTagToken, html.SelfClosingTagToken:
			t := tokens.Token()
			switch t.Data {
			case "script", "style":
				skip = true
			case "a":
				if links {
					for _, a := range t.Attr {
						if a.Key == "href" && len(urls) < 256 && len(a.Val) <= maxURL {
							urls = append(urls, a.Val)
						}
					}
				}
			}
		case html.EndTagToken:
			if name, _ := tokens.TagName(); string(name) == "script" || string(name) == "style" {
				skip = false
			}
		case html.TextToken:
			if !skip && !links {
				text.Write(tokens.Text())
				text.WriteByte(' ')
			}
		}
	}
}
func xmlValues(src, name string) ([]string, error) {
	d := xml.NewDecoder(strings.NewReader(src))
	values := []string{}
	for {
		t, err := d.Token()
		if err == io.EOF {
			return values, nil
		}
		if err != nil {
			return nil, ErrRuntime
		}
		switch token := t.(type) {
		case xml.Directive:
			return nil, ErrDenied
		case xml.StartElement:
			if token.Name.Local == name {
				var text string
				if d.DecodeElement(&text, &token) != nil {
					return nil, ErrRuntime
				}
				if len(values) >= 256 {
					return nil, ErrLimit
				}
				values = append(values, text)
			}
		}
	}
}
func media(name string) map[string]string {
	if u, ok := secureURL(name); ok {
		name = u.Path
	}
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	kind := "other"
	switch ext {
	case "mp4", "mkv", "mov", "webm", "avi", "m3u8", "mpd":
		kind = "video"
	case "aac", "flac", "m4a", "mp3", "ogg", "opus", "wav":
		kind = "audio"
	case "avif", "gif", "heic", "jpg", "jpeg", "png", "webp":
		kind = "image"
	case "pdf", "doc", "docx", "epub", "txt", "md", "xls", "xlsx", "ppt", "pptx":
		kind = "document"
	case "7z", "zip", "rar", "tar", "gz", "bz2", "xz":
		kind = "archive"
	}
	return map[string]string{"extension": ext, "kind": kind}
}
