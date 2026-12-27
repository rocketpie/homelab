package loginid

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestFromHashIsStableTwoWordID(t *testing.T) {
	raw := "test-browser-token"
	sum := sha256.Sum256([]byte(raw))
	hash := hex.EncodeToString(sum[:])

	first := FromHash(hash)
	second := FromHash(hash)
	if first != second {
		t.Fatalf("login ID is not stable: %q != %q", first, second)
	}

	parts := strings.Split(first, "-")
	if len(parts) < 2 {
		t.Fatalf("expected words joined by a dash, got %q", first)
	}
	for _, part := range parts {
		if part == "" || part != strings.ToLower(part) {
			t.Fatalf("unexpected word in login ID %q", first)
		}
	}
}

func TestParseWordsIgnoresCommentsAndBlankLines(t *testing.T) {
	got := parseWords("# attribution\n\nacid\nacorn\n# trailing\n")
	if len(got) != 2 || got[0] != "acid" || got[1] != "acorn" {
		t.Fatalf("unexpected parsed words: %v", got)
	}
	for _, word := range words {
		if strings.HasPrefix(word, "#") {
			t.Fatalf("comment leaked into word list: %q", word)
		}
	}
}

func TestFromHashHandlesNonHexInput(t *testing.T) {
	if id := FromHash("not-hex"); !strings.Contains(id, "-") {
		t.Fatalf("unexpected login ID: %q", id)
	}
}
