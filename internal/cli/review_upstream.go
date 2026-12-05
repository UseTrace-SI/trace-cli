package cli

import (
	"fmt"
	"strings"

	"github.com/UseTrace-SI/trace-cli/internal/companions"
	"github.com/UseTrace-SI/trace-cli/internal/review"
)

const maxReviewUpstreamBytes = 2 << 10

type reviewUpstreamKind int

const (
	reviewTestPaths reviewUpstreamKind = iota
	reviewRouteTests
	reviewCallerPaths
)

func reviewUpstreamPath(up *companions.ReviewUpstream, kind reviewUpstreamKind, rank int) ([]companions.ReviewLocation, string) {
	switch kind {
	case reviewRouteTests:
		if rank < len(up.RouteTests) {
			test := up.RouteTests[rank]
			match := "path match"
			if test.Method != "" {
				match = test.Method + " path match"
			}
			return []companions.ReviewLocation{{File: test.File, Line: test.Line}}, "candidate HTTP route test (" + match + ")"
		}
	case reviewTestPaths:
		if rank < len(up.TestPaths) {
			return up.TestPaths[rank], "candidate Go test file"
		}
		rank -= len(up.TestPaths)
		if rank < len(up.JSTestPaths) {
			return up.JSTestPaths[rank], "candidate JavaScript/TypeScript test file"
		}
	case reviewCallerPaths:
		if rank < len(up.Paths) {
			return up.Paths[rank], "caller path"
		}
	}
	return nil, ""
}

type reviewUpstreamLine struct {
	text, side, kind string
	path             []companions.ReviewLocation
	symbol           companions.ReviewLocation
}

func renderReviewUpstream(report companions.ReviewEvidence, excluded func(string) bool, label func(string) string, addSource func(reviewSourceTarget)) string {
	if report.UpstreamDepth == 0 {
		return ""
	}
	var block strings.Builder
	intro := fmt.Sprintf("Upstream evidence (up to %d call edges):\n", report.UpstreamDepth)
	partial, omitted := report.UpstreamPartial, false
	var additionalTests []reviewUpstreamLine
	appendPath := func(line reviewUpstreamLine) bool {
		if len(intro)+block.Len()+len(line.text) > maxReviewUpstreamBytes-160 {
			omitted = true
			return false
		}
		block.WriteString(line.text)
		for i := len(line.path) - 1; i >= 0; i-- {
			kind := "caller"
			if i == len(line.path)-1 {
				kind = line.kind
			}
			node := line.path[i]
			addSource(reviewSourceTarget{Side: line.side, Kind: kind, Path: node.File, Line: node.Line})
		}
		addSource(reviewSourceTarget{Side: line.side, Kind: "symbol", Path: line.symbol.File, Line: line.symbol.Line})
		return true
	}
	location := func(s companions.ReviewLocation) string {
		if s.Name == "" {
			return fmt.Sprintf("%s:%d", label(s.File), s.Line)
		}
		return fmt.Sprintf("%s:%d %s", label(s.File), s.Line, label(s.Name))
	}
	// Give distinct test files priority and consider a path for each changed
	// symbol before taking its next path.
	seenTests := map[string]bool{}
	for _, category := range []reviewUpstreamKind{reviewTestPaths, reviewRouteTests, reviewCallerPaths} {
		testPaths := category != reviewCallerPaths
		// The companion protocol supplies up to three paths of each kind on
		// each revision side.
		for rank := range 3 {
			for _, change := range report.Changes {
				for _, side := range []struct {
					name string
					*companions.ReviewSide
				}{{"head", change.Head}, {"base", change.Base}} {
					if side.ReviewSide == nil || side.Upstream == nil {
						continue
					}
					partial = partial || side.Upstream.Truncated
					path, kind := reviewUpstreamPath(side.Upstream, category, rank)
					if len(path) == 0 {
						continue
					}
					testFile := ""
					if testPaths {
						testFile = path[len(path)-1].File
					}
					chain := make([]string, 0, len(path)+1)
					for i := len(path) - 1; i >= 0; i-- {
						node := path[i]
						if !validImpactPath(node.File) || excluded(node.File) {
							break // Keep only paths for which every hop can be shown.
						}
						chain = append(chain, location(node))
					}
					if len(chain) != len(path) {
						continue
					}
					chain = append(chain, location(side.ReviewLocation))
					sourceKind := "caller"
					switch category {
					case reviewRouteTests:
						sourceKind = "http_test"
					case reviewTestPaths:
						sourceKind = "test"
					}
					line := reviewUpstreamLine{side: side.name, kind: sourceKind, path: path, symbol: side.ReviewLocation,
						text: review.Fence(fmt.Sprintf("  %s %s %s\n", side.name, kind, strings.Join(chain, " -> ")))}
					if testPaths && seenTests[testFile] {
						additionalTests = append(additionalTests, line)
						continue
					}
					if appendPath(line) && testPaths {
						seenTests[testFile] = true
					}
				}
			}
		}
	}
	for _, line := range additionalTests {
		appendPath(line)
	}
	if partial {
		block.WriteString("(Upstream evidence is partial under Graph's search or output limits.)\n")
	}
	if omitted {
		block.WriteString("(Additional upstream paths omitted by the prompt limit.)\n")
	}
	if block.Len() == 0 {
		return ""
	}
	return intro + block.String()
}
