package sources

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"math/bits"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"downplus/internal/task"
)

const (
	ed2kPart = 9728000
	maxED2K  = 256 << 20
)

var (
	errED2K     = errors.New("请检查 ED2K 文件名、大小和文件哈希")
	errNoSource = errors.New("此 ED2K 链接不含已授权的 s=HTTP(S) 文件源，未启用第三方委托")
	errED2KHash = errors.New("ED2K 文件长度或哈希不符，未创建任务")
)

// ED2K's MD4 is only a legacy identifier, not proof of authenticity. Fetch
// exactly the declared bytes from an explicit web source, then bind the task
// to a SHA-256 of those bytes so the engine rechecks the actual download.
func (m *Manager) resolveED2K(parent context.Context, raw string) ([]task.Input, error) {
	parts := strings.Split(raw, "|")
	if len(parts) < 6 || !strings.EqualFold(parts[0], "ed2k://") || !strings.EqualFold(parts[1], "file") || parts[len(parts)-1] != "/" {
		return nil, errED2K
	}
	name, err := url.PathUnescape(parts[2])
	if err != nil || !validName(name) {
		return nil, errFilename
	}
	size, err := strconv.ParseUint(parts[3], 10, 63)
	if err != nil {
		return nil, errED2K
	}
	if size > maxED2K {
		return nil, errors.New("ED2K 网页源预校验仅支持不超过 256 MiB 的文件")
	}
	want, err := hex.DecodeString(parts[4])
	if err != nil || len(want) != 16 {
		return nil, errED2K
	}
	var sources []*url.URL
	seen := make(map[string]bool)
	for _, ext := range parts[5 : len(parts)-1] {
		if ext == "/" {
			break // never use an appended peer/server list
		}
		k, source, ok := strings.Cut(ext, "=")
		if !ok || !strings.EqualFold(k, "s") {
			continue
		}
		if !strings.Contains(source, "://") {
			source, err = url.PathUnescape(source)
			if err != nil {
				return nil, errURL
			}
		}
		u, err := publicURL(source)
		if err != nil {
			return nil, err
		}
		if task.Protocol(u.String()) != "http" {
			return nil, errNoSource
		}
		if !seen[u.String()] {
			seen[u.String()] = true
			sources = append(sources, u)
		}
	}
	if len(sources) == 0 {
		return nil, errNoSource
	}
	if len(sources) > 3 {
		return nil, errors.New("ED2K 最多允许三个已授权的网页源")
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	if err := m.acquire(ctx); err != nil {
		return nil, err
	}
	defer m.release()
	var last error
	for _, u := range sources {
		sum, err := m.verifyWebSource(ctx, u, int64(size), want)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil {
			return []task.Input{{URL: u.String(), Name: name, ExpectedSHA256: sum, SameOriginOnly: true}}, nil
		}
		last = err
	}
	return nil, last
}

func (m *Manager) verifyWebSource(ctx context.Context, u *url.URL, size int64, want []byte) (string, error) {
	req, err := request(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := m.send(req, http.StatusOK)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 && resp.ContentLength != size {
		return "", errED2KHash
	}
	data := make([]byte, min(ed2kPart, size))
	var hashes []byte
	sha := sha256.New()
	for left := size; left > 0; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		part := data[:min(ed2kPart, left)]
		if _, err := io.ReadFull(resp.Body, part); err != nil {
			return "", errED2KHash
		}
		sha.Write(part)
		hash := md4sum(part)
		hashes = append(hashes, hash[:]...)
		left -= int64(len(part))
	}
	var extra [1]byte
	if n, err := io.ReadFull(resp.Body, extra[:]); n != 0 || err != io.EOF {
		return "", errED2KHash
	}
	if !matchesED2K(hashes, size, want) {
		return "", errED2KHash
	}
	return hex.EncodeToString(sha.Sum(nil)), nil
}

func matchesED2K(hashes []byte, size int64, want []byte) bool {
	if len(hashes) == 16 && bytes.Equal(hashes, want) {
		return true
	}
	if len(hashes) != 16 {
		root := md4sum(hashes)
		if bytes.Equal(root[:], want) {
			return true
		}
	}
	// Clients differ on whether a final empty part is included for files
	// whose size is an exact, nonzero multiple of the ED2K part length.
	if size > 0 && size%ed2kPart == 0 {
		empty := md4sum(nil)
		root := md4sum(append(hashes, empty[:]...))
		return bytes.Equal(root[:], want)
	}
	return false
}

// RFC 1320, restricted to one ED2K part or a short list of part digests.
// Not for password storage, signing or any other security-sensitive use.
func md4sum(p []byte) [16]byte {
	h := [4]uint32{0x67452301, 0xefcdab89, 0x98badcfe, 0x10325476}
	n := len(p)
	for len(p) >= 64 {
		md4block(&h, p[:64])
		p = p[64:]
	}
	var pad [128]byte
	copy(pad[:], p)
	pad[len(p)] = 0x80
	end := 64
	if len(p) >= 56 {
		end = 128
	}
	binary.LittleEndian.PutUint64(pad[end-8:], uint64(n)*8)
	for off := 0; off < end; off += 64 {
		md4block(&h, pad[off:off+64])
	}
	var sum [16]byte
	for i, x := range h {
		binary.LittleEndian.PutUint32(sum[4*i:], x)
	}
	return sum
}

func md4block(h *[4]uint32, block []byte) {
	var x [16]uint32
	for i := range x {
		x[i] = binary.LittleEndian.Uint32(block[i*4:])
	}
	a, b, c, d := h[0], h[1], h[2], h[3]
	for i, v := range x {
		f := (b & c) | (^b & d)
		a, b, c, d = d, bits.RotateLeft32(a+f+v, [4]int{3, 7, 11, 19}[i%4]), b, c
	}
	for i := range x {
		g := (b & c) | (c & d) | (b & d)
		v := x[i%4*4+i/4]
		a, b, c, d = d, bits.RotateLeft32(a+g+v+0x5a827999, [4]int{3, 5, 9, 13}[i%4]), b, c
	}
	for i, k := range [16]int{0, 8, 4, 12, 2, 10, 6, 14, 1, 9, 5, 13, 3, 11, 7, 15} {
		v := x[k]
		a, b, c, d = d, bits.RotateLeft32(a+(b^c^d)+v+0x6ed9eba1, [4]int{3, 9, 11, 15}[i%4]), b, c
	}
	h[0] += a
	h[1] += b
	h[2] += c
	h[3] += d
}
