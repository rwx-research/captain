package targetedretries_test

import (
	"os"
	"sort"

	"github.com/bradleyjkemp/cupaloy"

	"github.com/rwx-research/captain-cli/internal/parsing"
	"github.com/rwx-research/captain-cli/internal/targetedretries"
	"github.com/rwx-research/captain-cli/internal/templating"
	v1 "github.com/rwx-research/captain-cli/internal/testingschema/v1"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("DotNetxUnitSubstitution", func() {
	It("adheres to the Substitution interface", func() {
		var substitution targetedretries.Substitution = targetedretries.DotNetxUnitSubstitution{}
		Expect(substitution).NotTo(BeNil())
	})

	It("works with a real file", func() {
		substitution := targetedretries.DotNetxUnitSubstitution{}
		compiledTemplate, compileErr := templating.CompileTemplate(substitution.Example())
		Expect(compileErr).NotTo(HaveOccurred())

		err := substitution.ValidateTemplate(compiledTemplate)
		Expect(err).NotTo(HaveOccurred())

		fixture, err := os.Open("../../test/fixtures/xunit_dot_net.xml")
		Expect(err).ToNot(HaveOccurred())

		testResults, err := parsing.DotNetxUnitParser{}.Parse(fixture)
		Expect(err).ToNot(HaveOccurred())

		substitutions, err := substitution.SubstitutionsFor(
			compiledTemplate,
			*testResults,
			func(t v1.Test) bool { return t.Attempt.Status.ImpliesFailure() },
		)
		Expect(err).NotTo(HaveOccurred())
		sort.SliceStable(substitutions, func(i int, j int) bool {
			return substitutions[i]["filter"] < substitutions[j]["filter"]
		})
		cupaloy.SnapshotT(GinkgoT(), substitutions)
	})

	Describe("Example", func() {
		It("compiles and is valid", func() {
			substitution := targetedretries.DotNetxUnitSubstitution{}
			compiledTemplate, compileErr := templating.CompileTemplate(substitution.Example())
			Expect(compileErr).NotTo(HaveOccurred())

			err := substitution.ValidateTemplate(compiledTemplate)
			Expect(err).NotTo(HaveOccurred())
		})
	})

	Describe("ValidateTemplate", func() {
		It("is invalid for a template without placeholders", func() {
			substitution := targetedretries.DotNetxUnitSubstitution{}
			compiledTemplate, compileErr := templating.CompileTemplate("dotnet test --filter")
			Expect(compileErr).NotTo(HaveOccurred())

			err := substitution.ValidateTemplate(compiledTemplate)
			Expect(err).To(HaveOccurred())
		})

		It("is invalid for a template with too many placeholders", func() {
			substitution := targetedretries.DotNetxUnitSubstitution{}
			compiledTemplate, compileErr := templating.CompileTemplate("dotnet test --filter '{{ filter }}' {{ other }}")
			Expect(compileErr).NotTo(HaveOccurred())

			err := substitution.ValidateTemplate(compiledTemplate)
			Expect(err).To(HaveOccurred())
		})

		It("is invalid for a template without a filter placeholder", func() {
			substitution := targetedretries.DotNetxUnitSubstitution{}
			compiledTemplate, compileErr := templating.CompileTemplate("dotnet test --filter '{{ other }}'")
			Expect(compileErr).NotTo(HaveOccurred())

			err := substitution.ValidateTemplate(compiledTemplate)
			Expect(err).To(HaveOccurred())
		})

		It("is valid for a template with only a filter placeholder", func() {
			substitution := targetedretries.DotNetxUnitSubstitution{}
			compiledTemplate, compileErr := templating.CompileTemplate("dotnet test --filter '{{ filter }}'")
			Expect(compileErr).NotTo(HaveOccurred())

			err := substitution.ValidateTemplate(compiledTemplate)
			Expect(err).NotTo(HaveOccurred())
		})
	})

	Describe("Substitutions", func() {
		It("returns the unique test type.method", func() {
			compiledTemplate, compileErr := templating.CompileTemplate("dotnet test --filter '{{ filter }}'")
			Expect(compileErr).NotTo(HaveOccurred())

			testResults := v1.TestResults{
				Tests: []v1.Test{
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type1", "method": "method1"},
							Status: v1.NewFailedTestStatus(nil, nil, nil),
						},
					},
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type2", "method": "method2"},
							Status: v1.NewCanceledTestStatus(),
						},
					},
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type3", "method": "method3"},
							Status: v1.NewTimedOutTestStatus(nil, nil, nil),
						},
					},
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type3", "method": "method3"},
							Status: v1.NewFailedTestStatus(nil, nil, nil),
						},
					},
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type4", "method": "method4"},
							Status: v1.NewPendedTestStatus(nil),
						},
					},
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type5", "method": "method5"},
							Status: v1.NewSuccessfulTestStatus(),
						},
					},
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type6", "method": "method6"},
							Status: v1.NewSkippedTestStatus(nil),
						},
					},
				},
			}

			substitution := targetedretries.DotNetxUnitSubstitution{}
			Expect(substitution.SubstitutionsFor(
				compiledTemplate,
				testResults,
				func(t v1.Test) bool { return t.Attempt.Status.ImpliesFailure() },
			)).To(Equal(
				[]map[string]string{
					{
						"filter": "FullyQualifiedName=type1.method1 | " +
							"FullyQualifiedName=type2.method2 | FullyQualifiedName=type3.method3",
					},
				},
			))
		})

		It("filters the tests with the provided function", func() {
			compiledTemplate, compileErr := templating.CompileTemplate("dotnet test --filter '{{ filter }}'")
			Expect(compileErr).NotTo(HaveOccurred())

			testResults := v1.TestResults{
				Tests: []v1.Test{
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type1", "method": "method1"},
							Status: v1.NewFailedTestStatus(nil, nil, nil),
						},
					},
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type2", "method": "method2"},
							Status: v1.NewCanceledTestStatus(),
						},
					},
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type3", "method": "method3"},
							Status: v1.NewTimedOutTestStatus(nil, nil, nil),
						},
					},
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type3", "method": "method3"},
							Status: v1.NewFailedTestStatus(nil, nil, nil),
						},
					},
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type4", "method": "method4"},
							Status: v1.NewPendedTestStatus(nil),
						},
					},
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type5", "method": "method5"},
							Status: v1.NewSuccessfulTestStatus(),
						},
					},
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type6", "method": "method6"},
							Status: v1.NewSkippedTestStatus(nil),
						},
					},
				},
			}

			substitution := targetedretries.DotNetxUnitSubstitution{}
			substitutions, err := substitution.SubstitutionsFor(
				compiledTemplate,
				testResults,
				func(test v1.Test) bool { return test.Attempt.Status.Kind == v1.TestStatusFailed },
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(substitutions).To(Equal(
				[]map[string]string{
					{
						"filter": "FullyQualifiedName=type1.method1 | FullyQualifiedName=type3.method3",
					},
				},
			))
		})

		It("correctly escapes the filter substitution", func() {
			compiledTemplate, compileErr := templating.CompileTemplate("dotnet test --filter '{{ filter }}'")
			Expect(compileErr).NotTo(HaveOccurred())

			testResults := v1.TestResults{
				Tests: []v1.Test{
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type1", "method": `method1(val1: 100, val2: "test")`},
							Status: v1.NewFailedTestStatus(nil, nil, nil),
						},
					},
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "type2", "method": `!method2=|&\`},
							Status: v1.NewFailedTestStatus(nil, nil, nil),
						},
					},
				},
			}

			substitution := targetedretries.DotNetxUnitSubstitution{}
			substitutions, err := substitution.SubstitutionsFor(
				compiledTemplate,
				testResults,
				func(test v1.Test) bool { return test.Attempt.Status.Kind == v1.TestStatusFailed },
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(substitutions).To(Equal(
				[]map[string]string{
					{
						"filter": `FullyQualifiedName=type1.method1\(val1: 100, val2: "test"\) | ` +
							`FullyQualifiedName=type2.\!method2\=\|\&\\`,
					},
				},
			))
		})

		DescribeTable("filters by the real method name when the logger has appended to it",
			func(name, method, expectedFilter string) {
				compiledTemplate, compileErr := templating.CompileTemplate("dotnet test --filter '{{ filter }}'")
				Expect(compileErr).NotTo(HaveOccurred())

				substitutions, err := targetedretries.DotNetxUnitSubstitution{}.SubstitutionsFor(
					compiledTemplate,
					v1.TestResults{Tests: []v1.Test{{
						Name: name,
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": "Repro.Tests", "method": method},
							Status: v1.NewFailedTestStatus(nil, nil, nil),
						},
					}}},
					func(_ v1.Test) bool { return true },
				)
				Expect(err).NotTo(HaveOccurred())
				Expect(substitutions).To(Equal([]map[string]string{{"filter": expectedFilter}}))
			},
			Entry("theory row",
				"Repro.Tests.Theory(x: 1)", "Theory(x: 1)",
				`FullyQualifiedName=Repro.Tests.Theory`),
			Entry("theory row with parentheses in its data",
				`Repro.Tests.Theory(s: "a (b)")`, `Theory(s: "a (b)")`,
				`FullyQualifiedName=Repro.Tests.Theory`),
			Entry("theory row whose arguments are only in the method",
				"Repro.Tests.Theory", "Theory(x: Thing { })",
				`FullyQualifiedName=Repro.Tests.Theory`),
			Entry("fact with parentheses in its method name",
				"Repro.Tests.name with (parens) in it", "name with (parens) in it(parens) in it",
				`FullyQualifiedName=Repro.Tests.name with \(parens\) in it`),
			Entry("theory row with parentheses in its method name",
				"Repro.Tests.name (parens) end(x: 1)", "name (parens) end(parens) end(x: 1)",
				`FullyQualifiedName=Repro.Tests.name \(parens\) end`),
			Entry("custom display name with parentheses",
				"adds (quickly)", "Adds(quickly)",
				`FullyQualifiedName=Repro.Tests.Adds`),
			Entry("theory row in a results file with bare method names",
				"Repro.Tests.Theory(x: 1)", "Theory",
				`FullyQualifiedName=Repro.Tests.Theory`),
		)

		It("lists a theory once when several of its rows failed", func() {
			compiledTemplate, compileErr := templating.CompileTemplate("dotnet test --filter '{{ filter }}'")
			Expect(compileErr).NotTo(HaveOccurred())

			tests := []v1.Test{}
			for _, args := range []string{"(x: 1)", "(x: 2)"} {
				tests = append(tests, v1.Test{
					Name: "Repro.Tests.Theory" + args,
					Attempt: v1.TestAttempt{
						Meta:   map[string]any{"type": "Repro.Tests", "method": "Theory" + args},
						Status: v1.NewFailedTestStatus(nil, nil, nil),
					},
				})
			}

			substitutions, err := targetedretries.DotNetxUnitSubstitution{}.SubstitutionsFor(
				compiledTemplate,
				v1.TestResults{Tests: tests},
				func(_ v1.Test) bool { return true },
			)
			Expect(err).NotTo(HaveOccurred())
			Expect(substitutions).To(Equal([]map[string]string{{"filter": "FullyQualifiedName=Repro.Tests.Theory"}}))
		})

		It("returns an error when Meta type or method is not a string", func() {
			compiledTemplate, compileErr := templating.CompileTemplate("dotnet test --filter '{{ filter }}'")
			Expect(compileErr).NotTo(HaveOccurred())

			testResults := v1.TestResults{
				Tests: []v1.Test{
					{
						Attempt: v1.TestAttempt{
							Meta:   map[string]any{"type": 123, "method": "method1"}, // type is int, not string
							Status: v1.NewFailedTestStatus(nil, nil, nil),
						},
					},
				},
			}

			substitution := targetedretries.DotNetxUnitSubstitution{}
			_, err := substitution.SubstitutionsFor(
				compiledTemplate,
				testResults,
				func(test v1.Test) bool { return test.Attempt.Status.Kind == v1.TestStatusFailed },
			)
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("Expected 'type' in meta to be string"))
		})
	})
})
