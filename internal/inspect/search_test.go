package inspect

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestFindUsesCurrentView(t *testing.T) {
	const needle = " Café & #未 "
	version := strings.Repeat("1", 64)
	for _, tc := range []struct {
		body          string
		review, valid bool
	}{
		{"[2,109,209]", false, true}, {"[]", true, true},
		{"null", false, false}, {"[209,2]", true, false}, {"[0]", false, false},
		{"[2,2]", true, false}, {"[210]", false, false}, {"[2.5]", true, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if r.Method != "GET" || r.URL.Path != "/api/line-search" || q.Get("path") != "ok.ts" || q.Get("case") != "1" ||
				r.Header.Get("X-Trace-Find") != base64.RawURLEncoding.EncodeToString([]byte(needle)) ||
				r.Header.Get("Cookie") != "fixture=1" || strings.Contains(r.URL.String(), "Caf") ||
				tc.review && len(q) != 2 || !tc.review && (q.Get("version") != version || len(q) != 3) {
				t.Error("search was not bound to the open page")
			}
			io.WriteString(w, tc.body)
		}))
		s := &Session{ctx: context.Background(), project: Project{Files: []string{"ok.ts"}, Review: tc.review}, client: server.Client(), origin: server.URL, cookie: "fixture=1"}
		v := &View{owner: s, path: "ok.ts", total: 209}
		if !tc.review {
			v.version = version
		}
		got, err := s.Find(v, needle, true)
		server.Close()
		if (err == nil) != tc.valid || tc.valid && !tc.review && !slices.Equal(got, []int{2, 109, 209}) {
			t.Errorf("reply %s produced %v and %v", tc.body, got, err)
		}
	}
}

func TestFindRejectsInvalidQueries(t *testing.T) {
	s := new(Session)
	for _, q := range []string{"", "a\rb", "a\nb", "\x00", "\xff", strings.Repeat("ü", 1025)} {
		if _, err := s.Find(&View{owner: s}, q, false); err == nil {
			t.Fatal("accepted an invalid search")
		}
	}
	for _, v := range []*View{nil, {owner: new(Session)}} {
		if _, err := s.Find(v, "x", false); !errors.Is(err, errScope) {
			t.Fatal(err)
		}
		if _, _, err := s.ReadMatch(v, 1); !errors.Is(err, errScope) {
			t.Fatal(err)
		}
	}
}
