package shared

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzValidID: an accepted id is 1..MaxID bytes of the documented alphabet starting alphanumeric.
func FuzzValidID(f *testing.F) {
	for _, s := range []string{"", "a", "-a", "a-b_c.d:e", "a b", strings.Repeat("a", MaxID), strings.Repeat("a", MaxID+1), "é"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !ValidID(s) {
			return
		}
		if s == "" || len(s) > MaxID || !isAlnum(s[0]) {
			t.Fatalf("ValidID(%q) accepted a malformed id", s)
		}
		for i := 0; i < len(s); i++ {
			if !isAlnum(s[i]) && !strings.ContainsRune(".:_-", rune(s[i])) {
				t.Fatalf("ValidID(%q) accepted byte %q", s, s[i])
			}
		}
	})
}

// FuzzValidTextN: accepted text is trimmed, non-empty, within the limit and free of control characters.
func FuzzValidTextN(f *testing.F) {
	for _, s := range []string{"", " ", "a", " a", "a ", "a\tb", "a\x7fb", "日本語", "a\u00a0"} {
		f.Add(s, 5)
	}
	f.Fuzz(func(t *testing.T, s string, limit int) {
		if !ValidTextN(s, limit) {
			return
		}
		if s == "" || s != strings.TrimSpace(s) || utf8.RuneCountInString(s) > limit {
			t.Fatalf("ValidTextN(%q, %d) accepted bad text", s, limit)
		}
		for _, r := range s {
			if r < 0x20 || r == 0x7f {
				t.Fatalf("ValidTextN(%q, %d) accepted control character %q", s, limit, r)
			}
		}
	})
}
