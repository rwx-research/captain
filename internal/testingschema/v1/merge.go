package v1

import "slices"

// Merges and flattens test results together
func Merge(allTestResults ...[]TestResults) TestResults {
	unionedTestResults := make([]TestResults, 0)
	for _, batch := range allTestResults {
		if results := union(batch); results != nil {
			unionedTestResults = append(unionedTestResults, *results)
		}
	}

	return flatten(unionedTestResults)
}

func union(separateTestResults []TestResults) *TestResults {
	if len(separateTestResults) == 0 {
		return nil
	}

	unioned, rest := separateTestResults[0], separateTestResults[1:]
	for _, testResults := range rest {
		unioned.TimingManifests = append(unioned.TimingManifests, testResults.TimingManifests...)
		unioned.DerivedFrom = append(unioned.DerivedFrom, testResults.DerivedFrom...)
		unioned.OtherErrors = append(unioned.OtherErrors, testResults.OtherErrors...)
		unioned.Tests = append(unioned.Tests, testResults.Tests...)
	}

	unioned.Summary = NewSummary(unioned.Tests, unioned.OtherErrors)
	return &unioned
}

func flatten(unionedTestResults []TestResults) TestResults {
	flattened, rest := unionedTestResults[0], unionedTestResults[1:]
	flattenedStartedEmpty := len(flattened.Tests) == 0 &&
		len(flattened.OtherErrors) == 0 &&
		len(flattened.DerivedFrom) == 0

	index := NewTestIndex(flattened.Tests, flattened.Framework)

	for batch, testResults := range rest {
		flattened.DerivedFrom = append(flattened.DerivedFrom, testResults.DerivedFrom...)
		flattened.OtherErrors = append(flattened.OtherErrors, testResults.OtherErrors...)

		sharedIdentityMatches := index.MatchSharedIdentities(flattened.Tests, testResults.Tests)

		for incomingIndex, incomingTest := range testResults.Tests {
			i, sharesIdentity := sharedIdentityMatches[incomingIndex]
			if !sharesIdentity {
				i = index.IndexOfTestToFlattenInto(flattened.Tests, incomingTest)
			}

			if i == ambiguousMatch {
				continue
			}

			if i < 0 {
				if flattenedStartedEmpty && batch == 0 {
					flattened.Tests = append(flattened.Tests, incomingTest)
				} else {
					incomingTest = incomingTest.Tag("missingInPreviousBatchOfResults", true)
					flattened.Tests = append(flattened.Tests, incomingTest)
				}
				index.add(len(flattened.Tests)-1, incomingTest)
				continue
			}

			baseTest := flattened.Tests[i]

			newAttempt := incomingTest.Attempt
			newPastAttempt := baseTest.Attempt
			if newAttempt.Status.ImpliesSkipped() {
				// do not flatten skipped statuses into existing tests because they didn't actually run again
				continue
			}
			swapped := false
			if newAttempt.Status.ImpliesFailure() && !newPastAttempt.Status.ImpliesFailure() {
				newAttempt, newPastAttempt = newPastAttempt, newAttempt
				swapped = true
			}

			// Preserve the complete attempt history from both sides. The incoming test may carry its
			// own PastAttempts (e.g. a framework's in-process retries within a single Captain
			// invocation); dropping them loses attempts and their distinct attachments (traces).
			pastAttempts := make([]TestAttempt, 0, len(baseTest.PastAttempts)+len(incomingTest.PastAttempts)+1)
			pastAttempts = append(pastAttempts, baseTest.PastAttempts...)
			if swapped {
				// headline stayed on baseTest.Attempt; incomingTest.Attempt becomes the latest past attempt
				pastAttempts = append(pastAttempts, incomingTest.PastAttempts...)
				pastAttempts = append(pastAttempts, newPastAttempt)
			} else {
				// headline moved to incomingTest.Attempt; baseTest.Attempt precedes incoming's past attempts
				pastAttempts = append(pastAttempts, newPastAttempt)
				pastAttempts = append(pastAttempts, incomingTest.PastAttempts...)
			}

			flattened.Tests[i] = Test{
				Scope:        baseTest.Scope,
				ID:           baseTest.ID,
				Name:         baseTest.Name,
				Lineage:      baseTest.Lineage,
				Location:     mostSpecificLocation(baseTest.Location, incomingTest.Location),
				Attempt:      newAttempt,
				PastAttempts: pastAttempts,
			}
		}
	}

	flattened.Summary = NewSummary(flattened.Tests, flattened.OtherErrors)
	return flattened
}

// Groups tests by everything in their identity except the location's line and column, so that a
// test which reports no line on one attempt still has a small set of candidates to match against.
type TestIndex struct {
	candidates map[string][]int

	// Only Jest is known to report a test's line and column on one attempt but not on another, so no
	// other framework flattens a test into one that never reported a position.
	matchesMissingPosition bool
}

const (
	noMatch        = -1
	ambiguousMatch = -2
)

func NewTestIndex(tests []Test, framework Framework) TestIndex {
	index := TestIndex{
		candidates:             make(map[string][]int, len(tests)),
		matchesMissingPosition: framework.Equal(JavaScriptJestFramework),
	}
	for i, test := range tests {
		index.add(i, test)
	}

	return index
}

func (index TestIndex) add(i int, test Test) {
	key := test.identityForMatching(true, true)
	index.candidates[key] = append(index.candidates[key], i)
}

// Matches the incoming tests that share an identity with each other, or with more than one test in tests.
// The result is keyed by position in incomingTests. A negative value means there is no test to flatten into.
//
// Nothing tells such tests apart, so they only match when every one that ran before ran again and passed.
func (index TestIndex) MatchSharedIdentities(tests []Test, incomingTests []Test) map[int]int {
	matches := make(map[int]int)

	incomingByIdentity := make(map[string][]int, len(incomingTests))
	for i, incomingTest := range incomingTests {
		identity := incomingTest.IdentityForMatching()
		incomingByIdentity[identity] = append(incomingByIdentity[identity], i)
	}

	for identity, incoming := range incomingByIdentity {
		originals := make([]int, 0)
		for _, i := range index.candidates[incomingTests[incoming[0]].identityForMatching(true, true)] {
			if tests[i].IdentityForMatching() == identity {
				originals = append(originals, i)
			}
		}

		if len(incoming) == 1 && len(originals) <= 1 {
			continue
		}

		incomingRan, _ := partitionByRan(incomingTests, incoming)
		originalsRan, originalsSkipped := partitionByRan(tests, originals)
		allPassed := allSuccessful(incomingTests, incomingRan)

		if len(originals) == 0 && allPassed {
			continue
		}

		match := ambiguousMatch
		if len(originals) == 0 {
			match = noMatch
		}
		for _, i := range incoming {
			matches[i] = match
		}

		if len(originals) > 0 && allPassed && len(incomingRan) >= len(originalsRan) {
			pairByMethod(matches, tests, append(originalsRan, originalsSkipped...), incomingTests, incomingRan)
		}
	}

	return matches
}

func partitionByRan(tests []Test, indexes []int) (ran []int, skipped []int) {
	for _, i := range indexes {
		if tests[i].Attempt.Status.ImpliesSkipped() {
			skipped = append(skipped, i)
		} else {
			ran = append(ran, i)
		}
	}

	return ran, skipped
}

func allSuccessful(tests []Test, indexes []int) bool {
	for _, i := range indexes {
		if tests[i].Attempt.Status.Kind != TestStatusSuccessful {
			return false
		}
	}

	return true
}

// Pairs tests with the same method first, so that an xUnit theory row keeps its own attempt history when
// the method lists the row's arguments. The rest are paired in order, and any left over join the first.
func pairByMethod(matches map[int]int, tests []Test, originals []int, incomingTests []Test, incoming []int) {
	unpairedOriginals := slices.Clone(originals)
	unpairedIncoming := make([]int, 0)

	for _, i := range incoming {
		position := slices.IndexFunc(unpairedOriginals, func(original int) bool {
			return tests[original].Attempt.Meta["method"] == incomingTests[i].Attempt.Meta["method"]
		})
		if position < 0 {
			unpairedIncoming = append(unpairedIncoming, i)
			continue
		}

		matches[i] = unpairedOriginals[position]
		unpairedOriginals = slices.Delete(unpairedOriginals, position, position+1)
	}

	for position, i := range unpairedIncoming {
		if position < len(unpairedOriginals) {
			matches[i] = unpairedOriginals[position]
		} else {
			matches[i] = originals[0]
		}
	}
}

// Finds the test in tests that incomingTest should be flattened into, or -1 when there isn't one.
func (index TestIndex) IndexOfTestToFlattenInto(tests []Test, incomingTest Test) int {
	incomingIdentity := incomingTest.IdentityForMatching()
	candidates := index.candidates[incomingTest.identityForMatching(true, true)]

	for _, i := range candidates {
		if tests[i].IdentityForMatching() == incomingIdentity {
			return i
		}
	}

	if !index.matchesMissingPosition {
		return noMatch
	}

	incomingHasPosition := incomingTest.locationHasPosition()
	looseMatch := noMatch
	looseMatches := 0

	for _, i := range candidates {
		// Matching without a position only reaches further than an identity when one side is missing a
		// line or column.
		if incomingHasPosition && tests[i].locationHasPosition() {
			continue
		}

		if tests[i].matchesIgnoringMissingPosition(incomingTest) {
			looseMatch = i
			looseMatches++
		}
	}

	// A file can declare the same test name twice, so a loose match can find more than one test.
	if looseMatches == 1 {
		return looseMatch
	}

	return noMatch
}

// Jest reports no line or column for a test that fails by timeout, but its passing retry reports
// both. Either half can be the one that went missing, so each is taken from whichever attempt knew
// it rather than preferring one attempt's location wholesale.
func mostSpecificLocation(baseLocation *Location, incomingLocation *Location) *Location {
	if baseLocation == nil {
		return incomingLocation
	}
	if incomingLocation == nil || (baseLocation.Line != nil && baseLocation.Column != nil) {
		return baseLocation
	}

	mostSpecific := *baseLocation
	if mostSpecific.Line == nil {
		mostSpecific.Line = incomingLocation.Line
	}
	if mostSpecific.Column == nil {
		mostSpecific.Column = incomingLocation.Column
	}

	return &mostSpecific
}
