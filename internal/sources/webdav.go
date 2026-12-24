package sources

import (
	"context"
	"encoding/xml"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
)

const davProps = `<?xml version="1.0" encoding="UTF-8"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/><d:getcontentlength/><d:getetag/></d:prop></d:propfind>`

type davResponse struct {
	XMLName   xml.Name `xml:"DAV: multistatus"`
	Responses []struct {
		Href   string `xml:"DAV: href"`
		Status string `xml:"DAV: status"`
		Props  []struct {
			Status string `xml:"DAV: status"`
			Prop   struct {
				Size     string `xml:"DAV: getcontentlength"`
				ETag     string `xml:"DAV: getetag"`
				Resource *struct {
					Collection *struct{} `xml:"DAV: collection"`
				} `xml:"DAV: resourcetype"`
			} `xml:"DAV: prop"`
		} `xml:"DAV: propstat"`
	} `xml:"DAV: response"`
}

func davOK(status string) bool {
	fields := strings.Fields(status)
	return len(fields) >= 2 && strings.HasPrefix(fields[0], "HTTP/") && fields[1] == "200"
}

func (m *Manager) properties(ctx context.Context, u *url.URL, auth string, depth string) (davResponse, error) {
	var doc davResponse
	r, err := cloudRequest(ctx, "PROPFIND", u, auth, strings.NewReader(davProps))
	if err != nil {
		return doc, err
	}
	r.Header.Set("Depth", depth)
	r.Header.Set("Content-Type", "application/xml; charset=utf-8")
	resp, err := m.send(r, http.StatusMultiStatus)
	if err != nil {
		return doc, err
	}
	defer resp.Body.Close()
	if err := decodeXML(ctx, resp.Body, &doc); err != nil {
		return doc, err
	}
	if len(doc.Responses) == 0 || len(doc.Responses) > 1001 {
		return doc, errData
	}
	return doc, nil
}

func davHref(base *url.URL, href string) (*url.URL, error) {
	ref, err := url.Parse(strings.TrimSpace(href))
	if err != nil || ref.Path == "" || !safePath(ref) || ref.Fragment != "" || ref.RawQuery != "" || ref.User != nil {
		return nil, errURL
	}
	u, err := cloudURL(base.ResolveReference(ref).String())
	if err != nil || origin(base) != origin(u) {
		return nil, errURL
	}
	return u, nil
}

// Do not expose server-generated external URLs, queries or paths outside
// the requested collection. A Depth: 1 result includes the collection itself.
func (doc davResponse) entries(base *url.URL) ([]CloudEntry, error) {
	dir := strings.TrimSuffix(base.Path, "/") + "/"
	ref := &url.URL{Scheme: base.Scheme, Host: base.Host, Path: dir}
	out := []CloudEntry{}
	seen := make(map[string]bool)
	valid := false
	for _, res := range doc.Responses {
		u, err := davHref(ref, res.Href)
		if err != nil {
			continue
		}
		p := strings.TrimSuffix(u.Path, "/")
		self := p == strings.TrimSuffix(dir, "/")
		name := path.Base(p)
		if !self && (dir+name != p || !validName(name) || seen[name]) {
			continue
		}
		if res.Status != "" && !davOK(res.Status) {
			if self {
				return nil, errors.New("WebDAV 服务器未授予该目录读取权限")
			}
			continue
		}
		entry := CloudEntry{Name: name, URL: u.String(), Size: -1}
		ok := false
		for _, ps := range res.Props {
			if !davOK(ps.Status) {
				continue
			}
			ok = true
			if ps.Prop.Resource != nil && ps.Prop.Resource.Collection != nil {
				entry.Directory = true
			}
			if n, err := strconv.ParseInt(strings.TrimSpace(ps.Prop.Size), 10, 64); err == nil && n >= 0 {
				entry.Size = n
			}
		}
		if !ok {
			continue
		}
		valid = true
		if !self {
			seen[name] = true
			out = append(out, entry)
		}
	}
	if !valid {
		return nil, errData
	}
	return out, nil
}

// Never issue a recursive operation. Require an explicit non-collection
// resource type and a strong ETag before requesting a delete or move.
func (doc davResponse) fileTag(base *url.URL) (string, error) {
	if len(doc.Responses) != 1 {
		return "", errData
	}
	res := doc.Responses[0]
	u, err := davHref(base, res.Href)
	if err != nil || u.Path != base.Path || res.Status != "" && !davOK(res.Status) {
		return "", errData
	}
	file := false
	var tag string
	for _, ps := range res.Props {
		if !davOK(ps.Status) {
			continue
		}
		if kind := ps.Prop.Resource; kind != nil {
			if kind.Collection != nil {
				return "", errors.New("该操作不支持 WebDAV 目录")
			}
			file = true
		}
		if s := strings.TrimSpace(ps.Prop.ETag); s != "" {
			tag = s
		}
	}
	if !file || len(tag) < 2 || len(tag) > 512 || tag[0] != '"' || tag[len(tag)-1] != '"' || strings.ContainsAny(tag[1:len(tag)-1], "\" ") || !validText(tag) {
		return "", errors.New("操作需要 WebDAV 文件类型和强 ETag，已取消远端更改")
	}
	return tag, nil
}

func (m *Manager) dav(ctx context.Context, q CloudRequest, u *url.URL, auth string) ([]CloudEntry, error) {
	if q.Action == "list" {
		doc, err := m.properties(ctx, u, auth, "1")
		if err != nil {
			return nil, err
		}
		return doc.entries(u)
	}
	method := strings.ToUpper(q.Action)
	if q.Action == "mkdir" {
		method = "MKCOL"
	}
	r, err := cloudRequest(ctx, method, u, auth, nil)
	if err != nil {
		return nil, err
	}
	allowed := []int{http.StatusCreated}
	switch q.Action {
	case "mkdir":
		r.Header.Set("If-None-Match", "*")
	case "move", "delete", "copy":
		doc, err := m.properties(ctx, u, auth, "0")
		if err != nil {
			return nil, err
		}
		tag, err := doc.fileTag(u)
		if err != nil {
			return nil, err
		}
		r.Header.Set("If-Match", tag)
		if q.Action == "delete" {
			allowed = []int{http.StatusOK, http.StatusNoContent}
		} else {
			dst, _ := cloudURL(q.Destination) // validated against the source origin
			r.Header.Set("Destination", dst.String())
			r.Header.Set("Overwrite", "F")
		}
	default:
		return nil, errCloud
	}
	resp, err := m.send(r, allowed...)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	return []CloudEntry{}, nil
}
