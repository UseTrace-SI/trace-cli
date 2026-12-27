package relevant

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/testreport"
)

func fixture(t *testing.T, name string) testreport.Report {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "testreport", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	report, err := testreport.Read(name, f)
	if err != nil {
		t.Fatal(err)
	}
	return *report
}

// shop is the repository the reports in testreport/testdata come from.
var shop = []string{"go.mod", "pay/pay.go", "pay/pay_test.go", "broken/b.go", "src/pay.test.js", "src/broken.test.js", "vit/pay.test.mjs", "moc/pay.test.js",
	"node/pay.test.mjs", "tests/unit/test_pay.py", "tests/unit/test_import_error.py"}

func goTest(name string) companions.Test {
	return companions.Test{ID: name, Scope: "test", File: "pay/pay_test.go", Name: name, Runner: "go", Package: "example.com/shop/pay"}
}

func pyTest(name string) companions.Test {
	class := ""
	if parts := strings.Split(name, "."); len(parts) > 1 {
		class = parts[len(parts)-2]
	}
	return companions.Test{ID: name, Scope: "test", File: "tests/unit/test_pay.py", Name: name, Runner: "pytest", Class: class}
}

func jsTest(file string, titles ...string) companions.Test {
	return companions.Test{ID: file + strings.Join(titles, "/"), Scope: "test", File: file, Name: strings.Join(titles, " > "), Runner: "javascript", Titles: titles,
		Pattern: strings.Contains(strings.Join(titles, ""), "%")}
}

// The reports are real ones; see testreport/testdata.
func TestFindTestsInRealReports(t *testing.T) {
	goCases := map[*companions.Test]string{}
	add := func(cases map[*companions.Test]string, test companions.Test, want string) { cases[&test] = want }
	for name, want := range map[string]string{"TestRetry": "passed", "TestLater": "skipped", "TestBroken": "failed", "FuzzRetry": "passed", "ExampleRetry": "passed",
		"TestRetr": "not_reported", "TestAbsent": "not_reported"} {
		add(goCases, goTest(name), want)
	}
	add(goCases, companions.Test{ID: "b", Scope: "test", File: "broken/b_test.go", Name: "TestB", Runner: "go", Package: "example.com/shop/broken"}, "failed")
	add(goCases, companions.Test{ID: "o", Scope: "test", File: "other/pay_test.go", Name: "TestRetry", Runner: "go", Package: "example.com/shop/other"}, "not_reported")
	add(goCases, companions.Test{ID: "f", Scope: "file", File: "pay/pay_test.go", Name: "pay_test.go", Runner: "go", Package: "example.com/shop/pay"}, "failed")

	pyCases := map[*companions.Test]string{}
	for name, want := range map[string]string{"test_retry": "passed", "test_table": "passed", "test_later": "skipped", "test_known_bad": "skipped", "test_better_now": "passed",
		"test_broken": "failed", "TestPay.test_method": "passed", "TestInner.test_inner": "passed", "Old.test_old": "passed", "test_setup_error": "failed",
		"test_method": "not_reported", "TestPay.test_inner": "not_reported", "test_tabl": "not_reported"} {
		add(pyCases, pyTest(name), want)
	}
	add(pyCases, companions.Test{ID: "i", Scope: "test", File: "tests/unit/test_import_error.py", Name: "test_any", Runner: "pytest"}, "failed")

	scripts := func(file string) map[*companions.Test]string {
		cases := map[*companions.Test]string{}
		add(cases, jsTest(file, "pay", "retry", "doubles > once"), "passed")
		add(cases, jsTest(file, "pay", "retry", "gives %s for %s"), "passed")
		add(cases, jsTest(file, "pay", "retry", "is broken"), "failed")
		add(cases, jsTest(file, "stands alone"), "passed")
		add(cases, jsTest(file, "retry", "is broken"), "not_reported")
		add(cases, jsTest("other/"+filepath.Base(file), "stands alone"), "not_reported")
		add(cases, companions.Test{ID: "suite", Scope: "suite", File: file, Name: "pay", Titles: []string{"pay"}, Runner: "javascript"}, "failed")
		add(cases, companions.Test{ID: "computed", Scope: "test", File: file, Name: "test callback", Runner: "javascript"}, "unclear")
		return cases
	}
	withBroken := func(cases map[*companions.Test]string) map[*companions.Test]string {
		add(cases, jsTest("src/broken.test.js", "anything"), "failed")
		return cases
	}
	noTable := func(cases map[*companions.Test]string, want string) map[*companions.Test]string {
		for test := range cases {
			if test.Pattern {
				cases[test] = want // this run had no table
			}
		}
		return cases
	}
	unclear := func(cases map[*companions.Test]string) map[*companions.Test]string {
		for test, want := range cases {
			if want == "passed" || want == "failed" || strings.HasPrefix(test.File, "other/") {
				cases[test] = "unclear" // the report names no file
			}
			if test.ID == "computed" {
				cases[test] = "not_reported"
			}
		}
		return cases
	}
	for name, cases := range map[string]map[*companions.Test]string{
		"go-test.json": goCases, "gotestsum.xml": goCases, "go-junit-report.xml": goCases,
		"pytest.xml": pyCases, "pytest-xunit1.xml": pyCases,
		"jest.json":           withBroken(scripts("src/pay.test.js")),
		"jest-junit-file.xml": scripts("src/pay.test.js"),
		"jest-junit.xml":      unclear(scripts("src/pay.test.js")),
		"vitest.json":         scripts("vit/pay.test.mjs"),
		"vitest.xml":          scripts("vit/pay.test.mjs"),
		"mocha.json":          noTable(scripts("moc/pay.test.js"), "not_reported"),
		"node.xml":            unclear(noTable(scripts("node/pay.test.mjs"), "not_reported")),
	} {
		x := newIndex([]testreport.Report{fixture(t, name)}, newTree(append([]string{"other/pay.test.js", "other/pay.test.mjs"}, shop...)))
		for test, want := range cases {
			if got, detail := x.look(*test); string(got) != want {
				t.Errorf("%s: %s in %s is %s (%s), want %s", name, test.Name, test.File, got, detail, want)
			}
		}
	}
}

// A path that fits two files is no proof for either.
func TestSettlePaths(t *testing.T) {
	tree := newTree([]string{"src/a.test.js", "pkg/one/src/a.test.js", "pkg/one/src/b.test.js", "pkg/two/src/a.test.js", "pkg/two/src/c.test.js", "tests/test_a.py", "svc/tests/test_a.py", "svc/tests/test_b.py"})
	for name, c := range map[string]struct {
		paths []string
		want  map[string]string
	}{
		"one path, three files":       {[]string{"src/a.test.js"}, map[string]string{"src/a.test.js": "pkg/one/src/a.test.js pkg/two/src/a.test.js src/a.test.js"}},
		"a second path settles it":    {[]string{"src/a.test.js", "src/b.test.js"}, map[string]string{"src/a.test.js": "pkg/one/src/a.test.js", "src/b.test.js": "pkg/one/src/b.test.js"}},
		"two packages in one report":  {[]string{"src/a.test.js", "src/b.test.js", "src/c.test.js"}, map[string]string{"src/a.test.js": "pkg/one/src/a.test.js pkg/two/src/a.test.js", "src/b.test.js": "pkg/one/src/b.test.js", "src/c.test.js": "pkg/two/src/c.test.js"}},
		"absolute paths":              {[]string{"/ci/work/pkg/two/src/a.test.js", "/ci/work/pkg/two/src/c.test.js"}, map[string]string{"/ci/work/pkg/two/src/a.test.js": "pkg/two/src/a.test.js", "/ci/work/pkg/two/src/c.test.js": "pkg/two/src/c.test.js"}},
		"Windows paths":               {[]string{`D:\a\shop\pkg\two\src\c.test.js`}, map[string]string{`D:\a\shop\pkg\two\src\c.test.js`: "pkg/two/src/c.test.js"}},
		"a file of another place":     {[]string{"dist/x.test.js"}, map[string]string{"dist/x.test.js": ""}},
		"only the end must not match": {[]string{"lib/b.test.js"}, map[string]string{"lib/b.test.js": ""}},
	} {
		places := map[string][]place{}
		for _, p := range c.paths {
			places[p] = tree.file(p)
		}
		files := settle(places)
		for p, want := range c.want {
			got := slices.Clone(files[p])
			slices.Sort(got)
			if strings.Join(got, " ") != want {
				t.Errorf("%s: %s means %q, want %q", name, p, strings.Join(got, " "), want)
			}
		}
	}
	report := func(classes ...string) []testreport.Report {
		r := testreport.Report{Format: testreport.JUnit}
		for _, class := range classes {
			r.Cases = append(r.Cases, testreport.Case{Class: class, Name: "test_x", Status: testreport.Passed})
		}
		return []testreport.Report{r}
	}
	look := func(reports []testreport.Report, file string) Outcome {
		got, _ := newIndex(reports, tree).look(companions.Test{Scope: "test", File: file, Name: "test_x", Runner: "pytest"})
		return got
	}
	if got := look(report("tests.test_a"), "tests/test_a.py"); got != TestUnclear {
		t.Errorf("a module that fits two files is %s", got)
	}
	both := report("tests.test_a", "tests.test_b")
	if a, svc := look(both, "tests/test_a.py"), look(both, "svc/tests/test_a.py"); a != TestNotReported || svc != TestPassed {
		t.Errorf("run in svc: tests/test_a.py %s, svc/tests/test_a.py %s", a, svc)
	}
}

func TestSuitesOfGoAndPython(t *testing.T) {
	method := companions.Test{Scope: "test", File: "pay/pay_test.go", Name: "PaySuite.TestRetry", Class: "PaySuite", Runner: "go", Package: "p"}
	run := func(names ...string) *index {
		r := testreport.Report{Format: testreport.Go}
		for _, name := range names {
			status := testreport.Passed
			if strings.HasPrefix(name, "!") {
				name, status = name[1:], testreport.Failed
			}
			r.Cases = append(r.Cases, testreport.Case{Suite: "p", Name: name, Status: status})
		}
		return newIndex([]testreport.Report{r}, newTree(nil))
	}
	for _, c := range []struct {
		names []string
		want  Outcome
	}{
		{[]string{"TestPaySuite", "TestPaySuite/TestRetry"}, TestPassed},
		{[]string{"TestAll", "TestAll/TestRetry"}, TestPassed}, // the only suite with it
		{[]string{"TestPaySuite/TestRetry", "!TestShipSuite/TestRetry"}, TestPassed},
		{[]string{"TestOne/TestRetry", "TestTwo/TestRetry"}, TestUnclear},
		{[]string{"TestRetry"}, TestNotReported},
		{[]string{"TestPaySuite/TestRetry", "!TestPaySuite/TestRetry/case"}, TestPassed}, // its parent decides
		{[]string{"TestPaySuite/TestRetry/a", "!TestPaySuite/TestRetry/b"}, TestFailed},  // without a parent, the parts do
	} {
		if got, detail := run(c.names...).look(method); got != c.want {
			t.Errorf("%q: %s (%s), want %s", c.names, got, detail, c.want)
		}
	}
	r := testreport.Report{Format: testreport.JUnit, Cases: []testreport.Case{
		{Class: "tests.test_a.A.Inner", Name: "test_x", Status: testreport.Passed}, {Class: "tests.test_a.B.Inner", Name: "test_x", Status: testreport.Failed}}}
	x := newIndex([]testreport.Report{r}, newTree([]string{"tests/test_a.py"}))
	if got, _ := x.look(companions.Test{Scope: "test", File: "tests/test_a.py", Name: "Inner.test_x", Class: "Inner", Runner: "pytest"}); got != TestUnclear {
		t.Errorf("a class name used twice in a file: %s", got)
	}
}

func TestTitles(t *testing.T) {
	for _, c := range []struct {
		title, name  string
		filled, want bool
	}{
		{"adds %i to %s", "adds 1 to two", true, true},
		{"adds %i to %s", "adds 1 to", true, false},
		{"adds %i to %s", "adds 1 to two", false, false}, // the text is the title
		{"100% sure", "100% sure", true, true},
		{"of $name", "of Ann Lee", true, true},
		{"${a} is #{b}", "1 is 2", true, true},
		{"costs (a+b)", "costs (a+b)", false, true},
		{"two\n  lines", "two lines", false, true},
		{"add", "add more", false, false},
	} {
		if got := titleMatcher(c.title, c.filled, false)(c.name); got != c.want {
			t.Errorf("%q and %q: %v", c.title, c.name, got)
		}
	}
	if match := titleMatcher("pay", false, true); !match("pay retry") || match("payment") || match("repay x") {
		t.Error("the start of a name must be the whole title")
	}
}

func TestUnknownGoPackageCannotClaimOtherSuites(t *testing.T) {
	for _, c := range []testreport.Case{
		{Class: "other.module", Name: "TestRetry", Status: testreport.Passed},
		{Suite: "something", Name: "TestRetry", Status: testreport.Failed},
	} {
		report := testreport.Report{Format: testreport.JUnit, Cases: []testreport.Case{c}}
		x := newIndex([]testreport.Report{report}, newTree(shop))
		test := goTest("TestRetry")
		test.Package = ""
		if got, why := x.look(test); got != TestUnclear || !strings.Contains(why, "package") {
			t.Errorf("result from %+v: %s (%s), want unclear", c, got, why)
		}
	}
}
