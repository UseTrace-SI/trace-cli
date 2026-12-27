package relevant

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/testreport"
)

// tree finds the files of a commit that a report may mean.
type tree struct {
	files  map[string]bool
	byBase map[string][]string // by the last segment
	python map[string][]string // Python modules by their last name
}

func newTree(files []string) *tree {
	t := &tree{files: map[string]bool{}, byBase: map[string][]string{}, python: map[string][]string{}}
	for _, file := range files {
		base := path.Base(file)
		t.files[file] = true
		t.byBase[base] = append(t.byBase[base], file)
		if module, ok := strings.CutSuffix(base, ".py"); ok {
			t.python[module] = append(t.python[module], file)
		}
	}
	return t
}

// place is one way to read a reported path: a file, and what lies between
// the report's root and the repository's.
type place struct{ file, root string }

// align compares a reported path with a repository file. One of them must
// end with the other: a report may be relative to a directory of the
// repository, or start above it.
func align(reported, file []string) (root string, ok bool) {
	for i := 1; i <= min(len(reported), len(file)); i++ {
		if reported[len(reported)-i] != file[len(file)-i] {
			return "", false
		}
	}
	if len(reported) >= len(file) {
		return "above " + strings.Join(reported[:len(reported)-len(file)], "/"), true
	}
	return "below " + strings.Join(file[:len(file)-len(reported)], "/"), true
}

// file lists the readings of a path.
func (t *tree) file(reported string) []place {
	reported = cleanPath(reported)
	var out []place
	for _, file := range t.byBase[path.Base(reported)] {
		if root, ok := align(strings.Split(reported, "/"), strings.Split(file, "/")); ok {
			out = append(out, place{file, root})
		}
	}
	return out
}

// module lists the readings of a dotted Python name as a module and the
// classes in it. The longest module wins, as a class cannot hold modules.
func (t *tree) module(name string) (places []place, classes []string) {
	parts := strings.Split(name, ".")
	for n := len(parts); n > 0; n-- {
		for _, file := range t.python[parts[n-1]] {
			dotted := strings.Split(strings.ReplaceAll(strings.TrimSuffix(file, ".py"), "/", "."), ".")
			if root, ok := align(parts[:n], dotted); ok {
				places = append(places, place{file, root})
			}
		}
		if len(places) > 0 {
			return places, parts[n:]
		}
	}
	return nil, nil
}

func cleanPath(p string) string {
	if strings.Contains(p, `\`) && !strings.Contains(p, "/") {
		p = strings.ReplaceAll(p, `\`, "/")
	}
	return path.Clean(p)
}

// settle picks the files that a report's paths mean. The reports of one run
// share a root, so the root that explains most paths is believed. A path that
// still fits several files keeps them all and proves nothing about any.
func settle(paths map[string][]place) map[string][]string {
	votes := map[string]int{}
	for _, places := range paths {
		for _, p := range places {
			votes[p.root]++
		}
	}
	best := 0
	for _, n := range votes {
		best = max(best, n)
	}
	believed := map[string]bool{}
	for root, n := range votes {
		believed[root] = n == best
	}
	// What the best root cannot explain has another one, and that one may
	// explain more than this path.
	for _, places := range paths {
		if !slices.ContainsFunc(places, func(p place) bool { return votes[p.root] == best }) {
			for _, p := range places {
				believed[p.root] = true
			}
		}
	}
	out := map[string][]string{}
	for reported, places := range paths {
		for _, p := range places {
			if believed[p.root] && !slices.Contains(out[reported], p.file) {
				out[reported] = append(out[reported], p.file)
			}
		}
	}
	return out
}

// result is one reported case where it belongs.
type result struct {
	testreport.Case
	classes []string // of a Python test, outermost first
	// unclear is set when the report may mean another file.
	unclear bool
}

// index holds the results of one run.
type index struct {
	packages map[string][]result // by Go import path
	files    map[string][]result // by repository file
	nowhere  []result            // tests of an unnamed file
}

func newIndex(reports []testreport.Report, t *tree) *index {
	x := &index{packages: map[string][]result{}, files: map[string][]result{}}
	for _, report := range reports {
		x.add(report, t)
	}
	return x
}

func (x *index) add(report testreport.Report, t *tree) {
	type located struct {
		result
		path string
	}
	var cases []located
	paths := map[string][]place{}
	for _, c := range report.Cases {
		if report.Format == testreport.Go {
			x.packages[c.Suite] = append(x.packages[c.Suite], result{Case: c})
			continue
		}
		r := located{result{Case: c}, c.File}
		var places []place
		switch {
		case c.File != "":
			if places = t.file(c.File); c.InRepo && t.files[c.File] {
				places = []place{{c.File, "the repository"}}
			}
			if strings.HasSuffix(c.File, ".py") {
				_, r.classes = t.module(c.Class)
			}
		case isScript(c.Class):
			r.path, places = c.Class, t.file(c.Class)
		default:
			// A dotted Python name, a Go import path from one of the
			// converters, or no place at all.
			if places, r.classes = t.module(c.Class); len(places) > 0 {
				r.path = strings.TrimSuffix(c.Class, strings.Join(append([]string{""}, r.classes...), "."))
				break
			}
			x.packages[c.Class] = append(x.packages[c.Class], r.result)
			if c.Suite != c.Class {
				x.packages[c.Suite] = append(x.packages[c.Suite], r.result)
			}
		}
		if len(places) == 0 {
			x.nowhere = append(x.nowhere, r.result)
			continue
		}
		paths[r.path] = places
		cases = append(cases, r)
	}
	files := settle(paths)
	for _, c := range cases {
		c.unclear = len(files[c.path]) > 1
		for _, file := range files[c.path] {
			x.files[file] = append(x.files[file], c.result)
		}
	}
}

var scriptFile = regexp.MustCompile(`\.[cm]?[jt]sx?$`)

func isScript(name string) bool { return scriptFile.MatchString(name) }

// look says how a test ended in this run, and why that is all there is.
func (x *index) look(test companions.Test) (Outcome, string) {
	var all []result
	runner, _, _ := strings.Cut(test.Runner, ":")
	if runner == "go" {
		// JUnit can omit its class or suite. A missing Go package must
		// never use that empty key to claim another test's outcome.
		if strings.TrimSpace(test.Package) == "" {
			return TestUnclear, "the Go package for this test is unknown"
		}
		all = x.packages[test.Package]
	} else {
		all = x.files[test.File]
	}
	broken, whole := "", Outcome("")
	var cases []result
	for _, r := range all {
		switch {
		case !r.Whole():
			cases = append(cases, r)
		case r.unclear:
		case r.Status == testreport.Failed && r.Why != "":
			broken = r.Why
		case whole == "" || r.Status == testreport.Failed:
			whole = outcomeOf(r.Status)
		}
	}
	if broken != "" {
		return TestFailed, where(runner) + " failed: " + broken
	}
	var mine []result
	switch {
	case test.Scope == "file":
		mine = cases
	case runner == "go":
		var several bool
		if mine, several = goCases(cases, test); several {
			return TestUnclear, "several suites have a test of this name"
		}
	case runner == "pytest":
		var several bool
		if mine, several = pythonCases(cases, test); several {
			return TestUnclear, "several classes of this file have a test of this name"
		}
	default:
		if len(test.Titles) == 0 {
			if len(cases) > 0 {
				return TestUnclear, "its title is computed, so its own result cannot be told from the others"
			}
			break
		}
		mine = scriptCases(cases, test)
		if len(mine) > 0 || len(cases) > 0 {
			break
		}
		if other := scriptCases(x.nowhere, test); len(other) > 0 {
			if other[0].File == "" && !isScript(other[0].Class) {
				return TestUnclear, "a test of this name was reported without its file"
			}
			return TestUnclear, "a test of this name was reported for a file that is not in this commit"
		}
	}
	if len(mine) > 0 {
		if slices.ContainsFunc(mine, func(r result) bool { return r.unclear }) {
			return TestUnclear, "the report's path fits several files"
		}
		return fold(mine)
	}
	if whole != "" && len(cases) == 0 {
		switch {
		case whole == TestSkipped:
			return TestSkipped, where(runner) + " was skipped"
		case test.Scope == "file":
			return whole, ""
		}
		return TestSuiteOnly, "only " + where(runner) + " was reported, as " + string(whole)
	}
	return TestNotReported, ""
}

func where(runner string) string {
	if runner == "go" {
		return "its package"
	}
	return "its file"
}

func outcomeOf(s testreport.Status) Outcome {
	switch s {
	case testreport.Passed:
		return TestPassed
	case testreport.Failed:
		return TestFailed
	}
	return TestSkipped
}

// fold joins the results of one test: its table rows, its repeats, or the
// systems it ran on. One failure decides.
func fold(results []result) (Outcome, string) {
	count := map[testreport.Status]int{}
	for _, r := range results {
		count[r.Status]++
	}
	switch passed, failed := count[testreport.Passed], count[testreport.Failed]; {
	case failed > 0 && passed > 0:
		return TestFailed, "failed " + times(failed, len(results))
	case failed > 0:
		return TestFailed, ""
	case passed > 0 && passed < len(results):
		return TestPassed, "ran " + times(passed, len(results)) + ", the rest was skipped"
	case passed > 0:
		return TestPassed, ""
	}
	return TestSkipped, ""
}

// goCases finds a test function with its subtests, or a method of a testify
// suite, which runs as TestSuite/TestMethod.
func goCases(cases []result, test companions.Test) (mine []result, several bool) {
	method := test.Name[strings.LastIndexByte(test.Name, '.')+1:]
	byRoot := map[string][]result{}
	for _, r := range cases {
		root, rest, _ := strings.Cut(r.Name, "/")
		if test.Class == "" && root == test.Name {
			byRoot[root] = append(byRoot[root], r)
		} else if first, _, _ := strings.Cut(rest, "/"); test.Class != "" && first == method {
			r.Name = rest
			byRoot[root] = append(byRoot[root], r)
		}
	}
	roots := make([]string, 0, len(byRoot))
	for root := range byRoot {
		if len(byRoot) == 1 || strings.Contains(strings.ToLower(root), strings.ToLower(test.Class)) {
			roots = append(roots, root)
		}
	}
	if len(roots) != 1 {
		return nil, len(byRoot) > 0
	}
	// A parent's result includes its subtests.
	for _, r := range byRoot[roots[0]] {
		if r.Name == method {
			mine = append(mine, r)
		}
	}
	if len(mine) == 0 {
		mine = byRoot[roots[0]]
	}
	return mine, false
}

func pythonCases(cases []result, test companions.Test) (mine []result, several bool) {
	method := test.Name[strings.LastIndexByte(test.Name, '.')+1:]
	classes := ""
	for _, r := range cases {
		// The row of a table follows in brackets, or after a space.
		name := r.Name
		if end := strings.IndexAny(name, "[ ("); end > 0 {
			name = name[:end]
		}
		class := ""
		if n := len(r.classes); n > 0 {
			class = r.classes[n-1]
		}
		if name != method || class != test.Class {
			continue
		}
		in := strings.Join(r.classes, ".")
		if len(mine) > 0 && in != classes {
			return nil, true
		}
		classes = in
		mine = append(mine, r)
	}
	return mine, false
}

// titleJoins are how reports join the titles of suites and tests.
var titleJoins = []string{" ", " > ", " › "}

// scriptCases finds a JavaScript test by its titles, or the tests of a suite.
func scriptCases(cases []result, test companions.Test) (mine []result) {
	suite := test.Scope == "suite"
	single := make([]func(string) bool, len(test.Titles))
	for i, title := range test.Titles {
		single[i] = titleMatcher(title, test.Pattern, false)
	}
	var joined []func(string) bool
	for _, join := range titleJoins {
		all := strings.Join(test.Titles, join)
		if suite {
			all += join
		}
		joined = append(joined, titleMatcher(all, test.Pattern, suite))
	}
	for _, r := range cases {
		if len(r.Titles) > 0 {
			match := len(r.Titles) == len(single) || suite && len(r.Titles) > len(single)
			for i := 0; match && i < len(single); i++ {
				match = single[i](r.Titles[i])
			}
			if match {
				mine = append(mine, r)
			}
			continue
		}
		names := []string{r.Name}
		if r.Class != "" && r.Class != r.Name && !isScript(r.Class) {
			names = append(names, r.Class+" "+r.Name) // the suites are apart
		}
		if slices.ContainsFunc(names, func(name string) bool {
			return slices.ContainsFunc(joined, func(match func(string) bool) bool { return match(name) })
		}) {
			mine = append(mine, r)
		}
	}
	return mine
}

// placeholder is what test.each fills in: %s and the like, $name, ${name}
// and #{name}.
var placeholder = regexp.MustCompile(`%[sdifjoOp#$%]|\$\{[^}]*\}|\$[A-Za-z_#][\w.]*|#\{[^}]*\}`)

// titleMatcher compares names with a title: exactly, with anything in place
// of its placeholders when it has some, or as the start of the name.
func titleMatcher(title string, filled, start bool) func(string) bool {
	if !filled || !placeholder.MatchString(title) {
		title = squash(title)
		return func(name string) bool {
			name = squash(name)
			return name == title || start && strings.HasPrefix(name, title+" ")
		}
	}
	var b strings.Builder
	b.WriteString("^")
	for at := placeholder.FindStringIndex(title); at != nil; at = placeholder.FindStringIndex(title) {
		b.WriteString(regexp.QuoteMeta(title[:at[0]]) + "(?s:.*)")
		title = title[at[1]:]
	}
	b.WriteString(regexp.QuoteMeta(title))
	if !start {
		b.WriteString("$")
	}
	pattern := regexp.MustCompile(b.String())
	return func(name string) bool { return pattern.MatchString(name) || pattern.MatchString(squash(name)) }
}

// squash makes names comparable: some writers trim or join white space.
func squash(s string) string { return strings.Join(strings.Fields(s), " ") }
