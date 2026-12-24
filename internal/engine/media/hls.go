package media

import (
	"math"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

func badHLS() error { return invalid("HLS 清单格式、轨道或字节范围无效") }

// Quoted values may contain commas (notably CODECS and human-readable names).
func attributes(line string) (map[string]string, error) {
	out := make(map[string]string)
	for line != "" {
		key, rest, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if _, exists := out[key]; exists || !ok || key == "" || strings.Contains(key, ",") {
			return nil, badHLS()
		}
		rest = strings.TrimSpace(rest)
		var value string
		if strings.HasPrefix(rest, `"`) {
			value, rest, ok = strings.Cut(rest[1:], `"`)
			rest = strings.TrimSpace(rest)
			if !ok || rest != "" && rest[0] != ',' {
				return nil, badHLS()
			}
			line = strings.TrimPrefix(rest, ",")
		} else {
			value, line, _ = strings.Cut(rest, ",")
			value = strings.TrimSpace(value)
		}
		if value == "" || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return nil, badHLS()
		}
		out[key] = value
	}
	return out, nil
}

func decimal(s string) (int64, bool) {
	n, err := strconv.ParseUint(s, 10, 63)
	return int64(n), err == nil
}

func hlsSegment(base *url.URL, ref, byteRange string, prev segment) (segment, *url.URL, error) {
	if strings.Contains(ref, "{$") {
		return segment{}, nil, invalid("暂不支持 HLS 变量引用")
	}
	u, err := resolve(base, ref)
	if err != nil {
		return segment{}, nil, err
	}
	s := segment{uri: u.String()}
	if byteRange != "" {
		length, offset, explicit := strings.Cut(byteRange, "@")
		var ok bool
		if s.length, ok = decimal(length); !ok || s.length == 0 {
			return segment{}, nil, badHLS()
		}
		if explicit {
			if s.start, ok = decimal(offset); !ok {
				return segment{}, nil, badHLS()
			}
		} else {
			if prev.uri != s.uri || prev.length == 0 {
				return segment{}, nil, badHLS()
			}
			s.start = prev.start + prev.length
		}
		if s.start > math.MaxInt64-s.length {
			return segment{}, nil, badHLS()
		}
	}
	return s, u, nil
}

type variant struct {
	stream     *track
	audio, sub string
}

func (c *catalog) hls(data string, base *url.URL, kind string) error {
	first, rest, _ := strings.Cut(data, "\n")
	if strings.TrimSpace(first) != "#EXTM3U" {
		return badHLS()
	}
	var variants []variant
	groups := map[string][]*track{}
	rends := make(map[string]bool)
	leaf := &track{kind: kind, key: "single", quality: quality(0, 0, 0)}
	var pending map[string]string
	var prev, init segment
	var byteRange string
	var timeline strings.Builder
	var ended bool
	for line := range strings.SplitSeq(rest, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		tag, arg, _ := strings.Cut(line, ":")
		if strings.HasPrefix(line, "#") {
			tag = strings.ToUpper(strings.TrimSpace(tag))
		}
		switch tag {
		case "#EXT-X-KEY", "#EXT-X-SESSION-KEY":
			a, err := attributes(arg)
			if err != nil || tag == "#EXT-X-SESSION-KEY" || len(a) != 1 || a["METHOD"] != "NONE" {
				return protected()
			}
		case "#EXT-X-GAP", "#EXT-X-I-FRAMES-ONLY", "#EXT-X-DISCONTINUITY":
			return invalid("不支持含缺失分片、仅关键帧或时间线切换的 HLS 清单")
		case "#EXT-X-ENDLIST":
			ended = true
		case "#EXT-X-STREAM-INF":
			if pending != nil {
				return badHLS()
			}
			a, err := attributes(arg)
			if err != nil {
				return err
			}
			pending = a
		case "#EXT-X-MEDIA":
			a, err := attributes(arg)
			if err != nil {
				return err
			}
			k := a["TYPE"]
			if k != "AUDIO" && k != "SUBTITLES" {
				continue
			}
			if a["GROUP-ID"] == "" || len(a["GROUP-ID"]) > 256 || len(a["NAME"]) > 256 || len(a["LANGUAGE"]) > 80 {
				return badHLS()
			}
			group := k + ":" + a["GROUP-ID"]
			tr := &track{kind: "audio", label: a["NAME"], language: a["LANGUAGE"], defaultTrack: a["DEFAULT"] == "YES"}
			if tr.label == "" {
				tr.label = tr.language
			}
			if tr.label == "" {
				return badHLS()
			}
			tr.key = group + "\x00" + tr.label
			if rends[tr.key] {
				return badHLS()
			}
			if len(rends) >= maxOptions {
				return tooLarge()
			}
			rends[tr.key] = true
			if k == "SUBTITLES" {
				tr.kind = "subtitle"
			}
			if a["URI"] != "" {
				u, err := resolve(base, a["URI"])
				if err != nil {
					return err
				}
				tr.playlist = u.String()
			} else if k == "SUBTITLES" {
				return badHLS()
			}
			if len(groups[group]) >= maxOptions || len(groups) > maxOptions {
				return tooLarge()
			}
			groups[group] = append(groups[group], tr)
		case "#EXT-X-MAP":
			a, err := attributes(arg)
			if err != nil {
				return err
			}
			seg, _, err := hlsSegment(base, a["URI"], a["BYTERANGE"], init)
			if err != nil {
				return err
			}
			if seg == init {
				continue
			}
			if len(leaf.parts) > 0 {
				return invalid("暂不支持中途切换初始化分片")
			}
			init = seg
			if err = c.add(leaf, seg); err != nil {
				return err
			}
			leaf.demux = "mov"
		case "#EXT-X-BYTERANGE":
			if byteRange != "" || arg == "" {
				return badHLS()
			}
			byteRange = arg
		case "#EXT-X-MEDIA-SEQUENCE", "#EXTINF":
			value, _, _ := strings.Cut(arg, ",")
			timeline.WriteString(tag + ":" + value + "\n")
		default:
			if strings.HasPrefix(line, "#") {
				continue
			}
			if ended {
				return badHLS()
			}
			if pending != nil {
				if len(variants) >= maxOptions {
					return tooLarge()
				}
				u, err := resolve(base, line)
				if err != nil {
					return err
				}
				w, h, _ := strings.Cut(pending["RESOLUTION"], "x")
				width, _ := decimal(w)
				height, _ := decimal(h)
				rate, _ := decimal(pending["BANDWIDTH"])
				tr := &track{kind: "video", playlist: u.String(), height: height, bandwidth: rate, quality: quality(width, height, rate)}
				tr.key = digest(strconv.Itoa(len(variants)) + "\x00" + u.EscapedPath() + "\x00" + tr.quality + "\x00" + pending["CODECS"])
				variants = append(variants, variant{tr, pending["AUDIO"], pending["SUBTITLES"]})
				pending = nil
				continue
			}
			seg, u, err := hlsSegment(base, line, byteRange, prev)
			if err != nil {
				return err
			}
			if leaf.demux == "" {
				leaf.demux = container(u, "", kind)
			}
			if err = c.add(leaf, seg); err != nil {
				return err
			}
			prev, byteRange = seg, ""
		}
	}
	if pending != nil || byteRange != "" {
		return badHLS()
	}
	if len(variants) > 0 {
		if len(leaf.parts) != 0 {
			return badHLS()
		}
		for _, v := range variants {
			audio, subs := groups["AUDIO:"+v.audio], groups["SUBTITLES:"+v.sub]
			if v.audio != "" && len(audio) == 0 || v.sub != "" && len(subs) == 0 {
				return badHLS()
			}
			if err := c.combine("hls", v.stream, audio, subs); err != nil {
				return err
			}
		}
		return nil
	}
	if !ended {
		return live()
	}
	if prev.uri == "" {
		return badHLS()
	}
	leaf.layout = digest(timeline.String())
	return c.combine("hls", leaf, nil, nil)
}
