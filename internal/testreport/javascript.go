package testreport

import (
	"encoding/json"
	"errors"
)

// jestReport is what Jest's --json writes, and Vitest's json reporter in the
// same shape.
type jestReport struct {
	TestResults *[]struct {
		Name       string // absolute path of the test file
		Status     string
		Assertions *[]struct {
			AncestorTitles []string
			Title          string
			Status         string
			Duration       *float64
		} `json:"assertionResults"`
	} `json:"testResults"`
}

// mochaReport is what Mocha's json reporter writes.
type mochaReport struct {
	Stats    *json.RawMessage
	Tests    *[]mochaTest
	Pending  []mochaTest
	Failures []mochaTest
}

type mochaTest struct {
	FullTitle string
	File      string
	Duration  float64
}

func readJavaScript(data []byte, add func(Case) error) (string, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(data, &keys); err != nil {
		var broken *json.SyntaxError
		if errors.As(err, &broken) {
			return "", errors.New("it is cut off or damaged")
		}
		return "", ErrUnknown
	}
	if _, ok := keys["testResults"]; ok {
		return Jest, readJest(data, add)
	}
	if _, ok := keys["stats"]; ok && keys["tests"] != nil {
		return Mocha, readMocha(data, add)
	}
	return "", ErrUnknown
}

func readJest(data []byte, add func(Case) error) error {
	var report jestReport
	if err := json.Unmarshal(data, &report); err != nil || report.TestResults == nil {
		return ErrUnknown
	}
	for _, file := range *report.TestResults {
		if file.Name == "" || file.Assertions == nil {
			return ErrUnknown
		}
		failed := false
		for _, test := range *file.Assertions {
			c := Case{File: file.Name, Name: test.Title, Titles: append(append([]string{}, test.AncestorTitles...), test.Title), Status: Skipped}
			switch test.Status {
			case "passed":
				c.Status = Passed
			case "failed":
				c.Status, failed = Failed, true
			}
			if test.Duration != nil {
				c.MS = int64(*test.Duration)
			}
			if err := add(c); err != nil {
				return err
			}
		}
		if file.Status == "failed" && !failed {
			why := whyOutside
			if len(*file.Assertions) == 0 {
				why = whyLoad
			}
			if err := add(Case{File: file.Name, Status: Failed, Why: why}); err != nil {
				return err
			}
		}
	}
	return nil
}

func readMocha(data []byte, add func(Case) error) error {
	var report mochaReport
	if err := json.Unmarshal(data, &report); err != nil || report.Stats == nil || report.Tests == nil {
		return ErrUnknown
	}
	status := map[[2]string]Status{}
	for _, test := range report.Pending {
		status[[2]string{test.File, test.FullTitle}] = Skipped
	}
	for _, test := range report.Failures {
		status[[2]string{test.File, test.FullTitle}] = Failed
	}
	listed := map[[2]string]bool{}
	for _, test := range *report.Tests {
		key := [2]string{test.File, test.FullTitle}
		listed[key] = true
		c := Case{File: test.File, Name: test.FullTitle, Status: Passed, MS: int64(test.Duration)}
		if known, ok := status[key]; ok {
			c.Status = known
		}
		if err := add(c); err != nil {
			return err
		}
	}
	// A failed hook is no test of its own, and stops the ones after it.
	for _, test := range report.Failures {
		if !listed[[2]string{test.File, test.FullTitle}] {
			if err := add(Case{File: test.File, Status: Failed, Why: whyOutside}); err != nil {
				return err
			}
		}
	}
	return nil
}
