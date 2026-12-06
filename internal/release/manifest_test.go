package release

import (
	"fmt"
	"strings"
	"testing"
)

func TestManifestReleaseEpoch(t *testing.T) {
	current0, _ := ParseSemver("1.1.0-solo.4", 0)
	currentV1, _ := ParseSemver("v1.0.0", 0)
	current1, _ := ParseSemver("0.0.1", 1)
	for _, tc := range []struct {
		name    string
		body    string
		current Version
		newer   bool
		wantErr bool
	}{
		{"1.1.0-solo.4 to epoch 1 0.0.1", `{"version":"0.0.1","release_epoch":1}`, current0, true, false},
		{"v1.0.0 to epoch 1 0.0.1", `{"version":"0.0.1","release_epoch":1}`, currentV1, true, false},
		{"equal", `{"version":"0.0.1","release_epoch":1}`, current1, false, false},
		{"no epoch field is epoch 0", `{"version":"1.1.0-solo.4"}`, current1, false, false},
		{"no epoch field: old line still compares by semver", `{"version":"1.1.0-solo.5"}`, current0, true, false},
		{"unknown fields allowed", `{"version":"0.0.2","release_epoch":1,"origin":"https://usetrace.si","artifacts":[{"name":"x"}]}`, current1, true, false},
		{"malformed version", `{"version":"latest","release_epoch":1}`, current1, false, true},
		{"missing version", `{"release_epoch":1}`, current1, false, true},
		{"negative epoch", `{"version":"0.0.1","release_epoch":-1}`, current1, false, true},
		{"fractional epoch", `{"version":"0.0.1","release_epoch":1.5}`, current1, false, true},
		{"string epoch", `{"version":"0.0.1","release_epoch":"1"}`, current1, false, true},
		{"huge epoch", `{"version":"0.0.1","release_epoch":100000}`, current1, false, true},
		{"not json", `<html>`, current1, false, true},
		{"trailing data", `{"version":"0.0.1"} {"version":"9.9.9"}`, current1, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := ParseManifest([]byte(tc.body))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil && Newer(m.Latest, tc.current) != tc.newer {
				t.Fatalf("Newer(%s, %s) = %v", m.Latest.Ref(), tc.current.Ref(), !tc.newer)
			}
		})
	}
}

func TestManifestSizeBound(t *testing.T) {
	big := `{"version":"0.0.1","pad":"` + strings.Repeat("a", MaxManifestBytes) + `"}`
	if _, err := ReadManifest(strings.NewReader(big)); err == nil {
		t.Fatal("oversized manifest accepted")
	}
	var yanked []string
	for i := 0; i <= MaxYanked; i++ {
		yanked = append(yanked, fmt.Sprintf(`"0.0.%d"`, i))
	}
	if _, err := ParseManifest([]byte(`{"version":"0.0.1","yanked":[` + strings.Join(yanked, ",") + `]}`)); err == nil {
		t.Fatal("too many yanked entries accepted")
	}
}

func TestYankedVersions(t *testing.T) {
	m, err := ParseManifest([]byte(`{"version":"0.0.3","release_epoch":1,"yanked":["0.0.2","0:1.0.0","v0.0.1+build",7,"not-a-version","1:0.0.9"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.Ignored != 2 {
		t.Fatalf("Ignored = %d, want 2", m.Ignored)
	}
	for ref, want := range map[string]bool{"1:0.0.2": true, "1:0.0.1": true, "1:0.0.9": true, "0:1.0.0": true, "1:1.0.0": false, "1:0.0.3": false, "0:0.0.2": false} {
		if got := m.IsYanked(mustRef(t, ref)); got != want {
			t.Errorf("IsYanked(%s) = %v, want %v", ref, got, want)
		}
	}
}

func TestAdvisoryRanges(t *testing.T) {
	body := `{"version":"0.0.4","release_epoch":1,"advisories":[
	 {"id":"TRACE-2026-001","severity":"high","summary":"Brain leaked credentials","url":"https://usetrace.si/security","affected":[">=0.0.1 <0.0.3","0:1.1.0-solo.4"]},
	 {"id":"TRACE-2026-002","severity":"low","summary":"cosmetic","affected":["<=0:1.0.0"]},
	 {"id":"bad id","severity":"high","summary":"x","affected":["0.0.1"]},
	 {"id":"TRACE-3","severity":"urgent","summary":"x","affected":["0.0.1"]},
	 {"id":"TRACE-4","severity":"high","summary":"line\u001b[2Kspoof","affected":["0.0.1"]},
	 {"id":"TRACE-5","severity":"high","summary":"x","url":"http://usetrace.si","affected":["0.0.1"]},
	 {"id":"TRACE-6","severity":"high","summary":"x","url":"https://user:pw@usetrace.si","affected":["0.0.1"]},
	 {"id":"TRACE-7","severity":"high","summary":"x","affected":[]},
	 {"id":"TRACE-8","severity":"high","summary":"x","affected":["~0.0.1"]},
	 {"id":"TRACE-9","severity":"high","summary":"x","affected":[">=0.0.1 <0.0.2 >0.0.0 <=0.0.9 =0.0.1"]},
	 {"id":"TRACE-10","severity":"high","summary":"","affected":["0.0.1"]},
	 {"id":"TRACE-11","severity":"high","summary":"bidi\u202espoof","affected":["0.0.1"]},
	 "not an object"
	]}`
	m, err := ParseManifest([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Advisories) != 2 || m.Ignored != 11 {
		t.Fatalf("advisories = %d, ignored = %d", len(m.Advisories), m.Ignored)
	}
	for ref, want := range map[string][]string{
		"1:0.0.1":        {"TRACE-2026-001"},
		"1:0.0.2-rc.1":   {"TRACE-2026-001"},
		"1:0.0.3":        nil,
		"0:1.1.0-solo.4": {"TRACE-2026-001"},
		"0:1.0.0":        {"TRACE-2026-002"},
		"0:0.9.0":        {"TRACE-2026-002"},
		"0:1.1.0-solo.5": nil,
	} {
		var got []string
		for _, a := range m.AdvisoriesFor(mustRef(t, ref)) {
			got = append(got, a.ID)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("AdvisoriesFor(%s) = %v, want %v", ref, got, want)
		}
	}
}

func TestManifestEncodeRoundTrip(t *testing.T) {
	m, err := ParseManifest([]byte(`{"version":"0.0.4","release_epoch":1,"yanked":["0.0.2","0:1.0.0"],"advisories":[{"id":"T-1","severity":"critical","summary":"s","affected":[">=0.0.1 <0.0.3"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	again, err := ParseManifest(b)
	if err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	if again.Latest.Ref() != "1:0.0.4" || !again.IsYanked(mustRef(t, "1:0.0.2")) || !again.IsYanked(mustRef(t, "0:1.0.0")) || again.IsYanked(mustRef(t, "1:1.0.0")) {
		t.Fatalf("round trip lost data: %s", b)
	}
	if len(again.AdvisoriesFor(mustRef(t, "1:0.0.2"))) != 1 || len(again.AdvisoriesFor(mustRef(t, "1:0.0.3"))) != 0 {
		t.Fatalf("round trip lost advisory ranges: %s", b)
	}
	// A cached manifest without an epoch must not acquire one.
	m0, _ := ParseManifest([]byte(`{"version":"1.1.0-solo.4"}`))
	b, _ = m0.Encode()
	again, _ = ParseManifest(b)
	if again.Latest.Ref() != "0:1.1.0-solo.4" {
		t.Fatalf("epoch changed in round trip: %s", b)
	}
}
