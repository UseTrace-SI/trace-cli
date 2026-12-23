package testreport

import (
	"bytes"
	"encoding/json"
	"errors"
)

// goEvent is one line of `go test -json`; see `go doc test2json`.
type goEvent struct {
	Action      string
	Package     string
	Test        string
	Elapsed     float64
	FailedBuild string
	ImportPath  string // of a build event
}

var errStop = errors.New("stop")

// isGoStream looks for the first event. Other output, such as the lines of a
// Makefile, may come before it.
func isGoStream(data []byte) bool {
	found, seen := false, 0
	_ = lines(data, func(line []byte) error {
		if seen++; seen > 1000 {
			return errStop
		}
		if !bytes.HasPrefix(line, []byte("{")) {
			return nil
		}
		var event goEvent
		found = json.Unmarshal(line, &event) == nil && event.Action != "" && (event.Package != "" || event.ImportPath != "")
		return errStop
	})
	return found
}

func readGo(data []byte, add func(Case) error) error {
	type test struct{ pkg, name string }
	var order []test
	open := map[test]bool{}
	failed := map[string]bool{} // packages with a failed test
	start := func(t test) {
		if !open[t] {
			open[t] = true
			order = append(order, t)
		}
	}
	err := lines(data, func(line []byte) error {
		if !bytes.HasPrefix(line, []byte("{")) {
			return nil
		}
		var event goEvent
		if err := json.Unmarshal(line, &event); err != nil {
			return errors.New("it holds a damaged line")
		}
		t := test{event.Package, event.Test}
		c := Case{Suite: event.Package, Name: event.Test, MS: int64(event.Elapsed * 1000)}
		switch event.Action {
		case "start", "run":
			start(t)
			return nil
		case "pass":
			c.Status = Passed
		case "fail":
			c.Status = Failed
			switch {
			case event.Test != "":
				failed[event.Package] = true
			case event.FailedBuild != "":
				c.Why = whyBuild
			case !failed[event.Package]:
				c.Why = whyOutside
			}
		case "skip":
			c.Status = Skipped
		default:
			return nil
		}
		delete(open, t)
		return add(c)
	})
	if err != nil {
		return err
	}
	for _, t := range order {
		if open[t] {
			delete(open, t)
			if err := add(Case{Suite: t.pkg, Name: t.name, Status: Failed, Why: whyUnfinished}); err != nil {
				return err
			}
		}
	}
	return nil
}
