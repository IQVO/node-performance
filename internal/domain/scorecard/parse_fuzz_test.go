package scorecard

import (
	"strings"
	"testing"
	"time"

	"github.com/claudioed/node-performance/internal/domain/shared"
)

// FuzzNewNodeID: any string either is refused, or is a valid aggregate id without ':' that
// forms a scorecardId which splits back into the same node and window.
func FuzzNewNodeID(f *testing.F) {
	for _, s := range []string{"", "node-0f3a91", "a:b", ":", "-x", "N_1.2", strings.Repeat("a", 65), "é", "a\x00"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		n, err := NewNodeID(s)
		if err != nil {
			return
		}
		if string(n) != s || !shared.ValidID(s) || strings.Contains(s, ":") {
			t.Fatalf("NewNodeID(%q) accepted a bad id", s)
		}
		for _, w := range Windows() {
			node, win, ok := strings.Cut(ScorecardID(n, w), ":")
			if !ok || node != s || Window(win) != w {
				t.Fatalf("scorecardId of (%q, %s) does not split back", s, w)
			}
		}
	})
}

// FuzzParseWindow: only 7d and 30d parse, and a parsed window has a positive duration.
func FuzzParseWindow(f *testing.F) {
	for _, s := range []string{"", "7d", "30d", "7D", " 7d", "7d\n", "1d"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		w, err := ParseWindow(s)
		if err != nil {
			if w != "" {
				t.Fatalf("ParseWindow(%q) returned %q with an error", s, w)
			}
			return
		}
		if (s != "7d" && s != "30d") || string(w) != s || w.Duration() <= 0 {
			t.Fatalf("ParseWindow(%q) = %q", s, w)
		}
	})
}

// FuzzObservationConstructors: no id, kind or instants make a constructor panic, and what it
// returns always passes the validation RecordObservation applies.
func FuzzObservationConstructors(f *testing.F) {
	f.Add("evt", int64(0), int64(1), int64(2), uint8(0))
	f.Add("", int64(-1), int64(0), int64(0), uint8(3))
	f.Add(strings.Repeat("x", 201), int64(5), int64(5), int64(5), uint8(2))
	f.Fuzz(func(t *testing.T, id string, a, b, c int64, which uint8) {
		at, x, y := time.Unix(a, 0), time.Unix(b, 0), time.Unix(c, 0)
		var o Observation
		var err error
		switch which % 6 {
		case 0:
			o, err = NewAcknowledgement(id, KindAckAccepted, at, x, y)
		case 1:
			o, err = NewExpiry(id, at)
		case 2:
			o, err = NewHandover(id, at, x)
		case 3:
			o, err = NewPromiseKept(id, at)
		case 4:
			o, err = NewPromiseBroken(id, at)
		default:
			o, err = NewFeedApplied(id, at)
		}
		if err != nil {
			return
		}
		node, _ := NewNodeID("n1")
		if _, err := Open(node, Window7d, o); err != nil {
			t.Fatalf("a constructed observation %+v is refused by Open: %v", o, err)
		}
	})
}
