package parsing_test

import (
	"encoding/json"
	"os"
	"strings"
	"time"

	"github.com/bradleyjkemp/cupaloy"

	"github.com/rwx-research/captain-cli/internal/parsing"
	v1 "github.com/rwx-research/captain-cli/internal/testingschema/v1"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("PythonPytestParser", func() {
	Describe("Parse", func() {
		It("parses the sample file", func() {
			fixture, err := os.Open("../../test/fixtures/pytest_reportlog.jsonl")
			Expect(err).ToNot(HaveOccurred())

			testResults, err := parsing.PythonPytestParser{}.Parse(fixture)
			Expect(err).ToNot(HaveOccurred())

			rwxJSON, err := json.MarshalIndent(testResults, "", "  ")
			Expect(err).ToNot(HaveOccurred())
			cupaloy.SnapshotT(GinkgoT(), rwxJSON)
		})

		Context("with subtests", func() {
			testsByID := func(testResults *v1.TestResults) map[string]v1.Test {
				byID := map[string]v1.Test{}
				for _, test := range testResults.Tests {
					byID[*test.ID] = test
				}
				return byID
			}

			omit := struct{}{}
			sessionStart := `{"pytest_version": "9.1.1", "$report_type": "SessionStart"}`
			// reportLine renders a passing call-phase TestReport for nodeid with fields overridden;
			// a field set to omit is left out.
			reportLine := func(nodeid string, fields map[string]any) string {
				file, name, _ := strings.Cut(nodeid, "::")
				line := map[string]any{
					"nodeid":          nodeid,
					"location":        []any{file, 0, name},
					"keywords":        map[string]any{},
					"outcome":         "passed",
					"longrepr":        nil,
					"when":            "call",
					"user_properties": []any{},
					"sections":        []any{},
					"duration":        0.001,
					"$report_type":    "TestReport",
				}
				for key, value := range fields {
					if value == any(omit) {
						delete(line, key)
					} else {
						line[key] = value
					}
				}
				encoded, err := json.Marshal(line)
				Expect(err).ToNot(HaveOccurred())
				return string(encoded)
			}
			subtestFields := func(outcome string, kwargs map[string]any, longrepr any) map[string]any {
				return map[string]any{
					"outcome":          outcome,
					"longrepr":         longrepr,
					"_report_type":     "SubTestReport",
					"_subtest.context": map[string]any{"msg": nil, "kwargs": kwargs},
					"$report_type":     omit,
				}
			}
			crash := func(path string, lineno int, message string) map[string]any {
				return map[string]any{"reprcrash": map[string]any{"path": path, "lineno": lineno, "message": message}}
			}

			It("parses the pytest 9 sample file", func() {
				fixture, err := os.Open("../../test/fixtures/pytest_reportlog_subtests.jsonl")
				Expect(err).ToNot(HaveOccurred())

				testResults, err := parsing.PythonPytestParser{}.Parse(fixture)
				Expect(err).ToNot(HaveOccurred())

				rwxJSON, err := json.MarshalIndent(testResults, "", "  ")
				Expect(err).ToNot(HaveOccurred())
				cupaloy.SnapshotT(GinkgoT(), rwxJSON)
			})

			It("reports one test per test function, not one per subtest", func() {
				fixture, err := os.Open("../../test/fixtures/pytest_reportlog_subtests.jsonl")
				Expect(err).ToNot(HaveOccurred())

				testResults, err := parsing.PythonPytestParser{}.Parse(fixture)
				Expect(err).ToNot(HaveOccurred())

				Expect(testsByID(testResults)).To(HaveLen(5))
				Expect(testResults.Summary.Successful).To(Equal(3))
				Expect(testResults.Summary.Failed).To(Equal(2))
			})

			It("fails a unittest test whose own call passed but a subtest failed", func() {
				fixture, err := os.Open("../../test/fixtures/pytest_reportlog_subtests.jsonl")
				Expect(err).ToNot(HaveOccurred())

				testResults, err := parsing.PythonPytestParser{}.Parse(fixture)
				Expect(err).ToNot(HaveOccurred())

				byID := testsByID(testResults)
				failed := byID["test_subtests.py::TestUnittestSubtests::test_one_subtest_fails"]
				Expect(failed.Attempt.Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(*failed.Attempt.Status.Message).To(HavePrefix("[checking] (i=1): AssertionError"))

				fixtureFailed := byID["test_subtests.py::test_subtests_fixture_fails"]
				Expect(fixtureFailed.Attempt.Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(*fixtureFailed.Attempt.Status.Message).To(HavePrefix("[name check] (name='b'): AssertionError"))

				passed := byID["test_subtests.py::TestUnittestSubtests::test_all_subtests_pass"]
				Expect(passed.Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
			})

			It("keeps the time of every phase of a test that a subtest failed", func() {
				fixture, err := os.Open("../../test/fixtures/pytest_reportlog_subtests.jsonl")
				Expect(err).ToNot(HaveOccurred())

				testResults, err := parsing.PythonPytestParser{}.Parse(fixture)
				Expect(err).ToNot(HaveOccurred())

				failed := testsByID(testResults)["test_subtests.py::TestUnittestSubtests::test_one_subtest_fails"]
				// setup 83041ns + call 8149334ns + teardown 61000ns in the fixture
				Expect(*failed.Attempt.Duration).To(Equal(8293375 * time.Nanosecond))
			})

			It("reads subtest reports written with $report_type", func() {
				// pytest writes this when its subtests plugin is disabled: both keys, $report_type the class name.
				subtest := subtestFields("failed", map[string]any{"i": "1"}, crash("test_a.py", 6, "AssertionError: 1 == 1"))
				subtest["$report_type"] = "SubtestReport"

				testResults, err := parsing.PythonPytestParser{}.Parse(strings.NewReader(strings.Join([]string{
					sessionStart,
					reportLine("test_a.py::T::test_it", map[string]any{"when": "setup"}),
					reportLine("test_a.py::T::test_it", subtest),
					reportLine("test_a.py::T::test_it", map[string]any{"duration": 0.002}),
					reportLine("test_a.py::T::test_it", map[string]any{"when": "teardown", "duration": 0.003}),
					`{"exitstatus": 1, "$report_type": "SessionFinish"}`,
				}, "\n")))
				Expect(err).ToNot(HaveOccurred())

				Expect(testResults.Tests).To(HaveLen(1))
				test := testResults.Tests[0]
				Expect(test.Attempt.Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(*test.Attempt.Status.Message).To(Equal("(i=1): AssertionError: 1 == 1"))
				Expect(test.Attempt.Status.Backtrace).To(Equal([]string{"test_a.py:6"}))
				Expect(*test.Attempt.Duration).To(Equal(6 * time.Millisecond))
			})

			It("records a failed subtest that arrives before any report for its test", func() {
				testResults, err := parsing.PythonPytestParser{}.Parse(strings.NewReader(strings.Join([]string{
					sessionStart,
					reportLine("test_a.py::test_it", subtestFields("failed", map[string]any{}, crash("test_a.py", 3, "assert False"))),
					reportLine("test_a.py::test_it", map[string]any{"duration": 0.002}),
				}, "\n")))
				Expect(err).ToNot(HaveOccurred())

				Expect(testResults.Tests).To(HaveLen(1))
				test := testResults.Tests[0]
				Expect(*test.ID).To(Equal("test_a.py::test_it"))
				Expect(test.Attempt.Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(*test.Attempt.Status.Message).To(Equal("(<subtest>): assert False"))
				Expect(*test.Attempt.Duration).To(Equal(2 * time.Millisecond))
			})

			It("ignores passed and skipped subtests", func() {
				skipped := []any{"test_a.py", 4, "Skipped: not today"}
				testResults, err := parsing.PythonPytestParser{}.Parse(strings.NewReader(strings.Join([]string{
					sessionStart,
					reportLine("test_a.py::test_it", subtestFields("passed", map[string]any{"i": "0"}, nil)),
					reportLine("test_a.py::test_it", subtestFields("skipped", map[string]any{"i": "1"}, skipped)),
					reportLine("test_a.py::test_it", map[string]any{"duration": 0.002}),
				}, "\n")))
				Expect(err).ToNot(HaveOccurred())

				Expect(testResults.Tests).To(HaveLen(1))
				Expect(testResults.Tests[0].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
			})
		})

		It("errors on malformed JSON", func() {
			testResults, err := parsing.PythonPytestParser{}.Parse(strings.NewReader(`{"pytest_version":`))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("Unable to parse test results as JSON"))
			Expect(testResults).To(BeNil())
		})

		It("errors JSON that doesn't look like pytest", func() {
			var testResults *v1.TestResults
			var err error

			testResults, err = parsing.PythonPytestParser{}.Parse(strings.NewReader(`{}`))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring(
				"Test results do not look like pytest resultlog (Missing $report_type)",
			))
			Expect(testResults).To(BeNil())

			testResults, err = parsing.PythonPytestParser{}.Parse(strings.NewReader(`{"$report_type": "WarningMessage"}`))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring(
				"Test results do not look like pytest resultlog (Missing SessionStart)",
			))
			Expect(testResults).To(BeNil())

			testResults, err = parsing.PythonPytestParser{}.Parse(strings.NewReader(
				`
				{"pytest_version": "1.0.0", "$report_type": "SessionStart"}
				{"not valid"
				`,
			))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("Unable to parse test results as JSON"))
			Expect(testResults).To(BeNil())
		})
	})
})
