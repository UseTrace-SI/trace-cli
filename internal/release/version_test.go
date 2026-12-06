package release

import "testing"

func mustRef(t *testing.T, s string) Version {
	t.Helper()
	v, ok := ParseRef(s, 0)
	if !ok {
		t.Fatalf("ParseRef(%q) failed", s)
	}
	return v
}

func TestReleaseEpochOrdering(t *testing.T) {
	for _, tc := range []struct {
		name            string
		latest, current string
		want            bool
	}{
		{"epoch 1 0.0.1 over 1.1.0-solo.4", "1:0.0.1", "0:1.1.0-solo.4", true},
		{"epoch 1 0.0.1 over v1.0.0", "1:0.0.1", "0:v1.0.0", true},
		{"epoch 0 never over epoch 1", "0:9.9.9", "1:0.0.1", false},
		{"equal", "1:0.0.1", "1:v0.0.1", false},
		{"build metadata ignored", "1:0.0.1+abc", "1:0.0.1", false},
		{"same epoch uses semver", "1:0.0.2", "1:0.0.1", true},
		{"same epoch older", "1:0.0.1", "1:0.0.2", false},
		{"release over its prerelease", "1:0.1.0", "1:0.1.0-rc.1", true},
		{"prerelease below release", "1:0.1.0-rc.1", "1:0.1.0", false},
		{"numeric prerelease order", "0:1.1.0-solo.10", "0:1.1.0-solo.9", true},
		{"alphanumeric over numeric", "1:0.1.0-rc.a", "1:0.1.0-rc.1", true},
		{"longer prerelease wins", "1:0.1.0-rc.1.1", "1:0.1.0-rc.1", true},
		{"lexical prerelease", "1:0.1.0-beta", "1:0.1.0-alpha", true},
		{"legacy table: 1.0.0 vs solo", "0:1.0.0", "0:1.1.0-solo.1", false},
		{"legacy table: release over solo", "0:1.1.0", "0:1.1.0-solo.2", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Newer(mustRef(t, tc.latest), mustRef(t, tc.current)); got != tc.want {
				t.Fatalf("Newer(%s, %s) = %v, want %v", tc.latest, tc.current, got, tc.want)
			}
		})
	}
}

func TestParseSemverRejectsMalformed(t *testing.T) {
	for _, s := range []string{"", "bad", "dev", "1.0", "1.0.0.0", "01.0.0", "1.0.0-", "1.0.0-01", "1.0.0-a..b", "1.0.0+", "1.0.0-a_b", "-1.0.0", "1.0.0 ", "1.0.0\n", "vv1.0.0", "1.0.x"} {
		if _, ok := ParseSemver(s, 1); ok {
			t.Errorf("ParseSemver(%q) accepted", s)
		}
	}
	for _, s := range []string{"1000:1.0.0", "x:1.0.0", "01:1.0.0", ":1.0.0", "-1:1.0.0"} {
		if _, ok := ParseRef(s, 0); ok {
			t.Errorf("ParseRef(%q) accepted", s)
		}
	}
	if _, ok := ParseSemver("1.0.0", -1); ok {
		t.Error("negative epoch accepted")
	}
}

func TestBinaryEpochDefaultsAndLdflags(t *testing.T) {
	saved := Epoch
	defer func() { Epoch = saved }()
	for value, want := range map[string]int{"1": 1, "0": 0, "2": 2, "": DefaultEpoch, "x": DefaultEpoch, "-1": DefaultEpoch, "1000": DefaultEpoch} {
		Epoch = value
		if got := BinaryEpoch(); got != want {
			t.Errorf("Epoch=%q: BinaryEpoch() = %d, want %d", value, got, want)
		}
	}
	Epoch = saved
	if BinaryEpoch() != 1 || DefaultEpoch != 1 {
		t.Fatalf("the 0.0.1 line must default to epoch 1, got %d", BinaryEpoch())
	}
}
