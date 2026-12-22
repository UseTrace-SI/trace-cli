package transcriptio

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOffsetAt(t *testing.T) {
	start := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	var text strings.Builder
	var offsets []int64
	for i := range 2000 { // longer than the tail that is looked at first
		offsets = append(offsets, int64(text.Len()))
		fmt.Fprintf(&text, "{\"n\":%d,\"text\":%q,\"timestamp\":%q}\n", i, strings.Repeat("x", 60), start.Add(time.Duration(i)*time.Second).Format("2006-01-02T15:04:05.000Z"))
	}
	end := int64(text.Len())
	text.WriteString(`{"n":2000,"timest`) // being written
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, []byte(text.String()), 0600); err != nil {
		t.Fatal(err)
	}
	at := func(n float64) int64 { return start.UnixMilli() + int64(n*1000) }
	for _, tc := range []struct {
		name     string
		from, at int64
		want     int64
	}{
		{"everything is older", 0, at(5000), end},
		{"at a record", 0, at(700), offsets[700]},
		{"between two records", 0, at(700.5), offsets[701]},
		{"before the first", 0, at(-10), 0},
		{"from a later record on", offsets[900], at(700), offsets[900]},
		{"in the tail", offsets[1], at(1990), offsets[1990]},
		{"a transcript that shrank", end * 2, at(700), offsets[700]},
	} {
		if got := OffsetAt(path, tc.from, tc.at); got != tc.want {
			t.Errorf("%s: offset %d, want %d", tc.name, got, tc.want)
		}
	}
	if got := OffsetAt(path+".none", 5, at(0)); got != 0 {
		t.Errorf("a missing transcript: offset %d", got)
	}
}
