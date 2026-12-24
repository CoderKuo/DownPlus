package media

import (
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type dashLevel struct {
	Bases    []string      `xml:"BaseURL"`
	Template *dashTemplate `xml:"SegmentTemplate"`
	List     *dashList     `xml:"SegmentList"`
	Base     *dashBase     `xml:"SegmentBase"`
}

type dashMPD struct {
	XMLName  xml.Name `xml:"MPD"`
	Type     string   `xml:"type,attr"`
	Duration string   `xml:"mediaPresentationDuration,attr"`
	dashLevel
	Periods []struct {
		dashLevel
		Duration string `xml:"duration,attr"`
		Start    string `xml:"start,attr"`
		Sets     []struct {
			dashLevel
			Type   string    `xml:"contentType,attr"`
			Mime   string    `xml:"mimeType,attr"`
			Lang   string    `xml:"lang,attr"`
			Codecs string    `xml:"codecs,attr"`
			Label  string    `xml:"Label"`
			Reps   []dashRep `xml:"Representation"`
		} `xml:"AdaptationSet"`
	} `xml:"Period"`
}

type dashRep struct {
	dashLevel
	ID        string `xml:"id,attr"`
	Width     int64  `xml:"width,attr"`
	Height    int64  `xml:"height,attr"`
	Bandwidth int64  `xml:"bandwidth,attr"`
	Mime      string `xml:"mimeType,attr"`
	Lang      string `xml:"lang,attr"`
	Codecs    string `xml:"codecs,attr"`
}

type dashBase struct {
	Init *struct {
		Source string `xml:"sourceURL,attr"`
		Range  string `xml:"range,attr"`
	} `xml:"Initialization"`
}

type dashList struct {
	dashBase
	URLs []struct {
		Media string `xml:"media,attr"`
		Range string `xml:"mediaRange,attr"`
	} `xml:"SegmentURL"`
}

type dashTemplate struct {
	Media     string     `xml:"media,attr"`
	Init      string     `xml:"initialization,attr"`
	Timescale *int64     `xml:"timescale,attr"`
	Duration  *int64     `xml:"duration,attr"`
	Start     *int64     `xml:"startNumber,attr"`
	End       *int64     `xml:"endNumber,attr"`
	Offset    *int64     `xml:"presentationTimeOffset,attr"`
	Timeline  []dashTime `xml:"SegmentTimeline>S"`
}

type dashTime struct {
	Time     *int64 `xml:"t,attr"`
	Duration int64  `xml:"d,attr"`
	Repeat   int64  `xml:"r,attr"`
}

func badDASH() error { return invalid("MPD 清单格式、时间线或分片范围无效") }

func checkMPD(data string) error {
	d := xml.NewDecoder(strings.NewReader(data))
	depth, roots := 0, 0
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return badDASH()
		}
		switch v := tok.(type) {
		case xml.Directive:
			return badDASH()
		case xml.StartElement:
			if depth == 0 {
				roots++
			}
			depth++
			if depth > 32 || roots > 1 {
				return badDASH()
			}
			switch strings.ToLower(v.Name.Local) {
			case "contentprotection", "pssh", "protectionheader", "laurl", "protection":
				return protected()
			}
			for _, a := range v.Attr {
				switch strings.ToLower(a.Name.Local) {
				case "default_kid":
					return protected()
				case "href":
					return invalid("不支持引用外部 XML 的清单")
				}
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && strings.TrimSpace(string(v)) != "" {
				return badDASH()
			}
		}
	}
	return nil
}

func first(values ...string) string {
	for _, s := range values {
		if s != "" {
			return s
		}
	}
	return ""
}

func (c *catalog) dash(data string, base *url.URL) error {
	if err := checkMPD(data); err != nil {
		return err
	}
	var m dashMPD
	if err := xml.Unmarshal([]byte(data), &m); err != nil {
		return badDASH()
	}
	if m.Type != "" && m.Type != "static" {
		return live()
	}
	if len(m.Periods) != 1 {
		return invalid("仅支持单个 Period 的静态 MPD 清单")
	}
	period := m.Periods[0]
	seconds, err := duration(first(period.Duration, m.Duration))
	if err != nil {
		return err
	}
	if period.Duration == "" && seconds > 0 && period.Start != "" {
		start, err := duration(period.Start)
		if err != nil || start >= seconds {
			return badDASH()
		}
		seconds -= start
	}
	var videos, audios, subs []*track
	for i, set := range period.Sets {
		for j, r := range set.Reps {
			if len(videos)+len(audios)+len(subs) >= maxOptions {
				return tooLarge()
			}
			mime := strings.ToLower(first(r.Mime, set.Mime))
			codec := first(r.Codecs, set.Codecs)
			kind := set.Type
			if kind == "" {
				kind, _, _ = strings.Cut(mime, "/")
			}
			switch {
			case kind == "text" || kind == "subtitle" || strings.HasPrefix(codec, "wvtt"):
				if strings.HasPrefix(codec, "stpp") || strings.Contains(mime, "ttml") {
					continue
				}
				kind = "subtitle"
			case kind == "audio" || kind == "video":
			case kind == "":
				kind = "video"
			default:
				continue
			}
			if r.Width < 0 || r.Height < 0 || r.Bandwidth < 0 || len(r.ID) > 256 || len(set.Label) > 256 || len(set.Lang)+len(r.Lang) > 128 {
				return badDASH()
			}
			tr := &track{kind: kind, language: first(r.Lang, set.Lang), height: r.Height, bandwidth: r.Bandwidth, quality: quality(r.Width, r.Height, r.Bandwidth)}
			tr.label = first(set.Label, tr.language, r.ID, tr.quality)
			tr.key = fmt.Sprintf("%d/%d/%s/%s/%s", i, j, r.ID, tr.quality, digest(codec+"\x00"+tr.language))
			if err := c.representation(tr, base, mime, seconds, r, m.dashLevel, period.dashLevel, set.dashLevel, r.dashLevel); err != nil {
				return err
			}
			switch kind {
			case "video":
				videos = append(videos, tr)
			case "audio":
				audios = append(audios, tr)
			case "subtitle":
				subs = append(subs, tr)
			}
		}
	}
	if len(videos) == 0 {
		videos, audios = audios, nil
	}
	for _, v := range videos {
		if err := c.combine("dash", v, audios, subs); err != nil {
			return err
		}
	}
	return nil
}

func (c *catalog) representation(tr *track, base *url.URL, mime string, seconds float64, r dashRep, levels ...dashLevel) error {
	var list dashList
	var tpl dashTemplate
	var mode string
	var explicitBase bool
	for _, l := range levels {
		if len(l.Bases) > 0 {
			u, err := resolve(base, l.Bases[0])
			if err != nil {
				return err
			}
			base = u
			explicitBase = !strings.HasSuffix(base.Path, "/")
		}
		switch {
		case l.Template != nil:
			mode = "template"
			t := l.Template
			tpl.Media = first(t.Media, tpl.Media)
			tpl.Init = first(t.Init, tpl.Init)
			if t.Timescale != nil {
				tpl.Timescale = t.Timescale
			}
			if t.Duration != nil {
				tpl.Duration = t.Duration
			}
			if t.Start != nil {
				tpl.Start = t.Start
			}
			if t.End != nil {
				tpl.End = t.End
			}
			if t.Offset != nil {
				tpl.Offset = t.Offset
			}
			if len(t.Timeline) > 0 {
				tpl.Timeline = t.Timeline
			}
		case l.List != nil:
			mode = "list"
			if l.List.Init != nil {
				list.Init = l.List.Init
			}
			if len(l.List.URLs) > 0 {
				list.URLs = l.List.URLs
			}
		case l.Base != nil:
			mode = "base"
			if l.Base.Init != nil && l.Base.Init.Source != "" {
				return invalid("不支持外置初始化文件的 SegmentBase")
			}
		}
	}
	add := func(ref, span string) error {
		u := base
		if ref != "" {
			var err error
			u, err = resolve(base, ref)
			if err != nil {
				return err
			}
		} else if !explicitBase {
			return badDASH()
		}
		s := segment{uri: u.String()}
		if span != "" {
			a, b, ok := strings.Cut(span, "-")
			start, okA := decimal(a)
			end, okB := decimal(b)
			if !ok || !okA || !okB || end < start || end == math.MaxInt64 {
				return badDASH()
			}
			s.start, s.length = start, end-start+1
		}
		if tr.demux == "" {
			tr.demux = container(u, mime, tr.kind)
		}
		return c.add(tr, s)
	}
	switch mode {
	case "list":
		if len(list.URLs) == 0 {
			return badDASH()
		}
		if list.Init != nil {
			if err := add(list.Init.Source, list.Init.Range); err != nil {
				return err
			}
		}
		for _, p := range list.URLs {
			if err := add(p.Media, p.Range); err != nil {
				return err
			}
		}
	case "template":
		if err := tpl.expand(r, seconds, tr, add); err != nil {
			return err
		}
	default:
		// SegmentBase typically points at a complete indexed file. Request it
		// once, including its original initialization and index boxes.
		return add("", "")
	}
	return nil
}

var isoDuration = regexp.MustCompile(`^P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+(?:\.\d+)?)S)?)?$`)

func duration(value string) (float64, error) {
	if value == "" {
		return 0, nil
	}
	m := isoDuration.FindStringSubmatch(value)
	if m == nil || value == "P" || value == "PT" {
		return 0, badDASH()
	}
	var s float64
	for i, unit := range []float64{86400, 3600, 60, 1} {
		if m[i+1] != "" {
			n, err := strconv.ParseFloat(m[i+1], 64)
			if err != nil {
				return 0, badDASH()
			}
			s += n * unit
		}
	}
	if s > math.MaxInt32 {
		return 0, badDASH()
	}
	return s, nil
}

func valueOr(v *int64, def int64) int64 {
	if v == nil {
		return def
	}
	return *v
}

func (t dashTemplate) expand(r dashRep, seconds float64, tr *track, add func(string, string) error) error {
	scale, number, offset := valueOr(t.Timescale, 1), valueOr(t.Start, 1), valueOr(t.Offset, 0)
	if t.Media == "" || scale <= 0 || scale > math.MaxUint32 || number < 0 || number > math.MaxInt64-maxSegments || offset < 0 || t.End != nil && *t.End < number {
		return badDASH()
	}
	// A fractional final tick still belongs to a media segment. Avoid a
	// spurious extra tick when floating-point conversion rounded upward.
	ticks := math.Ceil(math.Nextafter(seconds*float64(scale), 0))
	if ticks >= float64(math.MaxInt64-offset) {
		return badDASH()
	}
	if t.Init != "" {
		ref, err := substitute(t.Init, r, number, 0)
		if err != nil {
			return err
		}
		if err = add(ref, ""); err != nil {
			return err
		}
	}
	var current, count int64
	var identity strings.Builder
	emit := func(n, d int64) error {
		if n <= 0 || d <= 0 || current < 0 || n > (math.MaxInt64-current)/d {
			return badDASH()
		}
		if n > maxSegments-count {
			return tooLarge()
		}
		if t.End != nil && number+n-1 > *t.End {
			return badDASH()
		}
		fmt.Fprintf(&identity, "%d:%d:%d;", current, d, n)
		for range n {
			ref, err := substitute(t.Media, r, number, current)
			if err != nil {
				return err
			}
			if err = add(ref, ""); err != nil {
				return err
			}
			current += d
			number++
		}
		count += n
		return nil
	}
	if len(t.Timeline) == 0 {
		d := valueOr(t.Duration, 0)
		if d <= 0 {
			return badDASH()
		}
		n := int64(0)
		if t.End != nil {
			n = *t.End - number + 1
		} else if ticks > 0 {
			n = (int64(ticks)-1)/d + 1
		}
		if err := emit(n, d); err != nil {
			return err
		}
	} else {
		for i, s := range t.Timeline {
			current = valueOr(s.Time, current)
			if s.Duration <= 0 || current < 0 || s.Repeat < -1 || s.Repeat >= maxSegments {
				return badDASH()
			}
			n := s.Repeat + 1
			if s.Repeat == -1 {
				end := int64(ticks) + offset
				if i+1 < len(t.Timeline) {
					end = valueOr(t.Timeline[i+1].Time, 0)
				}
				if end <= current {
					return badDASH()
				}
				n = (end-current-1)/s.Duration + 1
			}
			if err := emit(n, s.Duration); err != nil {
				return err
			}
		}
	}
	tr.layout = digest(fmt.Sprintf("%d:%d:%s", scale, offset, identity.String()))
	return nil
}

func substitute(pattern string, r dashRep, number, at int64) (string, error) {
	var out strings.Builder
	for pattern != "" {
		prefix, rest, found := strings.Cut(pattern, "$")
		out.WriteString(prefix)
		if !found {
			break
		}
		key, remain, ok := strings.Cut(rest, "$")
		if !ok {
			return "", badDASH()
		}
		pattern = remain
		switch key {
		case "":
			out.WriteByte('$')
		case "RepresentationID":
			if r.ID == "" {
				return "", badDASH()
			}
			out.WriteString(r.ID)
		default:
			name, spec, hasFormat := strings.Cut(key, "%")
			var v int64
			switch name {
			case "Number":
				v = number
			case "Time":
				v = at
			case "Bandwidth":
				v = r.Bandwidth
			default:
				return "", badDASH()
			}
			var width int64
			if hasFormat {
				if !strings.HasPrefix(spec, "0") || !strings.HasSuffix(spec, "d") {
					return "", badDASH()
				}
				width, ok = decimal(spec[1 : len(spec)-1])
				if !ok || width > 20 {
					return "", badDASH()
				}
			}
			fmt.Fprintf(&out, "%0*d", int(width), v)
		}
		if out.Len() > maxURL {
			return "", tooLarge()
		}
	}
	if out.Len() == 0 || out.Len() > maxURL {
		return "", badDASH()
	}
	return out.String(), nil
}
