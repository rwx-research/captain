package v1_test

import (
	"fmt"

	"github.com/rwx-research/captain-cli/internal/testing"
	v1 "github.com/rwx-research/captain-cli/internal/testingschema/v1"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Merge", func() {
	It("combines first-attempt manifests across files without replacing them with targeted retry timings", func() {
		first := v1.TestResults{TimingManifests: []v1.TimingManifest{{
			FileTimings: []testing.TestFileTiming{{Filepath: "a", Duration: 900}},
		}}}
		second := v1.TestResults{TimingManifests: []v1.TimingManifest{{
			FileTimings: []testing.TestFileTiming{{Filepath: "b", Duration: 400}},
		}}}
		retry := v1.TestResults{TimingManifests: []v1.TimingManifest{{
			FileTimings: []testing.TestFileTiming{{Filepath: "a", Duration: 10}},
		}}}
		merged := v1.Merge([]v1.TestResults{first, second}, []v1.TestResults{retry})
		Expect(merged.TimingManifests).To(Equal([]v1.TimingManifest{
			{FileTimings: []testing.TestFileTiming{{Filepath: "a", Duration: 900}}},
			{FileTimings: []testing.TestFileTiming{{Filepath: "b", Duration: 400}}},
		}))
		Expect(v1.StripDerivedFrom(merged).TimingManifests).To(Equal(merged.TimingManifests))
	})

	var (
		rubyRSpec1   *v1.TestResults
		rubyRSpec1_2 *v1.TestResults
		rubyRSpec2   *v1.TestResults
	)

	BeforeEach(func() {
		rubyRSpec1 = &v1.TestResults{
			DerivedFrom: []v1.OriginalTestResults{
				{OriginalFilePath: "path 1"},
				{OriginalFilePath: "path 2"},
			},
			Framework: v1.RubyRSpecFramework,
			OtherErrors: []v1.OtherError{
				{Message: "other error 1"},
			},
			Summary: v1.Summary{
				Status:      v1.SummaryStatusFailed,
				Tests:       3,
				OtherErrors: 1,
				Successful:  1,
				Failed:      1,
				Skipped:     1,
			},
			Tests: []v1.Test{
				{Name: "test 1", Attempt: v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()}},
				{Name: "test 2", Attempt: v1.TestAttempt{Status: v1.NewFailedTestStatus(nil, nil, nil)}},
				{Name: "test 3", Attempt: v1.TestAttempt{Status: v1.NewSkippedTestStatus(nil)}},
			},
		}
		rubyRSpec1_2 = &v1.TestResults{
			DerivedFrom: []v1.OriginalTestResults{
				{OriginalFilePath: "path 1", GroupNumber: 2},
			},
			Framework: v1.RubyRSpecFramework,
			Summary: v1.Summary{
				Status:     v1.SummaryStatusFailed,
				Tests:      2,
				Successful: 1,
				Failed:     1,
			},
			Tests: []v1.Test{
				{Name: "test 1", Attempt: v1.TestAttempt{Status: v1.NewFailedTestStatus(nil, nil, nil)}},
				{Name: "test 2", Attempt: v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()}},
			},
		}
		rubyRSpec2 = &v1.TestResults{
			DerivedFrom: []v1.OriginalTestResults{
				{OriginalFilePath: "path 3"},
			},
			Framework: v1.RubyRSpecFramework,
			OtherErrors: []v1.OtherError{
				{Message: "other error 2"},
				{Message: "other error 3"},
			},
			Summary: v1.Summary{
				Status:      v1.SummaryStatusFailed,
				Tests:       3,
				OtherErrors: 2,
				Successful:  1,
				Failed:      1,
				Skipped:     1,
			},
			Tests: []v1.Test{
				{Name: "test 4", Attempt: v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()}},
				{Name: "test 5", Attempt: v1.TestAttempt{Status: v1.NewFailedTestStatus(nil, nil, nil)}},
				{Name: "test 6", Attempt: v1.TestAttempt{Status: v1.NewSkippedTestStatus(nil)}},
			},
		}
	})

	It("unions and flattens results", func() {
		Expect(v1.Merge(
			[]v1.TestResults{*rubyRSpec1, *rubyRSpec2},
			[]v1.TestResults{*rubyRSpec1_2},
		)).To(Equal(
			v1.TestResults{
				DerivedFrom: []v1.OriginalTestResults{
					{OriginalFilePath: "path 1"},
					{OriginalFilePath: "path 2"},
					{OriginalFilePath: "path 3"},
					{OriginalFilePath: "path 1", GroupNumber: 2},
				},
				Framework: v1.RubyRSpecFramework,
				OtherErrors: []v1.OtherError{
					{Message: "other error 1"},
					{Message: "other error 2"},
					{Message: "other error 3"},
				},
				Summary: v1.Summary{
					Status:      v1.SummaryStatusFailed,
					Tests:       6,
					Flaky:       2,
					OtherErrors: 3,
					Successful:  3,
					Failed:      1,
					Skipped:     2,
					Retries:     2,
				},
				Tests: []v1.Test{
					{
						Name:         "test 1",
						Attempt:      v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
						PastAttempts: []v1.TestAttempt{{Status: v1.NewFailedTestStatus(nil, nil, nil)}},
					},
					{
						Name:         "test 2",
						Attempt:      v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
						PastAttempts: []v1.TestAttempt{{Status: v1.NewFailedTestStatus(nil, nil, nil)}},
					},
					{Name: "test 3", Attempt: v1.TestAttempt{Status: v1.NewSkippedTestStatus(nil)}},
					{Name: "test 4", Attempt: v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()}},
					{Name: "test 5", Attempt: v1.TestAttempt{Status: v1.NewFailedTestStatus(nil, nil, nil)}},
					{Name: "test 6", Attempt: v1.TestAttempt{Status: v1.NewSkippedTestStatus(nil)}},
				},
			},
		))
	})

	It("flattens on all top-level test fields across many batches", func() {
		str1 := "1"
		str2 := "2"
		str3 := "3"
		str4 := "4"
		str5 := "5"

		int1 := 1
		int2 := 2

		scope1 := "scope1"
		id1 := "id1"
		id1other := "id1"
		name1 := "name1"
		lineage1 := []string{"name", "1"}
		location1 := v1.Location{File: "file1.rb", Line: &int1}
		location1other := v1.Location{File: "file1.rb", Line: &int1}

		scope2 := "scope2"
		id2 := "id2"
		name2 := "name2"
		lineage2 := []string{"name", "2"}
		location2 := v1.Location{File: "file1.rb", Line: &int2}

		results1 := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&str1, nil, nil)},
				},
				{
					ID:           &id1,
					Name:         name2,
					Lineage:      lineage1,
					Location:     &location1,
					Attempt:      v1.TestAttempt{Status: v1.NewFailedTestStatus(&str2, nil, nil)},
					PastAttempts: []v1.TestAttempt{{Status: v1.NewFailedTestStatus(&str2, nil, nil)}},
				},
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage2,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&str3, nil, nil)},
				},
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location2,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&str4, nil, nil)},
				},
				{
					ID:       &id2,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&str5, nil, nil)},
				},
				{
					ID:       &id2,
					Name:     name2,
					Lineage:  lineage2,
					Location: &location2,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
				{
					Scope:    &scope1,
					ID:       &id2,
					Name:     name2,
					Lineage:  lineage2,
					Location: &location2,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
				{
					Scope:    &scope2,
					ID:       &id2,
					Name:     name2,
					Lineage:  lineage2,
					Location: &location2,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
			},
		}

		results2 := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					ID:       &id1other,
					Name:     name1,
					Lineage:  lineage2,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&str3, nil, nil)},
				},
				{
					ID:       &id2,
					Name:     name2,
					Lineage:  lineage2,
					Location: &location2,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
				{
					Scope:    &scope1,
					ID:       &id2,
					Name:     name2,
					Lineage:  lineage2,
					Location: &location2,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(nil, nil, nil)},
				},
			},
		}

		results3 := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location1other,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
				{
					ID:       &id2,
					Name:     name2,
					Lineage:  lineage2,
					Location: &location2,
					Attempt:  v1.TestAttempt{Status: v1.NewCanceledTestStatus()},
				},
			},
		}

		Expect(v1.Merge([]v1.TestResults{results1}, []v1.TestResults{results2}, []v1.TestResults{results3})).To(Equal(
			v1.TestResults{
				Framework: v1.RubyRSpecFramework,
				Summary: v1.Summary{
					Status:     v1.SummaryStatusFailed,
					Tests:      8,
					Retries:    5,
					Flaky:      2,
					Failed:     4,
					Successful: 4,
				},
				Tests: []v1.Test{
					{
						ID:           &id1,
						Name:         name1,
						Lineage:      lineage1,
						Location:     &location1,
						Attempt:      v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
						PastAttempts: []v1.TestAttempt{{Status: v1.NewFailedTestStatus(&str1, nil, nil)}},
					},
					{
						ID:           &id1,
						Name:         name2,
						Lineage:      lineage1,
						Location:     &location1,
						Attempt:      v1.TestAttempt{Status: v1.NewFailedTestStatus(&str2, nil, nil)},
						PastAttempts: []v1.TestAttempt{{Status: v1.NewFailedTestStatus(&str2, nil, nil)}},
					},
					{
						ID:           &id1,
						Name:         name1,
						Lineage:      lineage2,
						Location:     &location1,
						Attempt:      v1.TestAttempt{Status: v1.NewFailedTestStatus(&str3, nil, nil)},
						PastAttempts: []v1.TestAttempt{{Status: v1.NewFailedTestStatus(&str3, nil, nil)}},
					},
					{
						ID:       &id1,
						Name:     name1,
						Lineage:  lineage1,
						Location: &location2,
						Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&str4, nil, nil)},
					},
					{
						ID:       &id2,
						Name:     name1,
						Lineage:  lineage1,
						Location: &location1,
						Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&str5, nil, nil)},
					},
					{
						ID:       &id2,
						Name:     name2,
						Lineage:  lineage2,
						Location: &location2,
						Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
						PastAttempts: []v1.TestAttempt{
							{Status: v1.NewSuccessfulTestStatus()},
							{Status: v1.NewCanceledTestStatus()},
						},
					},
					{
						Scope:    &scope1,
						ID:       &id2,
						Name:     name2,
						Lineage:  lineage2,
						Location: &location2,
						Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
						PastAttempts: []v1.TestAttempt{
							{Status: v1.NewFailedTestStatus(nil, nil, nil)},
						},
					},
					{
						Scope:    &scope2,
						ID:       &id2,
						Name:     name2,
						Lineage:  lineage2,
						Location: &location2,
						Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
					},
				},
			},
		))
	})

	It("flattens across batches when there are empty batches", func() {
		int2 := 2

		id2 := "id2"
		name2 := "name2"
		lineage2 := []string{"name", "2"}
		location2 := v1.Location{File: "file1.rb", Line: &int2}

		results1 := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					ID:       &id2,
					Name:     name2,
					Lineage:  lineage2,
					Location: &location2,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
			},
		}

		results2 := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					ID:       &id2,
					Name:     name2,
					Lineage:  lineage2,
					Location: &location2,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
			},
		}

		results3 := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					ID:       &id2,
					Name:     name2,
					Lineage:  lineage2,
					Location: &location2,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
			},
		}

		Expect(v1.Merge(
			[]v1.TestResults{results1},
			[]v1.TestResults{},
			[]v1.TestResults{results2},
			[]v1.TestResults{},
			[]v1.TestResults{},
			[]v1.TestResults{results3},
		)).To(Equal(
			v1.TestResults{
				Framework: v1.RubyRSpecFramework,
				Summary: v1.Summary{
					Status:     v1.SummaryStatusSuccessful,
					Tests:      1,
					Retries:    1,
					Successful: 1,
				},
				Tests: []v1.Test{
					{
						ID:       &id2,
						Name:     name2,
						Lineage:  lineage2,
						Location: &location2,
						Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
						PastAttempts: []v1.TestAttempt{
							{Status: v1.NewSuccessfulTestStatus()},
							{Status: v1.NewSuccessfulTestStatus()},
						},
					},
				},
			},
		))
	})

	It("unions any tests found in batches that were not in previous ones", func() {
		str1 := "1"
		str2 := "2"

		int1 := 1
		int2 := 2

		id1 := "id1"
		name1 := "name1"
		lineage1 := []string{"name", "1"}
		location1 := v1.Location{File: "file1.rb", Line: &int1}

		id2 := "id2"
		name2 := "name2"
		lineage2 := []string{"name", "2"}
		location2 := v1.Location{File: "file1.rb", Line: &int2}

		results1 := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&str1, nil, nil)},
				},
			},
		}

		results2 := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage2,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&str2, nil, nil)},
				},
			},
		}

		results3 := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					ID:       &id2,
					Name:     name2,
					Lineage:  lineage2,
					Location: &location2,
					Attempt:  v1.TestAttempt{Status: v1.NewCanceledTestStatus()},
				},
			},
		}

		Expect(v1.Merge(
			[]v1.TestResults{results1},
			[]v1.TestResults{results2},
			[]v1.TestResults{results3},
		)).To(Equal(
			v1.TestResults{
				Framework: v1.RubyRSpecFramework,
				Summary: v1.Summary{
					Status:   v1.SummaryStatusFailed,
					Tests:    3,
					Failed:   2,
					Canceled: 1,
				},
				Tests: []v1.Test{
					{
						ID:       &id1,
						Name:     name1,
						Lineage:  lineage1,
						Location: &location1,
						Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&str1, nil, nil)},
					},
					{
						ID:       &id1,
						Name:     name1,
						Lineage:  lineage2,
						Location: &location1,
						Attempt: v1.TestAttempt{
							Status: v1.NewFailedTestStatus(&str2, nil, nil),
							Meta: map[string]any{
								"__rwx": map[string]any{
									"missingInPreviousBatchOfResults": true,
								},
							},
						},
					},
					{
						ID:       &id2,
						Name:     name2,
						Lineage:  lineage2,
						Location: &location2,
						Attempt: v1.TestAttempt{
							Status: v1.NewCanceledTestStatus(),
							Meta: map[string]any{
								"__rwx": map[string]any{
									"missingInPreviousBatchOfResults": true,
								},
							},
						},
					},
				},
			},
		))
	})

	It("does not merge into tests that share an identity when fewer of them ran again", func() {
		str1 := "1"

		int1 := 1

		id1 := "id1"
		name1 := "name1"
		lineage1 := []string{"name", "1"}
		location1 := v1.Location{File: "file1.rb", Line: &int1}

		results1 := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&str1, nil, nil)},
				},
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewCanceledTestStatus()},
				},
			},
		}

		results2 := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
			},
		}

		Expect(v1.Merge(
			[]v1.TestResults{results1},
			[]v1.TestResults{results2},
		)).To(Equal(
			v1.TestResults{
				Framework: v1.RubyRSpecFramework,
				Summary: v1.Summary{
					Status:   v1.SummaryStatusFailed,
					Tests:    2,
					Failed:   1,
					Canceled: 1,
				},
				Tests: []v1.Test{
					{
						ID:       &id1,
						Name:     name1,
						Lineage:  lineage1,
						Location: &location1,
						Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&str1, nil, nil)},
					},
					{
						ID:       &id1,
						Name:     name1,
						Lineage:  lineage1,
						Location: &location1,
						Attempt:  v1.TestAttempt{Status: v1.NewCanceledTestStatus()},
					},
				},
			},
		))
	})

	It("does not flatten attempts that didn't actually run", func() {
		int1 := 1

		id1 := "id1"
		name1 := "name1"
		lineage1 := []string{"name", "1"}
		location1 := v1.Location{File: "file1.rb", Line: &int1}

		results1 := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
			},
		}

		results2 := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewSkippedTestStatus(nil)},
				},
			},
		}

		Expect(v1.Merge(
			[]v1.TestResults{results1},
			[]v1.TestResults{results2},
		)).To(Equal(
			v1.TestResults{
				Framework: v1.RubyRSpecFramework,
				Summary: v1.Summary{
					Status:     v1.SummaryStatusSuccessful,
					Tests:      1,
					Successful: 1,
				},
				Tests: []v1.Test{
					{
						ID:       &id1,
						Name:     name1,
						Lineage:  lineage1,
						Location: &location1,
						Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
					},
				},
			},
		))
	})

	It("preserves the incoming test's own past attempts across batches", func() {
		int1 := 1
		id1 := "id1"
		name1 := "name1"
		lineage1 := []string{"name", "1"}
		location1 := v1.Location{File: "file1.rb", Line: &int1}

		baseP0 := "base-p0"
		baseP1 := "base-p1"
		baseHeadline := "base-headline"
		incP0 := "inc-p0"
		incP1 := "inc-p1"
		incHeadline := "inc-headline"

		// First invocation: an attempt with its own in-process retries (e.g. a framework retrying).
		results1 := v1.TestResults{
			Framework: v1.JavaScriptPlaywrightFramework,
			Tests: []v1.Test{
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&baseHeadline, nil, nil)},
					PastAttempts: []v1.TestAttempt{
						{Status: v1.NewFailedTestStatus(&baseP0, nil, nil)},
						{Status: v1.NewFailedTestStatus(&baseP1, nil, nil)},
					},
				},
			},
		}

		// Second invocation (a targeted retry) with its own in-process retries.
		results2 := v1.TestResults{
			Framework: v1.JavaScriptPlaywrightFramework,
			Tests: []v1.Test{
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&incHeadline, nil, nil)},
					PastAttempts: []v1.TestAttempt{
						{Status: v1.NewFailedTestStatus(&incP0, nil, nil)},
						{Status: v1.NewFailedTestStatus(&incP1, nil, nil)},
					},
				},
			},
		}

		merged := v1.Merge([]v1.TestResults{results1}, []v1.TestResults{results2})

		Expect(merged.Tests).To(HaveLen(1))
		Expect(merged.Tests[0].Attempt).To(Equal(
			v1.TestAttempt{Status: v1.NewFailedTestStatus(&incHeadline, nil, nil)},
		))
		// Full chronological history, headline excluded: base's full sequence, then incoming's past.
		Expect(merged.Tests[0].PastAttempts).To(Equal([]v1.TestAttempt{
			{Status: v1.NewFailedTestStatus(&baseP0, nil, nil)},
			{Status: v1.NewFailedTestStatus(&baseP1, nil, nil)},
			{Status: v1.NewFailedTestStatus(&baseHeadline, nil, nil)},
			{Status: v1.NewFailedTestStatus(&incP0, nil, nil)},
			{Status: v1.NewFailedTestStatus(&incP1, nil, nil)},
		}))
	})

	It("keeps a passing headline while preserving both sides' past attempts", func() {
		int1 := 1
		id1 := "id1"
		name1 := "name1"
		lineage1 := []string{"name", "1"}
		location1 := v1.Location{File: "file1.rb", Line: &int1}

		baseP0 := "base-p0"
		incP0 := "inc-p0"
		incHeadline := "inc-headline"

		// First invocation eventually passed.
		results1 := v1.TestResults{
			Framework: v1.JavaScriptPlaywrightFramework,
			Tests: []v1.Test{
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
					PastAttempts: []v1.TestAttempt{
						{Status: v1.NewFailedTestStatus(&baseP0, nil, nil)},
					},
				},
			},
		}

		// A later invocation failed; the passing attempt must remain the headline.
		results2 := v1.TestResults{
			Framework: v1.JavaScriptPlaywrightFramework,
			Tests: []v1.Test{
				{
					ID:       &id1,
					Name:     name1,
					Lineage:  lineage1,
					Location: &location1,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&incHeadline, nil, nil)},
					PastAttempts: []v1.TestAttempt{
						{Status: v1.NewFailedTestStatus(&incP0, nil, nil)},
					},
				},
			},
		}

		merged := v1.Merge([]v1.TestResults{results1}, []v1.TestResults{results2})

		Expect(merged.Tests).To(HaveLen(1))
		Expect(merged.Tests[0].Attempt).To(Equal(v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()}))
		Expect(merged.Tests[0].PastAttempts).To(Equal([]v1.TestAttempt{
			{Status: v1.NewFailedTestStatus(&baseP0, nil, nil)},
			{Status: v1.NewFailedTestStatus(&incP0, nil, nil)},
			{Status: v1.NewFailedTestStatus(&incHeadline, nil, nil)},
		}))
	})

	describeTestsThatShareAnIdentity := func(framework v1.Framework) {
		passed := v1.NewSuccessfulTestStatus()
		failed := v1.NewFailedTestStatus(nil, nil, nil)
		skipped := v1.NewSkippedTestStatus(nil)

		row := func(argument string, status v1.TestStatus) v1.Test {
			return v1.Test{
				Name: "Repro.Tests.Theory",
				Attempt: v1.TestAttempt{
					Meta:   map[string]any{"method": "Theory(x: " + argument + ")"},
					Status: status,
				},
			}
		}
		results := func(tests ...v1.Test) v1.TestResults {
			return v1.TestResults{Framework: framework, Tests: tests}
		}
		statuses := func(testResults v1.TestResults) []v1.TestStatusKind {
			kinds := make([]v1.TestStatusKind, 0)
			for _, test := range testResults.Tests {
				kinds = append(kinds, test.Attempt.Status.Kind)
			}
			return kinds
		}

		DescribeTable("keeps the original results unless every row ran again and passed",
			func(original v1.TestResults, retry v1.TestResults) {
				merged := v1.Merge([]v1.TestResults{original}, []v1.TestResults{retry})
				Expect(statuses(merged)).To(Equal(statuses(original)))
				Expect(merged.Summary.Status).To(Equal(v1.SummaryStatusFailed))
			},
			Entry("the first row fails again and the other passes",
				results(row("1", failed), row("2", passed)), results(row("1", failed), row("2", passed))),
			Entry("the first row fails again and is reported last",
				results(row("1", failed), row("2", passed)), results(row("2", passed), row("1", failed))),
			Entry("the last row fails again and the other passes",
				results(row("1", passed), row("2", failed)), results(row("1", passed), row("2", failed))),
			Entry("one of two failed rows recovers",
				results(row("1", failed), row("2", failed)), results(row("1", passed), row("2", failed))),
			Entry("a row is skipped on the retry",
				results(row("1", failed), row("2", passed)), results(row("1", skipped), row("2", passed))),
			Entry("fewer rows ran on the retry",
				results(row("1", failed), row("2", passed)), results(row("2", passed))),
			Entry("more rows ran on the retry and one of them failed",
				results(row("1", failed)), results(row("1", failed), row("2", passed))),
		)

		It("flattens each row into its own original when every row passes", func() {
			merged := v1.Merge(
				[]v1.TestResults{results(row("1", passed), row("2", failed))},
				[]v1.TestResults{results(row("2", passed), row("1", passed))},
			)

			Expect(statuses(merged)).To(Equal([]v1.TestStatusKind{passed.Kind, passed.Kind}))
			Expect(merged.Summary.Status).To(Equal(v1.SummaryStatusSuccessful))
			for i, method := range []string{"Theory(x: 1)", "Theory(x: 2)"} {
				Expect(merged.Tests[i].Attempt.Meta["method"]).To(Equal(method))
				Expect(merged.Tests[i].PastAttempts).To(HaveLen(1))
				Expect(merged.Tests[i].PastAttempts[0].Meta["method"]).To(Equal(method))
			}
			Expect(merged.Tests[0].Flaky()).To(BeFalse())
			Expect(merged.Tests[1].Flaky()).To(BeTrue())
		})

		It("flattens rows whose methods changed or are identical when every row passes", func() {
			merged := v1.Merge(
				[]v1.TestResults{results(row("a", failed), row("a", failed), row("b", failed))},
				[]v1.TestResults{results(row("c", passed), row("a", passed), row("a", passed))},
			)

			Expect(statuses(merged)).To(Equal([]v1.TestStatusKind{passed.Kind, passed.Kind, passed.Kind}))
		})

		It("recovers on a later retry in which every row passes", func() {
			merged := v1.Merge(
				[]v1.TestResults{results(row("1", failed), row("2", failed))},
				[]v1.TestResults{results(row("1", passed), row("2", failed))},
				[]v1.TestResults{results(row("1", passed), row("2", passed))},
			)

			Expect(statuses(merged)).To(Equal([]v1.TestStatusKind{passed.Kind, passed.Kind}))
		})

		It("flattens every row into the original when more rows ran on the retry and all of them passed", func() {
			merged := v1.Merge(
				[]v1.TestResults{results(row("1", failed))},
				[]v1.TestResults{results(row("1", passed), row("2", passed))},
			)

			Expect(statuses(merged)).To(Equal([]v1.TestStatusKind{passed.Kind}))
			Expect(merged.Tests[0].PastAttempts).To(HaveLen(2))
		})

		It("does not wait for a skipped row to run", func() {
			merged := v1.Merge(
				[]v1.TestResults{results(row("1", skipped), row("2", failed))},
				[]v1.TestResults{results(row("1", skipped), row("2", passed))},
			)

			Expect(statuses(merged)).To(Equal([]v1.TestStatusKind{skipped.Kind, passed.Kind}))
		})

		It("keeps the rows apart when none of them were in the previous results", func() {
			merged := v1.Merge(
				[]v1.TestResults{results()},
				[]v1.TestResults{results(row("1", failed), row("2", passed))},
			)

			Expect(statuses(merged)).To(Equal([]v1.TestStatusKind{failed.Kind, passed.Kind}))
		})
	}

	for _, framework := range []v1.Framework{
		v1.DotNetxUnitFramework,
		v1.JavaScriptCypressFramework,
		v1.JavaScriptJestFramework,
	} {
		Describe(fmt.Sprintf("%v tests that share an identity", framework), func() {
			describeTestsThatShareAnIdentity(framework)
		})
	}

	It("takes the line and column from whichever attempt knew each of them", func() {
		message := "flaked"

		line := 10
		column := 3

		name := "partially located"
		lineage := []string{name}
		withLine := v1.Location{File: "flake.test.ts", Line: &line}
		withColumn := v1.Location{File: "flake.test.ts", Column: &column}

		original := v1.TestResults{
			Framework: v1.JavaScriptJestFramework,
			Tests: []v1.Test{
				{
					Name:     name,
					Lineage:  lineage,
					Location: &withLine,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&message, nil, nil)},
				},
			},
		}

		retry := v1.TestResults{
			Framework: v1.JavaScriptJestFramework,
			Tests: []v1.Test{
				{
					Name:     name,
					Lineage:  lineage,
					Location: &withColumn,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
			},
		}

		merged := v1.Merge([]v1.TestResults{original}, []v1.TestResults{retry})

		Expect(merged.Tests).To(HaveLen(1))
		Expect(merged.Tests[0].Location.Line).To(Equal(&line))
		Expect(merged.Tests[0].Location.Column).To(Equal(&column))
	})

	It("only flattens a location that is missing a position for Jest", func() {
		message := "flaked"

		line := 58
		column := 1

		name := "times out once, then passes"
		lineage := []string{name}
		locationWithoutPosition := v1.Location{File: "flake_spec.rb"}
		locationWithPosition := v1.Location{File: "flake_spec.rb", Line: &line, Column: &column}

		original := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					Name:     name,
					Lineage:  lineage,
					Location: &locationWithoutPosition,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&message, nil, nil)},
				},
			},
		}

		retry := v1.TestResults{
			Framework: v1.RubyRSpecFramework,
			Tests: []v1.Test{
				{
					Name:     name,
					Lineage:  lineage,
					Location: &locationWithPosition,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
			},
		}

		merged := v1.Merge([]v1.TestResults{original}, []v1.TestResults{retry})

		Expect(merged.Tests).To(HaveLen(2))
		Expect(merged.Summary.Failed).To(Equal(1))
		Expect(merged.Summary.Flaky).To(Equal(0))
	})

	It("flattens a test whose location line and column are only reported on some attempts", func() {
		message := "Exceeded timeout of 10000 ms for a test."

		line := 58
		column := 1

		name := "times out once, then passes"
		lineage := []string{name}
		locationWithoutPosition := v1.Location{File: "flake.test.ts"}
		locationWithPosition := v1.Location{File: "flake.test.ts", Line: &line, Column: &column}

		original := v1.TestResults{
			Framework: v1.JavaScriptJestFramework,
			Tests: []v1.Test{
				{
					Name:     name,
					Lineage:  lineage,
					Location: &locationWithoutPosition,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&message, nil, nil)},
				},
			},
		}

		retry := v1.TestResults{
			Framework: v1.JavaScriptJestFramework,
			Tests: []v1.Test{
				{
					Name:     name,
					Lineage:  lineage,
					Location: &locationWithPosition,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
			},
		}

		Expect(v1.Merge(
			[]v1.TestResults{original},
			[]v1.TestResults{retry},
		)).To(Equal(
			v1.TestResults{
				Framework: v1.JavaScriptJestFramework,
				Summary: v1.Summary{
					Status:     v1.SummaryStatusSuccessful,
					Tests:      1,
					Flaky:      1,
					Successful: 1,
					Retries:    1,
				},
				Tests: []v1.Test{
					{
						Name:     name,
						Lineage:  lineage,
						Location: &locationWithPosition,
						Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
						PastAttempts: []v1.TestAttempt{
							{Status: v1.NewFailedTestStatus(&message, nil, nil)},
						},
					},
				},
			},
		))
	})

	It("keeps the line and column when only the earlier attempt was missing them", func() {
		message := "Exceeded timeout of 10000 ms for a test."

		line := 58
		column := 1

		name := "times out once, then passes"
		lineage := []string{name}
		locationWithoutPosition := v1.Location{File: "flake.test.ts"}
		locationWithPosition := v1.Location{File: "flake.test.ts", Line: &line, Column: &column}

		failed := v1.TestResults{
			Framework: v1.JavaScriptJestFramework,
			Tests: []v1.Test{{
				Name:     name,
				Lineage:  lineage,
				Location: &locationWithoutPosition,
				Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&message, nil, nil)},
			}},
		}

		retried := v1.TestResults{
			Framework: v1.JavaScriptJestFramework,
			Tests: []v1.Test{{
				Name:     name,
				Lineage:  lineage,
				Location: &locationWithPosition,
				Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
			}},
		}

		merged := v1.Merge([]v1.TestResults{failed}, []v1.TestResults{retried})

		Expect(merged.Tests).To(HaveLen(1))
		Expect(merged.Tests[0].Location.Line).To(Equal(&line))
		Expect(merged.Tests[0].Location.Column).To(Equal(&column))
	})

	It("does not flatten a test whose location is missing into an ambiguous set of matches", func() {
		message := "Exceeded timeout of 10000 ms for a test."

		firstLine := 10
		secondLine := 20
		column := 1

		name := "runs the case"
		lineage := []string{name}
		firstLocation := v1.Location{File: "each.test.ts", Line: &firstLine, Column: &column}
		secondLocation := v1.Location{File: "each.test.ts", Line: &secondLine, Column: &column}
		locationWithoutPosition := v1.Location{File: "each.test.ts"}

		original := v1.TestResults{
			Framework: v1.JavaScriptJestFramework,
			Tests: []v1.Test{
				{
					Name:     name,
					Lineage:  lineage,
					Location: &firstLocation,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&message, nil, nil)},
				},
				{
					Name:     name,
					Lineage:  lineage,
					Location: &secondLocation,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&message, nil, nil)},
				},
			},
		}

		retry := v1.TestResults{
			Framework: v1.JavaScriptJestFramework,
			Tests: []v1.Test{
				{
					Name:     name,
					Lineage:  lineage,
					Location: &locationWithoutPosition,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
			},
		}

		merged := v1.Merge([]v1.TestResults{original}, []v1.TestResults{retry})

		Expect(merged.Tests).To(HaveLen(3))
		Expect(merged.Tests[0].PastAttempts).To(BeEmpty())
		Expect(merged.Tests[1].PastAttempts).To(BeEmpty())
		Expect(merged.Tests[2].Attempt.Meta).To(Equal(map[string]any{
			"__rwx": map[string]any{"missingInPreviousBatchOfResults": true},
		}))
		Expect(merged.Summary.Failed).To(Equal(2))
	})

	It("flattens into an exact match rather than one that is only known to the same file", func() {
		message := "Exceeded timeout of 10000 ms for a test."

		line := 20
		column := 1

		name := "runs the case"
		lineage := []string{name}
		locationWithoutPosition := v1.Location{File: "each.test.ts"}
		locationWithPosition := v1.Location{File: "each.test.ts", Line: &line, Column: &column}

		original := v1.TestResults{
			Framework: v1.JavaScriptJestFramework,
			Tests: []v1.Test{
				{
					Name:     name,
					Lineage:  lineage,
					Location: &locationWithoutPosition,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&message, nil, nil)},
				},
				{
					Name:     name,
					Lineage:  lineage,
					Location: &locationWithPosition,
					Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(&message, nil, nil)},
				},
			},
		}

		retry := v1.TestResults{
			Framework: v1.JavaScriptJestFramework,
			Tests: []v1.Test{
				{
					Name:     name,
					Lineage:  lineage,
					Location: &locationWithPosition,
					Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
				},
			},
		}

		merged := v1.Merge([]v1.TestResults{original}, []v1.TestResults{retry})

		Expect(merged.Tests).To(HaveLen(2))
		Expect(merged.Tests[0].Attempt.Status.Kind).To(Equal(v1.TestStatusFailed))
		Expect(merged.Tests[0].PastAttempts).To(BeEmpty())
		Expect(merged.Tests[1].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
		Expect(merged.Tests[1].PastAttempts).To(HaveLen(1))
	})
})
