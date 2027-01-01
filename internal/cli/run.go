package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mattn/go-shellwords"
	"golang.org/x/sync/errgroup"

	"github.com/rwx-research/captain-cli/internal/backend"
	"github.com/rwx-research/captain-cli/internal/backend/local"
	"github.com/rwx-research/captain-cli/internal/backend/remote"
	"github.com/rwx-research/captain-cli/internal/errors"
	"github.com/rwx-research/captain-cli/internal/exec"
	"github.com/rwx-research/captain-cli/internal/mint"
	"github.com/rwx-research/captain-cli/internal/providers"
	"github.com/rwx-research/captain-cli/internal/reporting"
	"github.com/rwx-research/captain-cli/internal/targetedretries"
	"github.com/rwx-research/captain-cli/internal/templating"
	v1 "github.com/rwx-research/captain-cli/internal/testingschema/v1"
)

// RunSuite runs the specified build- or test-suite and optionally uploads the resulting test results file.
func (s Service) RunSuite(ctx context.Context, cfg RunConfig) (finalErr error) {
	err := cfg.Validate(s.Log)
	if err != nil {
		return errors.WithStack(err)
	}

	// Fetch run configuration in the background
	var apiConfiguration backend.RunConfiguration
	eg, egCtx := errgroup.WithContext(ctx)
	eg.Go(func() error {
		apiConfiguration, err = s.API.GetRunConfiguration(egCtx, cfg.SuiteID)
		if err != nil {
			return errors.WithStack(err)
		}

		if len(apiConfiguration.QuarantinedTests) == 0 {
			s.Log.Debug("No quarantined tests defined in Captain")
		}

		cfg.CloudOrganizationSlug = apiConfiguration.OrganizationSlug

		return nil
	})

	stdout := os.Stdout
	if cfg.Quiet {
		// According to the documentation, passing in a nil pointer to `os.Exec`
		// should also work - however, that seems to open /dev/null with the
		// wrong flags, leading to errors like
		// `cat: standard output: Bad file descriptor`
		stdout, err = os.OpenFile(os.DevNull, os.O_APPEND|os.O_WRONLY, 0o666)
		if err != nil {
			s.Log.Warnf("Could not open %s for writing", os.DevNull)
		}
	}

	var runErr error
	var testResults *v1.TestResults
	var newlyExecutedTestResults *v1.TestResults
	var testResultsFiles []string

	startingRetryID := 0
	lastRetryID := 0
	if cfg.DidRetryFailedTestsInMint {
		testResults, err = mint.ReadFailedTestResults(s.FileSystem)
		if err != nil {
			return errors.Wrap(err, "Could not load the failed tests from the previous attempt")
		}
		previousLastRetryIDValue, ok := testResults.Meta["last_retry_id"]
		if !ok {
			return errors.NewInternalError("Could not detect last retry ID in previous test results")
		}

		// JSON numbers are parsed as float64, so we need to handle both int and float64
		switch v := previousLastRetryIDValue.(type) {
		case int:
			startingRetryID = v
		case float64:
			startingRetryID = int(v)
		default:
			return errors.NewInternalError(
				"Last retry ID in previous test results is not a number: %v (type: %T)",
				previousLastRetryIDValue,
				previousLastRetryIDValue,
			)
		}

		err = mint.RestoreIntermediateArtifacts(s.FileSystem, cfg.IntermediateArtifactsPath)
		if err != nil {
			return errors.Wrap(err, "Could not restore intermediate artifacts from the previous attempt")
		}

		if testResults.Summary.OtherErrors > 0 {
			errorMessage := fmt.Sprintf(
				"The previous execution of this test suite had errors that occurred outside the test suite. "+
					"These errors cannot be retried individually. Use 'Retry' instead of %q.",
				mint.RetryFailedTestsLabel(),
			)
			_ = mint.WriteError(s.FileSystem, errorMessage)
			return errors.NewInputError("%s", errorMessage)
		}

		hasFailures := false

		for _, test := range testResults.Tests {
			if test.Attempt.Status.ImpliesFailure() {
				hasFailures = true
				break
			}
		}

		if !hasFailures {
			if os.Getenv("CAPTAIN_RETRY_FAILED_TESTS_PASS_ON_NO_TESTS") == "true" {
				s.Log.Infoln("No tests to retry detected")
				newlyExecutedTestResults = v1.NewTestResults(testResults.Framework, []v1.Test{}, []v1.OtherError{})
			} else {
				return errors.NewRetryError("No tests to retry detected")
			}
		} else {
			// Wait until run configuration was fetched. Ignore any errors.
			if err := eg.Wait(); err != nil {
				s.Log.Warnf("Unable to fetch run configuration from Captain: %s", err)
			}

			cfg.Retries++
			if cfg.Retries < 1 {
				cfg.Retries = 1
			}
			cfg.FlakyRetries++
			if cfg.FlakyRetries < 1 {
				cfg.FlakyRetries = 1
			}

			// start with runErr in an error state to represent the error from the previous task attempt
			runErr = errors.NewExecutionError(1, "test suite had failed tests")

			newlyExecutedTestResults = v1.NewTestResults(testResults.Framework, []v1.Test{}, []v1.OtherError{})
			testResults, newlyExecutedTestResults, lastRetryID, err = s.attemptRetries(
				ctx,
				testResults,
				newlyExecutedTestResults,
				cfg,
				apiConfiguration,
				startingRetryID,
			)
			if err != nil {
				if _, ok := errors.AsRetryError(err); ok || mint.StoppedForSpotInterruption(s.FileSystem, err) {
					return errors.WithStack(err)
				}
				s.Log.Warnf("An issue occurred while retrying your tests: %v", err)
			}
		}
	} else {
		runCommand, err := s.makeRunCommand(ctx, cfg)
		if err != nil {
			return errors.Wrapf(err, "Failed to assemble run command")
		}

		// Short circuit and print warning info (e.g attempting to run an empty partition)
		if runCommand.shortCircuit {
			s.Log.Warnf(runCommand.shortCircuitInfo)
			os.Exit(0)
		}

		// Run sub-command
		ctx, cmdErr := s.runCommand(ctx, runCommand.commandArgs, stdout, []string{})
		if mint.StoppedForSpotInterruption(s.FileSystem, cmdErr) {
			s.Log.Infoln("The test suite stopped for a spot interruption; exiting so that RWX can retry it")
			return errors.WithStack(cmdErr)
		}
		testResults, testResultsFiles, runErr, err = s.handleCommandOutcome(cfg, cmdErr, lastRetryID)
		if err != nil {
			return err
		}

		// Preserve this attempt's attachments before any retry re-invocation overwrites them in place.
		if shouldPreserveAttachments() {
			if err := s.preserveAttachments(testResults, originalAttemptID); err != nil {
				return errors.WithStack(err)
			}
		}

		if testResults != nil {
			tests := make([]v1.Test, len(testResults.Tests))
			copy(tests, testResults.Tests)

			otherErrors := make([]v1.OtherError, len(testResults.OtherErrors))
			copy(otherErrors, testResults.OtherErrors)

			derivedFrom := make([]v1.OriginalTestResults, len(testResults.DerivedFrom))
			copy(derivedFrom, testResults.DerivedFrom)

			newlyExecutedTestResults = v1.NewTestResults(testResults.Framework, tests, otherErrors)
			newlyExecutedTestResults.DerivedFrom = derivedFrom
			newlyExecutedTestResults.TimingManifests = testResults.TimingManifests
		}

		// Wait until run configuration was fetched. Ignore any errors.
		if err := eg.Wait(); err != nil {
			s.Log.Warnf("Unable to fetch run configuration from Captain: %s", err)
		}

		// Always move artifacts to IAS after original attempt when intermediate artifacts path is configured
		if testResults != nil && len(testResultsFiles) > 0 {
			ias, err := s.NewIntermediateArtifactStorage(cfg.IntermediateArtifactsPath)
			if err != nil {
				return errors.WithStack(err)
			}

			// Original attempt uses default "original-attempt" retryID
			if err := ias.moveTestResults(testResultsFiles); err != nil {
				return errors.WithStack(err)
			}
			if err := ias.MoveAdditionalArtifacts(cfg.AdditionalArtifactPaths); err != nil {
				return errors.WithStack(err)
			}
		}

		testResults, newlyExecutedTestResults, lastRetryID, err = s.attemptRetries(
			ctx,
			testResults,
			newlyExecutedTestResults,
			cfg,
			apiConfiguration,
			0,
		)
		if err != nil {
			if _, ok := errors.AsRetryError(err); ok || mint.StoppedForSpotInterruption(s.FileSystem, err) {
				return errors.WithStack(err)
			}
			s.Log.Warnf("An issue occurred while retrying your tests: %v", err)
		}
	}

	quarantinedFailedTests := make([]v1.Test, 0)
	unquarantinedFailedTests := make([]v1.Test, 0)
	otherErrorCount := 0

	quarantinedTests, err := s.API.GetQuarantinedTests(ctx, cfg.SuiteID)
	if err != nil {
		// Fallback to quarantined tests from run configuration
		quarantinedTests = make([]backend.Test, len(apiConfiguration.QuarantinedTests))
		for i, qt := range apiConfiguration.QuarantinedTests {
			quarantinedTests[i] = qt.Test
		}
	}

	if testResults != nil {
		otherErrorCount = testResults.Summary.OtherErrors

		for i, test := range testResults.Tests {
			if s.isIdentifiedIn(test, quarantinedTests) && test.Attempt.Status.PotentiallyFlaky() {
				testResults.Tests[i] = test.Quarantine()
				s.Log.Debugf("quarantined %v test: %v", test.Attempt.Status, test)
				quarantinedFailedTests = append(quarantinedFailedTests, test)
			} else if test.Attempt.Status.ImpliesFailure() {
				s.Log.Debugf("did not quarantine %v test: %v", test.Attempt.Status, test)
				unquarantinedFailedTests = append(unquarantinedFailedTests, test)
			}
		}
		testResults.Summary = v1.NewSummary(testResults.Tests, testResults.OtherErrors)
		if testResults.Meta == nil {
			testResults.Meta = map[string]any{}
		}
		testResults.Meta["captain_suite_id"] = cfg.SuiteID
		testResults.Meta["last_retry_id"] = lastRetryID
	}

	if newlyExecutedTestResults != nil {
		for i, test := range newlyExecutedTestResults.Tests {
			if s.isIdentifiedIn(test, quarantinedTests) && test.Attempt.Status.PotentiallyFlaky() {
				newlyExecutedTestResults.Tests[i] = test.Quarantine()
			}
		}
		newlyExecutedTestResults.Summary = v1.NewSummary(newlyExecutedTestResults.Tests, newlyExecutedTestResults.OtherErrors)
		if newlyExecutedTestResults.Meta == nil {
			newlyExecutedTestResults.Meta = map[string]any{}
		}
		newlyExecutedTestResults.Meta["captain_suite_id"] = cfg.SuiteID
	}

	if newlyExecutedTestResults != nil {
		otelSpanAttributes := rwxOtelSpanAttributes(
			*newlyExecutedTestResults,
			cfg.SuiteID,
		)
		if writeErr := mint.WriteOtelSpanAttributesJSON(s.FileSystem, s.Log, otelSpanAttributes); writeErr != nil {
			s.Log.Warnf("Unable to write RWX OTEL span attributes: %s", writeErr.Error())
		}
	}

	var uploadResults []backend.TestResultsUploadResult
	var uploadError error
	var headerPrinted bool

	if cfg.PrintSummary {
		s.printHeader()
		headerPrinted = true
	}

	// We ignore the error here since `UploadTestResults` will already log any errors. Furthermore, any errors here will
	// not affect the exit code.
	if testResults != nil {
		uploadResults, uploadError = s.reportTestResults(ctx, cfg, *testResults, *newlyExecutedTestResults)
	} else {
		s.Log.Debugf("No test results were parsed. Globbed files: %v", testResultsFiles)
	}

	// Display detailed output if necessary
	hasUploadResults := len(uploadResults) > 0
	hasQuarantinedFailedTests := len(quarantinedFailedTests) > 0
	hasDetails := hasUploadResults || hasQuarantinedFailedTests

	if hasDetails && !headerPrinted && !cfg.Quiet {
		s.printHeader()
		headerPrinted = true
	}

	if hasUploadResults && headerPrinted {
		uploadedPaths := make([]string, 0)
		erroredPaths := make([]string, 0)
		for _, uploadResult := range uploadResults {
			if uploadResult.Uploaded {
				uploadedPaths = append(uploadedPaths, uploadResult.OriginalPaths...)
			} else {
				erroredPaths = append(erroredPaths, uploadResult.OriginalPaths...)
			}
		}
		testResultsFilesFound := len(uploadedPaths) + len(erroredPaths)

		s.Log.Infoln(
			fmt.Sprintf(
				"\nFound %v test result %v:",
				testResultsFilesFound,
				pluralize(testResultsFilesFound, "file", "files"),
			),
		)

		for _, uploadedPath := range uploadedPaths {
			s.Log.Infoln(fmt.Sprintf("- Updated Captain with results from %v", uploadedPath))
		}
		for _, erroredPath := range erroredPaths {
			s.Log.Infoln(fmt.Sprintf("- Unable to update Captain with results from %v", erroredPath))
		}
	}

	// This section is always printed, even when `--quiet` is specified
	if hasQuarantinedFailedTests {
		s.Log.Infoln(
			fmt.Sprintf(
				"\n%v of %v %v under quarantine:",
				len(quarantinedFailedTests),
				len(quarantinedFailedTests)+len(unquarantinedFailedTests),
				pluralize(len(quarantinedFailedTests)+len(unquarantinedFailedTests), "failure", "failures"),
			),
		)

		for _, quarantinedFailedTest := range quarantinedFailedTests {
			s.Log.Infoln(fmt.Sprintf("- %v", quarantinedFailedTest.Name))
		}
	}

	if hasDetails && hasQuarantinedFailedTests && len(unquarantinedFailedTests) > 0 {
		s.Log.Infoln(
			fmt.Sprintf(
				"\n%v remaining actionable %v",
				len(unquarantinedFailedTests),
				pluralize(len(unquarantinedFailedTests), "failure", "failures"),
			),
		)

		for _, unquarantinedFailedTests := range unquarantinedFailedTests {
			s.Log.Infoln(fmt.Sprintf("- %v", unquarantinedFailedTests.Name))
		}
	}

	if hasDetails && hasQuarantinedFailedTests && otherErrorCount > 0 {
		s.Log.Infoln(
			fmt.Sprintf(
				"\n%v other %v occurred",
				otherErrorCount,
				pluralize(otherErrorCount, "failure", "failures"),
			),
		)
	}

	// Return the original exit code if there was a non-test error
	if runErr != nil && otherErrorCount > 0 {
		err = errors.WithStack(runErr)
	}

	// Return the original exit code if we didn't detect any failures
	// (perhaps an error in parsing, failure of the framework to output an artifact, or coverage requirement)
	if runErr != nil && len(quarantinedFailedTests)+len(unquarantinedFailedTests) == 0 && startingRetryID == lastRetryID {
		err = errors.WithStack(runErr)
	}

	// Return the original exit code if we didn't quarantine all of the failures we saw
	if runErr != nil && len(unquarantinedFailedTests) > 0 {
		err = errors.WithStack(runErr)
	}

	if uploadError != nil && cfg.FailOnUploadError {
		err = uploadError
	}

	if err != nil {
		// Fetch a fresh copy of apiConfiguration to see if the suite has been quarantined while it was running
		updatedConfiguration, getRunErr := s.API.GetRunConfiguration(ctx, cfg.SuiteID)
		if getRunErr != nil {
			s.Log.Warnf("Failed to get the updated run configuration, will fall back to the original: %v", getRunErr)
		} else {
			apiConfiguration = updatedConfiguration
		}

		if apiConfiguration.IsSuiteQuarantined {
			s.Log.Error(err)
			s.Log.Infoln("Exiting with exit code 0 because the test suite is quarantined")

			return nil
		}
		return err
	}

	return nil
}

func (s Service) attemptRetries(
	ctx context.Context,
	originalTestResults *v1.TestResults,
	newlyExecutedTestResults *v1.TestResults,
	cfg RunConfig,
	apiConfiguration backend.RunConfiguration,
	startingRetryID int,
) (*v1.TestResults, *v1.TestResults, int, error) {
	nonFlakyRetries := cfg.Retries
	flakyRetries := cfg.FlakyRetries
	quarantinedTestRetries := cfg.QuarantinedTestRetries

	if nonFlakyRetries <= 0 && flakyRetries <= 0 {
		return originalTestResults, newlyExecutedTestResults, startingRetryID, nil
	}

	ias, err := s.NewIntermediateArtifactStorage(cfg.IntermediateArtifactsPath)
	if err != nil {
		return originalTestResults, newlyExecutedTestResults, startingRetryID, errors.WithStack(err)
	}

	if cfg.IntermediateArtifactsPath == "" {
		defer func() {
			if err := ias.delete(); err != nil {
				s.Log.Warnf("Unable to clean up temporary files: %s", err.Error())
			}
		}()
	}

	// if retries is set and flaky-retries is not, set flaky-retries to retries
	// this way, we can isolate the logic for flaky and non-flaky instead of special casing everywhere
	// note: it's important we don't do this the other way around; retries implies flaky-retries, flaky-retries
	// does not imply retries
	if nonFlakyRetries > 0 && flakyRetries < 0 {
		flakyRetries = nonFlakyRetries
	}

	if originalTestResults == nil {
		return originalTestResults, newlyExecutedTestResults,
			startingRetryID, errors.NewInternalError("No test results detected")
	}

	compiledRetryTemplate, err := templating.CompileTemplate(cfg.RetryCommandTemplate)
	if err != nil {
		return originalTestResults, newlyExecutedTestResults, startingRetryID, errors.WithStack(err)
	}

	framework := originalTestResults.Framework
	var substitution targetedretries.Substitution = targetedretries.JSONSubstitution{FileSystem: s.FileSystem}
	if err := substitution.ValidateTemplate(compiledRetryTemplate); err != nil {
		frameworkSubstitution, ok := cfg.SubstitutionsByFramework[framework]
		if !ok {
			return originalTestResults, newlyExecutedTestResults,
				startingRetryID, errors.NewInternalError("Unable to retry %q", framework)
		}

		if err := frameworkSubstitution.ValidateTemplate(compiledRetryTemplate); err != nil {
			return originalTestResults, newlyExecutedTestResults, startingRetryID, errors.WithStack(err)
		}

		substitution = frameworkSubstitution
	}

	maxTestsToRetryCount, err := cfg.MaxTestsToRetryCount()
	if err != nil {
		return originalTestResults, newlyExecutedTestResults, startingRetryID, errors.WithStack(err)
	}

	maxTestsToRetryPercentage, err := cfg.MaxTestsToRetryPercentage()
	if err != nil {
		return originalTestResults, newlyExecutedTestResults, startingRetryID, errors.WithStack(err)
	}

	maxRetries := nonFlakyRetries
	if quarantinedTestRetries > maxRetries {
		maxRetries = quarantinedTestRetries
	}
	if flakyRetries > maxRetries {
		maxRetries = flakyRetries
	}
	formattedRetryTotal := fmt.Sprintf(" of %v", maxRetries)
	if flakyRetries > 0 && nonFlakyRetries > 0 && nonFlakyRetries != flakyRetries &&
		quarantinedTestRetries > 0 && quarantinedTestRetries != flakyRetries {
		formattedRetryTotal = ""
	}

	flattenedTestResults := originalTestResults
	flattenedNewlyExecutedTestResults := newlyExecutedTestResults

	retryID := startingRetryID

	for retries := 0; retries < maxRetries; retries++ {
		remainingFlakyFailures := make([]v1.Test, 0)
		remainingNonFlakyFailures := make([]v1.Test, 0)
		remainingQuarantinedTestFailures := make([]v1.Test, 0)

		for _, test := range flattenedTestResults.Tests {
			if !test.Attempt.Status.ImpliesFailure() {
				continue
			}

			if s.isIdentifiedIn(test, apiConfiguration.FlakyTests) {
				remainingFlakyFailures = append(remainingFlakyFailures, test)
			} else {
				remainingNonFlakyFailures = append(remainingNonFlakyFailures, test)
			}
		}

		nonFlakyAttemptsExhausted := retries >= nonFlakyRetries
		flakyAttemptsExhausted := retries >= flakyRetries
		quarantinedTestAttemptsExhausted := retries >= quarantinedTestRetries

		testsRemaining := 0
		if !nonFlakyAttemptsExhausted {
			testsRemaining += len(remainingNonFlakyFailures)
		}
		if !flakyAttemptsExhausted {
			testsRemaining += len(remainingFlakyFailures)
		}
		if !quarantinedTestAttemptsExhausted {
			testsRemaining += len(remainingQuarantinedTestFailures)
		}

		// bail early if there are too many failed tests
		if maxTestsToRetryCount != nil && testsRemaining > *maxTestsToRetryCount {
			break
		}

		// bail early if there are too many failed tests
		testCount := float64(flattenedTestResults.Summary.Tests)
		if maxTestsToRetryPercentage != nil &&
			float64(testsRemaining) > testCount**maxTestsToRetryPercentage/100 {
			break
		}

		// nothing left to retry
		if testsRemaining == 0 {
			break
		}

		// all attempts exhausted
		if nonFlakyAttemptsExhausted && flakyAttemptsExhausted {
			break
		}

		// fail fast if we know we can't pass the build
		if cfg.FailRetriesFast && ((nonFlakyAttemptsExhausted && len(remainingNonFlakyFailures) > 0) ||
			(flakyAttemptsExhausted && len(remainingFlakyFailures) > 0)) {
			break
		}

		filter := s.CreateRetryFilter(apiConfiguration, remainingFlakyFailures, retries, flakyRetries,
			nonFlakyRetries, quarantinedTestRetries)

		retryID++
		ias.SetRetryID(retryID)

		allNewTestResults := make([]v1.TestResults, 0)
		allSubstitutions, err := substitution.SubstitutionsFor(compiledRetryTemplate, *flattenedTestResults, filter)
		if err != nil {
			return flattenedTestResults, flattenedNewlyExecutedTestResults, retryID, errors.Wrap(
				err,
				"Unable construct retry substitutions",
			)
		}

		for i, substitutions := range allSubstitutions {
			command := compiledRetryTemplate.Substitute(substitutions)
			args, err := shellwords.Parse(command)
			if err != nil {
				return flattenedTestResults, flattenedNewlyExecutedTestResults, retryID, errors.Wrapf(
					err,
					"Unable to parse %q into shell arguments",
					command,
				)
			}

			ias.SetCommandID(i + 1)
			env := []string{
				fmt.Sprintf("CAPTAIN_RETRY_ATTEMPT_NUMBER=%v", retries+1),
				fmt.Sprintf("CAPTAIN_RETRY_INVOCATION_NUMBER=%v", i+1),
				fmt.Sprintf("CAPTAIN_RETRY_COMMAND_ID=%v-%v", retries+1, i+1),
			}

			s.Log.Infoln()
			s.Log.Infoln(strings.Repeat("-", 80))
			if len(allSubstitutions) == 1 {
				s.Log.Infoln(fmt.Sprintf("- Retry %v%v", retries+1, formattedRetryTotal))
			} else {
				s.Log.Infoln(fmt.Sprintf(
					"- Retry %v%v, command %v of %v",
					retries+1,
					formattedRetryTotal,
					i+1,
					len(allSubstitutions),
				))
			}
			for keyword, value := range substitutions {
				s.Log.Infoln(fmt.Sprintf("-   %v: %v", keyword, value))
			}
			s.Log.Infoln(strings.Repeat("-", 80))
			s.Log.Infoln()

			stdout := os.Stdout
			if cfg.Quiet {
				stdout, err = os.OpenFile(os.DevNull, os.O_APPEND|os.O_WRONLY, 0o666)
				if err != nil {
					s.Log.Warnf("Could not open %s for writing", os.DevNull)
				}
			}

			for _, preRetryCommand := range cfg.PreRetryCommands {
				preRetryArgs, err := shellwords.Parse(preRetryCommand)
				if err != nil {
					return flattenedTestResults, flattenedNewlyExecutedTestResults, retryID, errors.Wrapf(
						err,
						"Unable to parse %q into shell arguments",
						preRetryCommand,
					)
				}

				if _, err := s.runCommand(ctx, preRetryArgs, stdout, env); err != nil {
					return flattenedTestResults, flattenedNewlyExecutedTestResults, retryID, errors.Wrapf(
						err,
						"Error while executing %q",
						preRetryCommand,
					)
				}
			}

			_, cmdErr := s.runCommand(ctx, args, stdout, env)
			if mint.StoppedForSpotInterruption(s.FileSystem, cmdErr) {
				s.Log.Infoln("The retry stopped for a spot interruption; exiting so that RWX can retry the test suite")
				return flattenedTestResults, flattenedNewlyExecutedTestResults, retryID, errors.WithStack(cmdErr)
			}

			for _, postRetryCommand := range cfg.PostRetryCommands {
				postRetryArgs, err := shellwords.Parse(postRetryCommand)
				if err != nil {
					return flattenedTestResults, flattenedNewlyExecutedTestResults, retryID, errors.Wrapf(
						err,
						"Unable to parse %q into shell arguments",
						postRetryCommand,
					)
				}

				if _, err := s.runCommand(ctx, postRetryArgs, stdout, env); err != nil {
					return flattenedTestResults, flattenedNewlyExecutedTestResults, retryID, errors.Wrapf(
						err,
						"Error while executing %q",
						postRetryCommand,
					)
				}
			}

			// +1 because it's 1-indexed
			newTestResults, newTestResultsFiles, _, err := s.handleCommandOutcome(cfg, cmdErr, retryID)
			if err != nil {
				return flattenedTestResults, flattenedNewlyExecutedTestResults, retryID, err
			}

			// Preserve this invocation's attachments before the next invocation overwrites them in place.
			if shouldPreserveAttachments() {
				if err := s.preserveAttachments(newTestResults, ias.attemptScope()); err != nil {
					return flattenedTestResults, flattenedNewlyExecutedTestResults, retryID, errors.WithStack(err)
				}
			}

			if newTestResults != nil {
				allNewTestResults = append(allNewTestResults, *newTestResults)
			}
			if err := ias.moveTestResults(newTestResultsFiles); err != nil {
				return flattenedTestResults, flattenedNewlyExecutedTestResults, retryID, errors.WithStack(err)
			}
			if err := ias.MoveAdditionalArtifacts(cfg.AdditionalArtifactPaths); err != nil {
				return flattenedTestResults, flattenedNewlyExecutedTestResults, retryID, errors.WithStack(err)
			}
		}
		if jsonSubstitution, ok := substitution.(targetedretries.JSONSubstitution); ok {
			if err := jsonSubstitution.CleanUp(allSubstitutions); err != nil {
				s.Log.Warn(err)
			}
		}

		// A loose match is not enough: the merge below refuses to flatten a retried result that could
		// belong to more than one original, and those originals stay failed.
		flattenedInto := make(map[int]struct{}, len(flattenedTestResults.Tests))
		originalTestIndex := v1.NewTestIndex(flattenedTestResults.Tests, flattenedTestResults.Framework)
		for _, retriedResult := range allNewTestResults {
			sharedIdentityMatches := originalTestIndex.MatchSharedIdentities(
				flattenedTestResults.Tests,
				retriedResult.Tests,
			)
			for retriedIndex, retriedTest := range retriedResult.Tests {
				i, sharesIdentity := sharedIdentityMatches[retriedIndex]
				if !sharesIdentity {
					i = originalTestIndex.IndexOfTestToFlattenInto(flattenedTestResults.Tests, retriedTest)
				}
				if i >= 0 {
					flattenedInto[i] = struct{}{}
				}
			}
		}

		for i, originalTest := range flattenedTestResults.Tests {
			if !filter(originalTest) {
				continue
			}
			if _, ok := flattenedInto[i]; ok {
				continue
			}

			missingTestResult := fmt.Sprintf(
				"The retry command of suite %q appears to be misconfigured. "+
					"Captain could not identify the original (failed) test in the output of the retry command.\n"+
					"  Original test: %s%s",
				cfg.SuiteID,
				originalTest.IdentityForMatching(),
				describeNearestRetriedTests(originalTest, allNewTestResults),
			)
			if cfg.FailOnMisconfiguredRetry {
				return flattenedTestResults, flattenedNewlyExecutedTestResults,
					retryID, errors.NewRetryError("%s", missingTestResult)
			}
			s.Log.Warn(missingTestResult)
		}

		mergedTestResults := v1.Merge([]v1.TestResults{*flattenedTestResults}, allNewTestResults)
		flattenedTestResults = &mergedTestResults

		mergedNewlyExecutedTestResults := v1.Merge([]v1.TestResults{*flattenedNewlyExecutedTestResults}, allNewTestResults)
		flattenedNewlyExecutedTestResults = &mergedNewlyExecutedTestResults
	}

	s.Log.Debugf("Retries complete, summary: %v\n", flattenedTestResults.Summary)
	return flattenedTestResults, flattenedNewlyExecutedTestResults, retryID, nil
}

func (s Service) CreateRetryFilter(
	apiConfiguration backend.RunConfiguration,
	remainingFlakyFailures []v1.Test,
	retries int,
	flakyRetries int,
	nonFlakyRetries int,
	quarantinedTestRetries int,
) func(test v1.Test) bool {
	return func(test v1.Test) bool {
		if !test.Attempt.Status.ImpliesFailure() {
			return false
		}

		quarantinedTests := make([]backend.Test, len(apiConfiguration.QuarantinedTests))
		for i, qt := range apiConfiguration.QuarantinedTests {
			quarantinedTests[i] = qt.Test
		}
		testIsQuarantined := s.isIdentifiedIn(test, quarantinedTests)

		// Handle quarantined test retry logic
		if testIsQuarantined {
			if quarantinedTestRetries == 0 {
				s.Log.Debugf("Skipping %v; test is quarantined and quarantined test retries is 0\n", test)
				return false
			}
			if quarantinedTestRetries > 0 && retries >= quarantinedTestRetries {
				s.Log.Debugf("Skipping %v; quarantined test attempts exhausted\n", test)
				return false
			}
		}

		// remainingFlakyFailures comes from the test results this filter runs against, so a flaky
		// failure is in it as itself.
		testIdentity := test.IdentityForMatching()
		testIsFlaky := false
		for _, remainingFlakyFailure := range remainingFlakyFailures {
			if remainingFlakyFailure.IdentityForMatching() == testIdentity {
				testIsFlaky = true
				break
			}
		}

		if retries >= flakyRetries && testIsFlaky {
			s.Log.Debugf("Skipping %v; flaky attempts exhausted\n", test)
			return false
		}

		if retries >= nonFlakyRetries && !testIsFlaky {
			s.Log.Debugf("Skipping %v; non-flaky attempts exhausted\n", test)
			return false
		}

		return true
	}
}

const maxNearestRetriedTests = 3

func describeNearestRetriedTests(originalTest v1.Test, allNewTestResults []v1.TestResults) string {
	originalIdentity := originalTest.IdentityForMatching()
	sameFileDiffs := make([][]string, 0)
	sameNameDiffs := make([][]string, 0)
	identical := 0

	for _, retriedResult := range allNewTestResults {
		for _, retriedTest := range retriedResult.Tests {
			// A test that differs by nothing was claimed by another original with the same identity, so
			// describing how it differs would describe nothing at all.
			if retriedTest.IdentityForMatching() == originalIdentity {
				identical++
				continue
			}

			switch {
			case originalTest.Location != nil && retriedTest.Location != nil &&
				retriedTest.Location.File == originalTest.Location.File:
				sameFileDiffs = append(sameFileDiffs, originalTest.DiffIdentityForMatching(retriedTest))
			case retriedTest.Name == originalTest.Name:
				sameNameDiffs = append(sameNameDiffs, originalTest.DiffIdentityForMatching(retriedTest))
			}
		}
	}

	if identical > 0 {
		return fmt.Sprintf(
			"\n  %d retried test(s) share this test's exact identity, so Captain could not tell which "+
				"result belongs to it.",
			identical,
		)
	}

	// A retry command is most likely to mangle a test's name, so tests that share only the original's
	// name are the last resort.
	diffs, sharedComponent := sameFileDiffs, "file"
	if len(diffs) == 0 {
		diffs, sharedComponent = sameNameDiffs, "name"
	}
	if len(diffs) == 0 {
		return "\n  No test in the output of the retry command shares this test's file or name."
	}

	sort.SliceStable(diffs, func(i int, j int) bool { return len(diffs[i]) < len(diffs[j]) })

	shown := len(diffs)
	if shown > maxNearestRetriedTests {
		shown = maxNearestRetriedTests
	}

	description := ""
	for _, diff := range diffs[:shown] {
		description += fmt.Sprintf("\n  Retried test differs by: %s", strings.Join(diff, ", "))
	}
	if shown < len(diffs) {
		description += fmt.Sprintf(
			"\n  (%d of %d tests with the same %s in the retry output, least different first)",
			shown,
			len(diffs),
			sharedComponent,
		)
	}

	return description
}

func (s Service) handleCommandOutcome(
	cfg RunConfig,
	cmdErr error,
	retryID int,
) (*v1.TestResults, []string, error, error) {
	var runErr error
	ok := true
	if cmdErr != nil {
		runErr, ok = errors.AsExecutionError(cmdErr)
	}
	if !ok {
		return nil, nil, errors.WithStack(runErr), errors.WithStack(cmdErr)
	}

	// Return early if no testResultsFiles were defined over the CLI. If there was an error
	// during execution, the exit Code is being passed along.
	if cfg.TestResultsFileGlob == "" {
		s.Log.Debug("No testResultsFile path provided, quitting")
		return nil, nil, errors.WithStack(runErr), errors.WithStack(runErr)
	}

	testResultsFiles, err := s.FileSystem.Glob(cfg.TestResultsFileGlob)
	if err != nil {
		return nil,
			testResultsFiles,
			errors.WithStack(runErr),
			errors.NewSystemError("unable to expand filepath glob: %s", err)
	}

	// retryID + 1 because the group numbers are 1-indexed
	testResults, err := s.parse(testResultsFiles, retryID+1)
	if err != nil {
		return nil,
			testResultsFiles,
			errors.WithStack(runErr),
			errors.WithStack(err)
	}

	return testResults, testResultsFiles, errors.WithStack(runErr), nil
}

func (s Service) runCommand(
	ctx context.Context,
	args []string,
	stdout io.Writer,
	env []string,
) (context.Context, error) {
	cmd, err := s.TaskRunner.NewCommand(ctx, exec.CommandConfig{
		Name:   args[0],
		Args:   args[1:],
		Env:    env,
		Stdout: stdout,
		Stderr: os.Stderr,
	})
	if err != nil {
		return ctx, errors.NewSystemError("unable to spawn sub-process: %s", err)
	}

	s.Log.Debugf("Executing %q", strings.Join(args, " "))
	if err := cmd.Start(); err != nil {
		return ctx, errors.NewSystemError("unable to execute sub-command: %s", err)
	}
	defer s.Log.Debugf("Finished executing %q", strings.Join(args, " "))

	if err := cmd.Wait(); err != nil {
		if code, e := s.TaskRunner.GetExitStatusFromError(err); e == nil {
			return ctx, errors.NewExecutionError(code, "test suite exited with non-zero exit code")
		}

		return ctx, errors.NewSystemError("Error during program execution: %s", err)
	}

	return ctx, nil
}

func (s Service) isIdentifiedIn(test v1.Test, identifiedTests []backend.Test) bool {
	for _, identifiedTest := range identifiedTests {
		compositeIdentifier, err := test.Identify(v1.TestIdentityRecipe{
			Components: identifiedTest.IdentityComponents,
			Strict:     identifiedTest.StrictIdentity,
		},
		)
		if err != nil {
			s.Log.Debugf("%v does not identify %v because %v", identifiedTest, test, err.Error())
			continue
		}

		if compositeIdentifier != identifiedTest.CompositeIdentifier {
			s.Log.Debugf(
				"%v does not identify %v because they have different composite identifiers (%v != %v)",
				identifiedTest,
				test,
				identifiedTest.CompositeIdentifier,
				compositeIdentifier,
			)
			continue
		}

		s.Log.Debugf(
			"%v identifies %v because they share the same composite identifier (%v)",
			identifiedTest,
			test,
			compositeIdentifier,
		)
		return true
	}

	return false
}

func (s Service) reportTestResults(
	ctx context.Context,
	cfg RunConfig,
	testResults v1.TestResults,
	newlyExecutedTestResults v1.TestResults,
) ([]backend.TestResultsUploadResult, error) {
	if cfg.WriteRetryFailedTestsAction {
		hasFailedTests := false
		for _, test := range testResults.Tests {
			if test.Attempt.Status.ImpliesFailure() {
				hasFailedTests = true
				break
			}
		}

		if hasFailedTests {
			if cfg.RetryCommandTemplate == "" {
				if !cfg.RetriesDisabled {
					err := mint.WriteConfigureRetryCommandTip(s.FileSystem)
					if err != nil {
						return nil, errors.Wrap(err, "unable to write configure-captain-retry-command tip")
					}
				}
			} else {
				err := mint.WriteRetryFailedTestsAction(s.FileSystem, testResults, cfg.IntermediateArtifactsPath)
				if err != nil {
					return nil, errors.Wrap(err, "unable to write Mint retry failed tests action")
				}
			}
		}
	}

	reportingConfiguration := reporting.Configuration{
		SuiteID:              cfg.SuiteID,
		RetryCommandTemplate: cfg.RetryCommandTemplate,
	}

	if remoteClient, ok := s.API.(remote.Client); ok {
		reportingConfiguration.CloudEnabled = true
		reportingConfiguration.CloudHost = remoteClient.Host
		reportingConfiguration.CloudOrganizationSlug = cfg.CloudOrganizationSlug
		reportingConfiguration.Provider = remoteClient.Provider
	}

	if _, ok := s.API.(local.Client); ok {
		reportingConfiguration.CloudEnabled = false
		reportingConfiguration.CloudHost = ""
		reportingConfiguration.CloudOrganizationSlug = ""
		reportingConfiguration.Provider = providers.Provider{}
	}

	for outputPath, writeReport := range cfg.Reporters {
		file, err := s.FileSystem.Create(outputPath)
		if err == nil {
			err = writeReport(file, testResults, reportingConfiguration)
		}
		if err != nil {
			s.Log.Warnf("Unable to write report to %s: %s", outputPath, err.Error())
		}
	}

	if cfg.PrintSummary {
		fmt.Fprintf(os.Stdout, "\n")
		if err := reporting.WriteTextSummary(os.Stdout, newlyExecutedTestResults, reportingConfiguration); err != nil {
			s.Log.Warnf("Unable to write text summary to stdout: %s", err.Error())
		} else {
			// Append an empty line to make output more readable
			fmt.Fprintf(os.Stdout, "\n")
		}
	}

	mintLinksPath := os.Getenv("RWX_LINKS")
	if reportingConfiguration.CloudEnabled &&
		reportingConfiguration.Provider.ProviderName == "mint" &&
		mintLinksPath != "" {
		backlinkPath := filepath.Join(mintLinksPath, "View Captain results")
		backlinkURL := fmt.Sprintf(
			"https://%v/captain/%v/test_suite_summaries/%v/%v/%v",
			reportingConfiguration.CloudHost,
			reportingConfiguration.CloudOrganizationSlug,
			reportingConfiguration.SuiteID,
			reportingConfiguration.Provider.BranchName,
			reportingConfiguration.Provider.CommitSha,
		)
		//nolint:gosec // path from trusted env var
		if err := os.WriteFile(backlinkPath, []byte(backlinkURL), 0o600); err != nil {
			s.Log.Warnf("Could not populate backlink in Mint")
		}
	}

	if _, ok := s.API.(local.Client); ok && !cfg.UpdateStoredResults {
		return nil, nil
	}

	if _, ok := s.API.(remote.Client); ok && !cfg.UploadResults {
		return nil, nil
	}

	result, err := s.API.UpdateTestResults(ctx, cfg.SuiteID, newlyExecutedTestResults)
	if err != nil {
		return nil, errors.Wrap(err, "unable to update test results")
	}

	return result, nil
}

func (s Service) printHeader() {
	s.Log.Infoln(strings.Repeat("-", 80))
	s.Log.Infoln(fmt.Sprintf("%v Captain %v", strings.Repeat("-", 40-4-1), strings.Repeat("-", 40-3-1)))
	s.Log.Infoln(strings.Repeat("-", 80))
}

func pluralize(count int, singular string, plural string) string {
	if count == 1 {
		return singular
	}

	return plural
}

func rwxOtelSpanAttributes(
	testResults v1.TestResults,
	suiteID string,
) map[string]any {
	quarantinedFailures := 0
	actionableFailures := 0
	for _, test := range testResults.Tests {
		if test.Attempt.Status.Kind == v1.TestStatusQuarantined {
			quarantinedFailures++
		} else if test.Attempt.Status.ImpliesFailure() {
			actionableFailures++
		}
	}

	return map[string]any{
		"rwx.tests.suite-id":             suiteID,
		"rwx.tests.summary.status":       string(testResults.Summary.Status),
		"rwx.tests.summary.tests":        testResults.Summary.Tests,
		"rwx.tests.summary.flaky":        testResults.Summary.Flaky,
		"rwx.tests.summary.other-errors": testResults.Summary.OtherErrors,
		"rwx.tests.summary.retries":      testResults.Summary.Retries,
		"rwx.tests.summary.canceled":     testResults.Summary.Canceled,
		"rwx.tests.summary.failed":       testResults.Summary.Failed,
		"rwx.tests.summary.pended":       testResults.Summary.Pended,
		"rwx.tests.summary.quarantined":  testResults.Summary.Quarantined,
		"rwx.tests.summary.skipped":      testResults.Summary.Skipped,
		"rwx.tests.summary.successful":   testResults.Summary.Successful,
		"rwx.tests.summary.timed-out":    testResults.Summary.TimedOut,
		"rwx.tests.summary.todo":         testResults.Summary.Todo,
		"rwx.tests.failures.quarantined": quarantinedFailures,
		"rwx.tests.failures.actionable":  actionableFailures,
	}
}
