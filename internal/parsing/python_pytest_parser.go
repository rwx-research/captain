package parsing

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/rwx-research/captain-cli/internal/errors"
	v1 "github.com/rwx-research/captain-cli/internal/testingschema/v1"
)

type PythonPytestParser struct{}

// This is a subset of the failed longrepr because it's quite challenging to model in Go
type PythonPytestFailedLongrepr struct {
	Reprcrash struct {
		Path    string `json:"path"`
		Lineno  int    `json:"lineno"`
		Message string `json:"message"`
	} `json:"reprcrash"`
}

type PythonPytestSkippedLongrepr []any

type PythonPytestTestResult struct {
	Nodeid         string          `json:"nodeid"`
	Location       []any           `json:"location"` // ["test_top_level.py", 0, "test_top_level_passing"],
	Keywords       map[string]int  `json:"keywords"`
	Outcome        string          `json:"outcome"` // failed, passed, skipped
	Longrepr       json.RawMessage `json:"longrepr"`
	When           string          `json:"when"`
	UserProperties [][]any         `json:"user_properties"`
	Sections       []any           `json:"sections"` // unsure how this is used, moving on for now
	Duration       float64         `json:"duration"` // in seconds
	ReportType     *string         `json:"$report_type"`

	// pytest's subtests plugin writes its reports with only this key, so they have no $report_type.
	SubtestReportType *string                     `json:"_report_type"`
	SubtestContext    *PythonPytestSubtestContext `json:"_subtest.context"`

	// only when run in parallel w/ pytest-xdist
	ItemIndex  int    `json:"item_index"`
	WorkerID   string `json:"worker_id"`
	TestrunUID string `json:"testrun_uid"`
	Node       string `json:"node"`
}

type PythonPytestSubtestContext struct {
	Msg    *string           `json:"msg"`
	Kwargs map[string]string `json:"kwargs"`
}

// description matches how pytest names a subtest in its own output, e.g. `[msg] (i=1, j=2)`.
func (c *PythonPytestSubtestContext) description() string {
	if c == nil {
		return "(<subtest>)"
	}

	parts := []string{}
	if c.Msg != nil {
		parts = append(parts, fmt.Sprintf("[%s]", *c.Msg))
	}
	if len(c.Kwargs) > 0 {
		keys := make([]string, 0, len(c.Kwargs))
		for key := range c.Kwargs {
			keys = append(keys, key)
		}
		sort.Strings(keys)

		params := make([]string, len(keys))
		for i, key := range keys {
			params[i] = fmt.Sprintf("%s=%s", key, c.Kwargs[key])
		}
		parts = append(parts, fmt.Sprintf("(%s)", strings.Join(params, ", ")))
	}
	if len(parts) == 0 {
		return "(<subtest>)"
	}

	return strings.Join(parts, " ")
}

// isSubtestReport covers both spellings pytest uses for a subtest: `_report_type: SubTestReport` when its
// subtests plugin serializes the report (the default), and `$report_type: SubtestReport` when it doesn't.
func (r PythonPytestTestResult) isSubtestReport() bool {
	return (r.SubtestReportType != nil && *r.SubtestReportType == "SubTestReport") ||
		(r.ReportType != nil && *r.ReportType == "SubtestReport")
}

func (p PythonPytestParser) newTest(testResult PythonPytestTestResult, status v1.TestStatus) v1.Test {
	file := testResult.Location[0].(string)
	line := int(testResult.Location[1].(float64))
	location := v1.Location{
		File: file,
		Line: &line,
	}
	duration := time.Duration(0)
	name := strings.TrimPrefix(testResult.Nodeid, fmt.Sprintf("%v::", location.File))

	return v1.Test{
		ID:       &testResult.Nodeid,
		Name:     name,
		Lineage:  strings.Split(name, "::"),
		Location: &location,
		Attempt: v1.TestAttempt{
			Duration: &duration,
			Status:   status,
			Meta:     map[string]any{"user_properties": map[string]any{}},
		},
	}
}

func (p PythonPytestParser) Parse(data io.Reader) (*v1.TestResults, error) {
	decoder := json.NewDecoder(data)
	didSeeSessionStart := false
	testsByNodeid := map[string]v1.Test{}

	for decoder.More() {
		var item json.RawMessage
		if err := decoder.Decode(&item); err != nil {
			return nil, errors.NewInputError("Unable to parse test results as JSON: %s", err)
		}

		var testResult PythonPytestTestResult
		if err := json.Unmarshal(item, &testResult); err != nil {
			return nil, errors.NewInputError("Unable to parse test results as JSON: %s", err)
		}
		if testResult.ReportType == nil && testResult.SubtestReportType == nil {
			return nil, errors.NewInputError("Test results do not look like pytest resultlog (Missing $report_type)")
		}

		if testResult.isSubtestReport() {
			if err := p.recordSubtest(testResult, testsByNodeid); err != nil {
				return nil, err
			}
			continue
		}
		if testResult.ReportType == nil {
			continue
		}
		if *testResult.ReportType == "SessionStart" {
			didSeeSessionStart = true
			continue
		}
		if *testResult.ReportType != "TestReport" {
			continue
		}

		duration := time.Duration(math.Round(testResult.Duration * float64(time.Second)))
		status, err := p.statusOf(testResult)
		if err != nil {
			return nil, err
		}
		userProperties := map[string]any{}
		for _, userProperty := range testResult.UserProperties {
			key, value := userProperty[0], userProperty[1]
			userProperties[key.(string)] = value
		}

		test, ok := testsByNodeid[testResult.Nodeid]
		if ok {
			newDuration := *test.Attempt.Duration + duration
			test.Attempt.Duration = &newDuration
			test.Attempt.Meta = map[string]any{"user_properties": userProperties}

			// when the test is skipped, the setup is not run and the teardown is always passing, so we can
			// keep the original status. When it has failed, we don't want to overwrite it with a success.
			if test.Attempt.Status.Kind != v1.TestStatusSkipped && test.Attempt.Status.Kind != v1.TestStatusFailed {
				test.Attempt.Status = *status
			}
		} else {
			test = p.newTest(testResult, *status)
			test.Attempt.Duration = &duration
			test.Attempt.Meta = map[string]any{"user_properties": userProperties}
		}
		testsByNodeid[testResult.Nodeid] = test
	}
	if !didSeeSessionStart {
		return nil, errors.NewInputError("Test results do not look like pytest resultlog (Missing SessionStart)")
	}

	tests := make([]v1.Test, len(testsByNodeid))
	i := 0
	for _, test := range testsByNodeid {
		tests[i] = test
		i++
	}

	// For determinism
	sort.Slice(tests, func(i, j int) bool { return *tests[i].ID < *tests[j].ID })

	return v1.NewTestResults(
		v1.PythonPytestFramework,
		tests,
		nil,
	), nil
}

// recordSubtest fails the test that owns a failed subtest. pytest reports the test's own call phase as
// passed even when one of its subtests failed, so without this the failure would not appear at all.
// Passed and skipped subtests leave the test's status alone, and their time is already in its call phase.
func (p PythonPytestParser) recordSubtest(
	testResult PythonPytestTestResult,
	testsByNodeid map[string]v1.Test,
) error {
	status, err := p.statusOf(testResult)
	if err != nil {
		return err
	}
	if status.Kind != v1.TestStatusFailed {
		return nil
	}

	message := testResult.SubtestContext.description()
	if status.Message != nil && *status.Message != "" {
		message = fmt.Sprintf("%s: %s", message, *status.Message)
	}
	failed := v1.NewFailedTestStatus(&message, nil, status.Backtrace)

	test, ok := testsByNodeid[testResult.Nodeid]
	if !ok {
		test = p.newTest(testResult, failed)
	} else if test.Attempt.Status.Kind != v1.TestStatusFailed {
		test.Attempt.Status = failed
	}
	testsByNodeid[testResult.Nodeid] = test

	return nil
}

func (p PythonPytestParser) statusOf(testResult PythonPytestTestResult) (*v1.TestStatus, error) {
	var status v1.TestStatus
	switch testResult.Outcome {
	case "failed":
		_, wasxfail := testResult.Keywords["xfail"]

		if wasxfail {
			message := "Unexpectedly passed"
			status = v1.NewFailedTestStatus(&message, nil, nil)
			break
		}

		// pytest writes some failures as a bare message, e.g. "contains 1 failed subtest" on a test whose
		// subtests failed.
		var bareMessage string
		if json.Unmarshal(testResult.Longrepr, &bareMessage) == nil {
			status = v1.NewFailedTestStatus(&bareMessage, nil, nil)
			break
		}

		var longrepr PythonPytestFailedLongrepr
		err := json.Unmarshal(testResult.Longrepr, &longrepr)
		if err != nil {
			fmt.Printf("%s", testResult.Longrepr)
			return nil, errors.Wrap(err, "Unable to parse skipped test longrepr")
		}

		message := longrepr.Reprcrash.Message
		backtrace := []string{fmt.Sprintf("%v:%v", longrepr.Reprcrash.Path, longrepr.Reprcrash.Lineno)}
		status = v1.NewFailedTestStatus(&message, nil, backtrace)
	case "passed":
		status = v1.NewSuccessfulTestStatus()
	case "skipped":
		_, wasxfail := testResult.Keywords["xfail"]

		if wasxfail {
			message := "Expected failure was skipped"
			status = v1.NewSkippedTestStatus(&message)
			break
		}

		var longrepr PythonPytestSkippedLongrepr
		err := json.Unmarshal(testResult.Longrepr, &longrepr)
		if err != nil {
			fmt.Printf("%s", testResult.Longrepr)
			return nil, errors.Wrap(err, "Unable to parse skipped test longrepr")
		}

		skippedMessage := strings.TrimPrefix(longrepr[2].(string), "Skipped: ")
		status = v1.NewSkippedTestStatus(&skippedMessage)
	default:
		return nil, errors.NewInputError("Unexpected test outcome %q", testResult.Outcome)
	}

	return &status, nil
}
