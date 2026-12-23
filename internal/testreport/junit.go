package testreport

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// junitSuite is an open <testsuite>.
type junitSuite struct {
	name, file              string
	tests, skipped, problem int // as its attributes count them
	cases, failed           int // as read
	nested                  bool
}

// readJUnit reads the common ground of the JUnit XML dialects. There is no
// standard; the differences between the writers are handled where they show.
func readJUnit(data []byte, add func(Case) error) error {
	d := xml.NewDecoder(bytes.NewReader(data))
	var suites []*junitSuite
	var current *Case
	root := false
	for {
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			if !root {
				return ErrUnknown
			}
			return errors.New("it is cut off or damaged")
		}
		switch t := token.(type) {
		case xml.StartElement:
			attr := func(name string) string {
				for _, a := range t.Attr {
					if a.Name.Local == name {
						return a.Value
					}
				}
				return ""
			}
			count := func(name string) int { n, _ := strconv.Atoi(attr(name)); return n }
			if !root {
				if t.Name.Local != "testsuites" && t.Name.Local != "testsuite" {
					return ErrUnknown
				}
				root = true
			}
			switch t.Name.Local {
			case "testsuite":
				if n := len(suites); n == maxNesting {
					return fmt.Errorf("its suites are nested more than %d deep", maxNesting)
				} else if n > 0 {
					suites[n-1].nested = true
				}
				suites = append(suites, &junitSuite{name: attr("name"), file: attr("file"), tests: count("tests"), skipped: count("skipped"), problem: count("failures") + count("errors")})
			case "testcase":
				current = &Case{Class: strings.TrimSpace(attr("classname")), Name: strings.TrimSpace(attr("name")), File: attr("file"), Status: Passed, MS: milliseconds(attr("time"))}
				if n := len(suites); n > 0 {
					current.Suite = suites[n-1].name
					if current.File == "" {
						current.File = suites[n-1].file
					}
				}
				if current.Class == "test" { // Node's reporter: the suites are the describe blocks
					for _, suite := range suites {
						current.Titles = append(current.Titles, suite.name)
					}
					current.Titles = append(current.Titles, current.Name)
				}
			case "failure", "error":
				if current != nil {
					current.Status = Failed
				}
			case "skipped":
				if current != nil && current.Status != Failed {
					current.Status = Skipped
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "testcase":
				if current == nil {
					continue
				}
				if n := len(suites); n > 0 {
					suites[n-1].cases++
					if current.Status == Failed {
						suites[n-1].failed++
					}
				}
				if current.Status == Failed && (current.Class == "" || current.Name == "[build failed]") {
					// pytest writes a module that cannot be imported, and the
					// Go converters a package that does not build, as a case.
					current.Why = whyLoad
					if current.Class == "" {
						current.Class = current.Name
					}
					current.Name = ""
				}
				if err := add(*current); err != nil {
					return err
				}
				current = nil
			case "testsuite":
				if len(suites) == 0 {
					continue
				}
				suite := suites[len(suites)-1]
				suites = suites[:len(suites)-1]
				if suite.nested {
					continue // its numbers include the suites inside it
				}
				whole := Case{Suite: suite.name, File: suite.file}
				switch {
				case suite.problem > suite.failed:
					whole.Status, whole.Why = Failed, whyOutside
				case suite.cases > 0 || suite.tests == 0:
					continue
				case suite.skipped >= suite.tests:
					whole.Status = Skipped
				default:
					whole.Status = Passed
				}
				if err := add(whole); err != nil {
					return err
				}
			}
		}
	}
	if !root {
		return ErrUnknown
	}
	return nil
}

func milliseconds(seconds string) int64 {
	value, err := strconv.ParseFloat(strings.ReplaceAll(seconds, ",", ""), 64)
	if err != nil || value < 0 || value > 1e9 {
		return 0
	}
	return int64(value*1000 + 0.5)
}
