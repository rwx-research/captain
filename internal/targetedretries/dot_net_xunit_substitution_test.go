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

		DescribeTable("filters by display name when the method may not be the real method name",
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
				`DisplayName=Repro.Tests.Theory\(x: 1\)`),
			Entry("theory row with characters that dotnet test alters",
				`Repro.Tests.Theory(s: "50%; a (b)")`, `Theory(s: "50%; a (b)")`,
				`(DisplayName~Repro.Tests.Theory\(s: & DisplayName~50 & DisplayName~a \(b\) & DisplayName~\))`),
			Entry("theory row whose arguments are only in the method",
				"Repro.Tests.Theory", "Theory(x: Thing { })",
				`DisplayName=Repro.Tests.Theory`),
			Entry("theory row with a custom display name and arguments only in the method",
				"custom name", "Theory(x: Thing { })",
				`DisplayName=custom name`),
			Entry("fact with parentheses in its method name",
				"Repro.Tests.name with (parens) in it", "name with (parens) in it(parens) in it",
				`DisplayName=Repro.Tests.name with \(parens\) in it`),
			Entry("theory row with parentheses in its method name",
				"Repro.Tests.name (parens) end(x: 1)", "name (parens) end(parens) end(x: 1)",
				`DisplayName=Repro.Tests.name \(parens\) end\(x: 1\)`),
			Entry("display name made only of characters that dotnet test alters",
				`"%"`, "Theory(x: 1)",
				`FullyQualifiedName=Repro.Tests.Theory\(x: 1\)`),
			Entry("plain method with a custom display name",
				"custom name", "Fact",
				`FullyQualifiedName=Repro.Tests.Fact`),
		)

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
