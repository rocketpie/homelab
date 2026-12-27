package loginid

import (
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"encoding/hex"
	"strings"
)

//go:embed words.txt
var wordData string

func parseWords(data string) []string {
	var result []string
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		result = append(result, strings.Fields(line)...)
	}
	return result
}

var words = parseWords(wordData)

// FromHash derives a stable two-word login ID from a stored token hash. The
// value is never persisted separately; callers derive it from login_tokens.token_hash.
func FromHash(hash string) string {
	decoded, err := hex.DecodeString(hash)
	if err != nil || len(decoded) < 4 {
		sum := sha256.Sum256([]byte(hash))
		decoded = sum[:]
	}

	first := int(binary.BigEndian.Uint16(decoded[0:2])) % len(words)
	second := int(binary.BigEndian.Uint16(decoded[2:4])) % len(words)
	if second == first {
		second = (second + 1) % len(words)
	}
	return words[first] + "-" + words[second]
}
