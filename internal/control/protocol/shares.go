package protocol

import (
	"encoding/base64"
	"strings"
)

// Only the offline envelope crosses the service boundary, never a task or a
// passphrase. All share timestamps use Unix milliseconds, like task timestamps.
const MaxShareCode = 65_536

type PublishShare struct {
	Code       string `json:"code"`
	TTLSeconds int64  `json:"ttlSeconds"`
	MaxReads   int    `json:"maxReads"`
}

type PublishedShare struct {
	ID        string `json:"id"`
	ExpiresAt int64  `json:"expiresAt"`
	MaxReads  int    `json:"maxReads"`
}

type ReceivedShare struct {
	Code      string `json:"code"`
	ExpiresAt int64  `json:"expiresAt"`
}

func ValidShareID(id string) bool {
	if len(id) != 22 {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(id)
	return err == nil && len(b) == 16
}

// Check the bounded ASCII wire format only. The recipient must still verify
// the digest / decrypt locally and validate every resource before previewing.
func ValidShareCode(code string) bool {
	if len(code) > MaxShareCode || !strings.HasPrefix(code, "DP1.") || strings.ContainsAny(code, "\r\n") {
		return false
	}
	parts := strings.SplitN(code[4:], ".", 5)
	if !(len(parts) == 3 && parts[0] == "p" && len(parts[2]) == 43) &&
		!(len(parts) == 4 && parts[0] == "e" && len(parts[1]) == 22 && len(parts[2]) == 16 && len(parts[3]) > 22) {
		return false
	}
	for _, part := range parts[1:] {
		if _, err := base64.RawURLEncoding.Strict().DecodeString(part); part == "" || err != nil {
			return false
		}
	}
	return true
}

func (p PublishShare) Valid() bool {
	return p.TTLSeconds >= 60 && p.TTLSeconds <= 7*24*60*60 && p.MaxReads >= 1 && p.MaxReads <= 100 && ValidShareCode(p.Code)
}
