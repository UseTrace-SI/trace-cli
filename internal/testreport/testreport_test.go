package testreport

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func readFixture(t *testing.T, name string) *Report {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	report, err := Read(name, f)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return report
}

func describe(c Case) string {
	name := c.Name
	if len(c.Titles) > 0 {
		name = strings.Join(c.Titles, " | ")
	}
	if c.Whole() {
		name = "(whole)"
	}
	return strings.Join([]string{string(c.Status), c.Suite, c.Class, c.File, name, c.Why}, "; ")
}

// The fixtures were written by the real runners: Go 1.27.5, gotestsum 1.13,
// go-junit-report 2.1, pytest 9.2, Jest 30.5, jest-junit 17, Vitest 5.1,
// Node 22.23 and Mocha 12. Each ran tests that pass, fail, are skipped or
// planned, take a table, and a file or package that does not load.
func TestReadRealReports(t *testing.T) {
	const js, shop = "/home/runner/work/shop/shop/", "example.com/shop/"
	for name, want := range map[string]struct {
		format string
		cases  []string
	}{
		"go-test.json": {Go, []string{
			"failed; " + shop + "broken; ; ; (whole); it did not build",
			"skipped; " + shop + "none; ; ; (whole); ",
			"passed; " + shop + "pay; ; ; TestRetry/times_1/x; ",
			"passed; " + shop + "pay; ; ; TestRetry/times_2/x; ",
			"passed; " + shop + "pay; ; ; TestRetry; ",
			"skipped; " + shop + "pay; ; ; TestLater; ",
			"failed; " + shop + "pay; ; ; TestBroken/a; ",
			"passed; " + shop + "pay; ; ; TestBroken/b; ",
			"failed; " + shop + "pay; ; ; TestBroken; ",
			"passed; " + shop + "pay; ; ; FuzzRetry/seed#0; ",
			"passed; " + shop + "pay; ; ; FuzzRetry; ",
			"passed; " + shop + "pay; ; ; ExampleRetry; ",
			"failed; " + shop + "pay; ; ; (whole); ",
		}},
		"gotestsum.xml": {JUnit, []string{
			"failed; " + shop + "broken; TestMain; ; (whole); it could not be loaded",
			"failed; " + shop + "pay; " + shop + "pay; ; TestBroken/a; ",
			"failed; " + shop + "pay; " + shop + "pay; ; TestBroken; ",
			"skipped; " + shop + "pay; " + shop + "pay; ; TestLater; ",
			"passed; " + shop + "pay; " + shop + "pay; ; TestRetry/times_1/x; ",
			"passed; " + shop + "pay; " + shop + "pay; ; TestRetry/times_2/x; ",
			"passed; " + shop + "pay; " + shop + "pay; ; TestRetry; ",
			"passed; " + shop + "pay; " + shop + "pay; ; TestBroken/b; ",
			"passed; " + shop + "pay; " + shop + "pay; ; FuzzRetry/seed#0; ",
			"passed; " + shop + "pay; " + shop + "pay; ; FuzzRetry; ",
			"passed; " + shop + "pay; " + shop + "pay; ; ExampleRetry; ",
		}},
		"go-junit-report.xml": {JUnit, []string{
			"failed; " + shop + "broken; " + shop + "broken; ; (whole); it could not be loaded",
			"passed; " + shop + "pay; " + shop + "pay; ; TestRetry; ",
			"passed; " + shop + "pay; " + shop + "pay; ; TestRetry/times_1/x; ",
			"passed; " + shop + "pay; " + shop + "pay; ; TestRetry/times_2/x; ",
			"skipped; " + shop + "pay; " + shop + "pay; ; TestLater; ",
			"failed; " + shop + "pay; " + shop + "pay; ; TestBroken; ",
			"failed; " + shop + "pay; " + shop + "pay; ; TestBroken/a; ",
			"passed; " + shop + "pay; " + shop + "pay; ; TestBroken/b; ",
			"passed; " + shop + "pay; " + shop + "pay; ; FuzzRetry; ",
			"passed; " + shop + "pay; " + shop + "pay; ; FuzzRetry/seed#0; ",
			"passed; " + shop + "pay; " + shop + "pay; ; ExampleRetry; ",
		}},
		"pytest.xml":        {JUnit, pytestCases("", "")},
		"pytest-xunit1.xml": {JUnit, pytestCases("tests/unit/test_import_error.py", "tests/unit/test_pay.py")},
		"jest.json":         {Jest, append([]string{"failed; ; ; " + js + "src/broken.test.js; (whole); it could not be loaded"}, jestCases("", "", js+"src/pay.test.js", " | ", "skipped")...)},
		"vitest.json":       {Jest, jestCases("", "", js+"vit/pay.test.mjs", " | ", "skipped")},
		// A planned test looks like one that passed here.
		"jest-junit.xml":      {JUnit, jestCases("pay", "*", "", " ", "passed")},
		"jest-junit-file.xml": {JUnit, jestCases("pay", "*", "src/pay.test.js", " ", "passed")},
		"vitest.xml":          {JUnit, jestCases("vit/pay.test.mjs", "vit/pay.test.mjs", "", " > ", "skipped")},
		"node.xml": {JUnit, []string{
			"passed; retry; test; ; pay | retry | doubles > once; ",
			"skipped; retry; test; ; pay | retry | later; ",
			"skipped; retry; test; ; pay | retry | one day; ",
			"failed; retry; test; ; pay | retry | is broken; ",
			"passed; ; test; ; stands alone; ",
		}},
		"mocha.json": {Mocha, []string{
			"passed; ; ; " + js + "moc/pay.test.js; stands alone; ",
			"passed; ; ; " + js + "moc/pay.test.js; pay retry doubles > once; ",
			"skipped; ; ; " + js + "moc/pay.test.js; pay retry later; ",
			"skipped; ; ; " + js + "moc/pay.test.js; pay retry one day; ",
			"failed; ; ; " + js + "moc/pay.test.js; pay retry is broken; ",
		}},
	} {
		report := readFixture(t, name)
		var got []string
		for _, c := range report.Cases {
			got = append(got, describe(c))
		}
		if report.Format != want.format || !slices.Equal(got, want.cases) {
			t.Errorf("%s (%s):\n  %s\nwant (%s):\n  %s", name, report.Format, strings.Join(got, "\n  "), want.format, strings.Join(want.cases, "\n  "))
		}
	}
}

func pytestCases(broken, file string) []string {
	const module = "tests.unit.test_pay"
	return []string{
		"failed; pytest; tests.unit.test_import_error; " + broken + "; (whole); it could not be loaded",
		"passed; pytest; " + module + "; " + file + "; test_retry; ",
		"passed; pytest; " + module + "; " + file + "; test_table[1-2]; ",
		"passed; pytest; " + module + "; " + file + "; test_table[2-4]; ",
		"skipped; pytest; " + module + "; " + file + "; test_later; ",
		"skipped; pytest; " + module + "; " + file + "; test_known_bad; ", // it failed, as expected
		"passed; pytest; " + module + "; " + file + "; test_better_now; ",
		"failed; pytest; " + module + "; " + file + "; test_broken; ",
		"passed; pytest; " + module + ".TestPay; " + file + "; test_method; ",
		"passed; pytest; " + module + ".TestPay.TestInner; " + file + "; test_inner; ",
		"passed; pytest; " + module + ".Old; " + file + "; test_old; ",
		"failed; pytest; " + module + "; " + file + "; test_setup_error; ",
	}
}

func jestCases(suite, class, file, separator, planned string) []string {
	var out []string
	for _, c := range [][2]string{{"passed", "doubles > once"}, {"passed", "gives 1 for 2"}, {"passed", "gives 2 for 4"}, {"skipped", "later"}, {planned, "one day"}, {"failed", "is broken"}, {"passed", ""}} {
		name := "pay" + separator + "retry" + separator + c[1]
		if c[1] == "" {
			name = "stands alone"
		}
		in := class
		if class == "*" {
			in = name
		}
		out = append(out, strings.Join([]string{c[0], suite, in, file, name, ""}, "; "))
	}
	return out
}

func TestReadStreamsThatStopEarly(t *testing.T) {
	event := func(action, test string) string {
		return fmt.Sprintf(`{"Action":%q,"Package":"p","Test":%q}`, action, test) + "\n"
	}
	// The run was killed: what had not ended did not pass.
	report, err := Read("r", strings.NewReader("make: running\n"+event("start", "")+event("run", "TestA")+event("pass", "TestA")+event("run", "TestB")))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range report.Cases {
		got = append(got, describe(c))
	}
	want := []string{"passed; p; ; ; TestA; ", "failed; p; ; ; (whole); it did not finish", "failed; p; ; ; TestB; it did not finish"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	// A package can fail although each of its tests passed.
	report, err = Read("r", strings.NewReader(event("start", "")+event("run", "TestA")+event("pass", "TestA")+event("fail", "")))
	if err != nil || describe(report.Cases[1]) != "failed; p; ; ; (whole); it failed outside its tests" {
		t.Errorf("%v, %+v", err, report)
	}
}

func TestReadJUnitWithoutCases(t *testing.T) {
	for xml, want := range map[string]string{
		`<testsuite name="a" tests="3" failures="0"/>`:                                            "passed; a; ; ; (whole); ",
		`<testsuite name="a" tests="3" failures="1"/>`:                                            "failed; a; ; ; (whole); it failed outside its tests",
		`<testsuite name="a" tests="3" skipped="3"/>`:                                             "skipped; a; ; ; (whole); ",
		`<testsuite name="a" tests="0"/>`:                                                         "",
		`<testsuite name="a" tests="1" errors="1"><testcase classname="c" name="n"/></testsuite>`: "passed; a; c; ; n; |failed; a; ; ; (whole); it failed outside its tests",
		`<testsuites tests="1"><testsuite name="a" file="f.js"><testcase classname="c" name="n" time="1,234.5"/></testsuite></testsuites>`: "passed; a; c; f.js; n; ",
		"\xef\xbb\xbf<?xml version=\"1.0\"?>\n<testsuites/>": "",
	} {
		report, err := Read("r", strings.NewReader(xml))
		if err != nil {
			t.Errorf("%s: %v", xml, err)
			continue
		}
		var got []string
		for _, c := range report.Cases {
			got = append(got, describe(c))
		}
		if strings.Join(got, "|") != want {
			t.Errorf("%s: %q, want %q", xml, strings.Join(got, "|"), want)
		}
	}
	report, _ := Read("r", strings.NewReader(`<testsuite><testcase classname="c" name="n" time="1,234.5"/></testsuite>`))
	if report.Cases[0].MS != 1234500 {
		t.Errorf("a time with a thousands separator: %d ms", report.Cases[0].MS)
	}
}

// A result that could not be read could be a failure, so none of a damaged
// report counts.
func TestDamagedReports(t *testing.T) {
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		whole, err := os.ReadFile(filepath.Join("testdata", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		cut := string(whole[:len(whole)*2/3])
		report, err := Read(entry.Name(), strings.NewReader(cut))
		if err == nil {
			t.Errorf("%s: cut off and still read as %d results", entry.Name(), len(report.Cases))
		} else if errors.Is(err, ErrUnknown) || !strings.Contains(err.Error(), "damaged") {
			t.Errorf("%s: %v", entry.Name(), err)
		}
	}
	for name, text := range map[string]string{"nothing": "", "text": "ok  \tp\t0.1s\n", "html": "<html><body/></html>", "json": `{"a":1}`, "list": `[{"testResults":[]}]`, "package.json": `{"name":"x","tests":[]}`, "no assertions": `{"testResults":[{"name":"a"}]}`, "tests in Mocha": `{"stats":{},"tests":3}`} {
		if report, err := Read(name, strings.NewReader(text)); !errors.Is(err, ErrUnknown) {
			t.Errorf("%s: %+v, %v", name, report, err)
		}
	}
	long := strings.Repeat("x", maxNameBytes+1)
	if _, err := Read("r", strings.NewReader(`<testsuite><testcase classname="c" name="`+long+`"/></testsuite>`)); err == nil {
		t.Error("a very long name was accepted")
	}
	if _, err := Read("r", strings.NewReader(strings.Repeat("<testsuite>", 5_000_000))); err == nil || !strings.Contains(err.Error(), "nested") {
		t.Errorf("suites nested without end: %v", err)
	}
}

func TestReadPath(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const good = `<testsuite name="a"><testcase classname="c" name="n"/></testsuite>`
	write("unit/junit.xml", good)
	write("package.json", `{"name":"x"}`)
	write("coverage.xml", `<coverage/>`)
	write("notes.txt", good)
	write("cut.xml", good[:40])
	outside := filepath.Join(t.TempDir(), "secret.xml")
	if err := os.WriteFile(outside, []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	linked := os.Symlink(outside, filepath.Join(dir, "link.xml")) == nil
	// What a damaged report does not say could be a failure.
	if _, err := ReadPath(dir); err == nil || !strings.Contains(err.Error(), "cut.xml") {
		t.Errorf("a directory with a damaged report: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "cut.xml")); err != nil {
		t.Fatal(err)
	}
	reports, err := ReadPath(dir)
	if err != nil || len(reports) != 1 || reports[0].Source != "unit/junit.xml" {
		t.Errorf("read %+v, %v (link made: %v)", reports, err, linked)
	}
	if one, err := ReadPath(filepath.Join(dir, "unit", "junit.xml")); err != nil || len(one) != 1 || one[0].Source != "junit.xml" {
		t.Errorf("one file: %+v, %v", one, err)
	}
	if _, err := ReadPath(filepath.Join(dir, "package.json")); !errors.Is(err, ErrUnknown) {
		t.Errorf("a named file that is no report: %v", err)
	}
	if _, err := ReadPath(filepath.Join(dir, "none")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing path: %v", err)
	}
	if files, err := Files(filepath.Join(dir, "none")); err != nil || len(files) != 0 {
		t.Errorf("files of a missing path: %v, %v", files, err)
	}
}

func TestPackKeepsEverything(t *testing.T) {
	entries, err := os.ReadDir("testdata")
	if err != nil {
		t.Fatal(err)
	}
	var reports []Report
	for _, entry := range entries {
		reports = append(reports, *readFixture(t, entry.Name()))
	}
	text, err := Pack(reports)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Unpack(text)
	if err != nil || !reflect.DeepEqual(back, reports) {
		t.Errorf("the stored results differ: %v", err)
	}
	if got, err := Unpack(""); got != nil || err != nil {
		t.Errorf("no results: %v, %v", got, err)
	}
	pack := func(text string) string {
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		if _, err := io.WriteString(w, text); err != nil {
			t.Fatal(err)
		}
		w.Close()
		return base64.StdEncoding.EncodeToString(b.Bytes())
	}
	for name, bad := range map[string]string{"no text": "%%", "not packed": "aGVsbG8=", "cut": text[:len(text)/2], "no reports": pack(`{"a":1}`),
		"an unknown status": pack(`[{"format":"go","cases":[{"name":"a","status":"fine"}]}]`), "a bomb": pack(strings.Repeat(" ", MaxBytes+2))} {
		if got, err := Unpack(bad); err == nil {
			t.Errorf("%s was read as %+v", name, got)
		}
	}
	// 40,000 results of a large suite stay small.
	large := Report{Format: Go}
	for i := range 40_000 {
		large.Cases = append(large.Cases, Case{Suite: fmt.Sprintf("example.com/shop/p%d", i%50), Name: fmt.Sprintf("TestNumber%d/case_%d", i/7, i), Status: Passed, MS: int64(i % 90)})
	}
	if text, err := Pack([]Report{large}); err != nil || len(text) > 512<<10 {
		t.Errorf("40,000 results take %d bytes, %v", len(text), err)
	}
}

func TestNamesOfReports(t *testing.T) {
	root := t.TempDir()
	file := func(name string) string { return filepath.Join(root, filepath.FromSlash(name)) }
	reports := []Report{{Source: "a secret", Cases: []Case{{File: file("src/a.test.js"), Titles: []string{"secret", "x"}, Name: "secret x"}, {File: "src/b.test.js"}, {File: filepath.Join(filepath.Dir(root), "c.test.js")}}}}
	InRepo(reports, root)
	Map(reports, func(s string) string { return strings.ReplaceAll(s, "secret", "[x]") })
	cases := reports[0].Cases
	if cases[0].File != "src/a.test.js" || !cases[0].InRepo || cases[1].File != "src/b.test.js" || cases[1].InRepo || cases[2].InRepo {
		t.Errorf("paths: %+v", cases)
	}
	if reports[0].Source != "a [x]" || cases[0].Name != "[x] x" || cases[0].Titles[0] != "[x]" {
		t.Errorf("names: %+v", reports)
	}
}

func FuzzRead(f *testing.F) {
	entries, err := os.ReadDir("testdata")
	if err != nil {
		f.Fatal(err)
	}
	for _, entry := range entries {
		if data, err := os.ReadFile(filepath.Join("testdata", entry.Name())); err == nil {
			f.Add(string(data))
		}
	}
	f.Fuzz(func(t *testing.T, text string) {
		report, err := Read("fuzz", strings.NewReader(text))
		if err != nil {
			return
		}
		for _, c := range report.Cases {
			if c.Status != Passed && c.Status != Failed && c.Status != Skipped {
				t.Errorf("status %q", c.Status)
			}
		}
	})
}

// A test runner started in a directory that is reached through a link names
// its files by the link, while Trace knows the repository by its real path.
func TestInRepoFollowsLinks(t *testing.T) {
	root, link := t.TempDir(), filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skip(err) // Windows allows links only to some users
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	reports := []Report{{Cases: []Case{{File: filepath.Join(link, "a.test.js")}, {File: filepath.Join(filepath.Dir(link), "b.test.js")}}}}
	InRepo(reports, real)
	if c := reports[0].Cases; c[0].File != "a.test.js" || !c[0].InRepo || c[1].InRepo {
		t.Errorf("%+v", c)
	}
}
