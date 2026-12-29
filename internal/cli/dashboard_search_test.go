package cli

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/engine"
)

func findLines(t *testing.T, h http.Handler, query, needle string, status int, want ...int) {
	t.Helper()
	req := httptest.NewRequest("GET", dashboardSearchPath+query, nil)
	req.Host = "127.0.0.1:8787"
	req.AddCookie(validDashboardCookie())
	req.Header.Set("X-Trace-Find", base64.RawURLEncoding.EncodeToString([]byte(needle)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != status || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("search returned %d, wanted %d", rec.Code, status)
	}
	if status == http.StatusOK {
		got := dashboardDecode[[]int](t, rec.Body.String())
		if got == nil || !slices.Equal(got, want) {
			t.Fatalf("search lines = %v, wanted %v", got, want)
		}
	}
}

func TestDashboardFindRecordedLines(t *testing.T) {
	r := newRewriteRepo(t, map[string]string{"sample.txt": "old\n"})
	const secret = "private block marker"
	body := "Café.* café.*\r\n" + strings.Repeat("plain\n", 97) + "<private>\n" + secret + "\n" + secret + "\n</private>\nCAFÉ.*\n\tfinal text "
	r.agentTurn("prompt canary", map[string]string{"sample.txt": body, "empty.txt": "", "wrong.bin": "x\x00"})
	reader, err := engine.OpenReadOnly(r.root)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	h := newDashboardHandler(reader, 8787, testDashboardToken)
	get := dashboardGet(t, h)
	version := dashboardDecode[dashboardSource](t, get("/api/lines?path=sample.txt", 200)).Version
	base := "?path=sample.txt&version=" + version
	for _, tc := range []struct {
		needle string
		want   []int
	}{
		{"café.*", []int{1, 103}},
		{"é.", []int{1, 103}},
		{"Café.+", nil},
		{secret, nil},
		{"prompt canary", nil},
		{"final text ", []int{104}},
		{"missing", nil},
	} {
		findLines(t, h, base, tc.needle, 200, tc.want...)
	}
	findLines(t, h, base+"&case=1", "CAFÉ.*", 200, 103)
	findLines(t, h, base+"&case=1", "Café.*", 200, 1)
	findLines(t, h, base+"&case=1", "cAfé", 200)
	empty := dashboardDecode[dashboardSource](t, get("/api/lines?path=empty.txt", 200)).Version
	findLines(t, h, "?path=empty.txt&version="+empty, "x", 200)
	findLines(t, h, "?path=wrong.bin&version="+version, "x", 422)
	findLines(t, h, "?path=empty.txt&version="+version, "x", 409)
	for _, needle := range []string{"", "\n", "\x00", "a\rb", "\xfa", strings.Repeat("x", 2049)} {
		findLines(t, h, base, needle, 400)
	}
	for _, query := range []string{"", "?path=sample.txt", "?path=sample.txt&version=bad", base + "&case=0", base + "&case=1&case=1", base + "&path=a", base + "&version=" + version, base + "&q=private", base + "&line=100"} {
		findLines(t, h, query, "x", 400)
	}
	get(dashboardSearchPath+base, 400)
	if dashboardRequest(h, "GET", dashboardSearchPath+base, "127.0.0.1:8787", nil).Code != 403 || dashboardRequest(h, "POST", dashboardSearchPath+base, "127.0.0.1:8787", validDashboardCookie()).Code != 405 {
		t.Fatal("search must use authenticated, read-only dashboard access")
	}
	r.write("sample.txt", strings.Replace(body, "plain", "other", 1))
	findLines(t, h, base, "other", 409)
	r.write("unrecorded.txt", "plain")
	findLines(t, h, "?path=unrecorded.txt&version="+version, "plain", 404)
	r.write(".traceignore", "sample.txt\n")
	findLines(t, h, base, "plain", 404)
}

func TestDashboardFindPinnedLines(t *testing.T) {
	r, _, _ := dashboardReviewClone(t, true)
	r.write("limits.txt", "uncommitted work\n")
	h, _ := reviewDashboard(r)
	const query = "?path=limits.txt"
	for _, needle := range []string{"private prompt", "uncommitted", "claude-code"} {
		findLines(t, h, query, needle, 200)
	}
	findLines(t, h, query, "RETRIES", 200, 1)
	findLines(t, h, query+"&case=1", "RETRIES", 200)
	findLines(t, h, query+"&version="+strings.Repeat("1", 64), "timeout", 400)
	findLines(t, h, "?path=other.txt", "no note", 404)
	r.git("commit", "-qm", "new version", "--", "limits.txt")
	findLines(t, h, query, "timeout 45", 200, 2)
	r.write(".traceignore", "limits.txt\n")
	findLines(t, h, query, "retries", 404)
}
