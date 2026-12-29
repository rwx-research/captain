package targetedretries

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/rwx-research/captain-cli/internal/errors"
	"github.com/rwx-research/captain-cli/internal/templating"
	v1 "github.com/rwx-research/captain-cli/internal/testingschema/v1"
)

type DotNetxUnitSubstitution struct{}

func (s DotNetxUnitSubstitution) Example() string {
	return "dotnet test --filter '{{ filter }}'"
}

func (s DotNetxUnitSubstitution) ValidateTemplate(compiledTemplate templating.CompiledTemplate) error {
	keywords := compiledTemplate.Keywords()

	if len(keywords) == 0 {
		return errors.NewInputError("Retrying xUnit requires a template with the 'filter' keyword; no keywords were found")
	}

	if len(keywords) > 1 {
		return errors.NewInputError(
			"Retrying xUnit requires a template with only the 'filter' keyword; these were found: %v",
			strings.Join(keywords, ", "),
		)
	}

	if keywords[0] != "filter" {
		return errors.NewInputError(
			"Retrying xUnit requires a template with only the 'filter' keyword; '%v' was found instead",
			keywords[0],
		)
	}

	return nil
}

// https://github.com/microsoft/vstest/blob/main/docs/filter.md
var testFilterSpecialCharacters = regexp.MustCompile(`[()\\&|=!~]`)

func escapeTestFilterCharacter(value string) string {
	return fmt.Sprintf(`\%v`, value)
}

func escapeTestFilterValue(value string) string {
	return testFilterSpecialCharacters.ReplaceAllStringFunc(value, escapeTestFilterCharacter)
}

// `dotnet test` drops or decodes these before VSTest reads the filter.
var charactersAlteredByDotnetTest = regexp.MustCompile(`[";%]`)

func displayNameFilter(displayName string) (string, bool) {
	parts := make([]string, 0)
	for _, part := range charactersAlteredByDotnetTest.Split(displayName, -1) {
		if part = strings.TrimSpace(part); part != "" {
			parts = append(parts, escapeTestFilterValue(part))
		}
	}

	if len(parts) == 0 {
		return "", false
	}

	if parts[0] == escapeTestFilterValue(displayName) {
		return fmt.Sprintf("DisplayName=%v", parts[0]), true
	}

	return fmt.Sprintf("(DisplayName~%v)", strings.Join(parts, " & DisplayName~")), true
}

func xUnitTestFilter(displayName, testType, method string) string {
	// XunitXml.TestLogger appends theory arguments to the method, so it is not always the real method name.
	// https://github.com/spekt/testlogger/blob/master/src/TestLogger/VSTest/Extensions/XunitTestAdapter.cs
	if strings.Contains(method, "(") {
		if filter, ok := displayNameFilter(displayName); ok {
			return filter
		}
	}

	return fmt.Sprintf("FullyQualifiedName=%v", escapeTestFilterValue(fmt.Sprintf("%v.%v", testType, method)))
}

func (s DotNetxUnitSubstitution) SubstitutionsFor(
	_ templating.CompiledTemplate,
	testResults v1.TestResults,
	filter func(v1.Test) bool,
) ([]map[string]string, error) {
	testsSeen := map[string]struct{}{}
	tests := make([]string, 0)

	for _, test := range testResults.Tests {
		if !filter(test) {
			continue
		}

		testType, ok := test.Attempt.Meta["type"].(string)
		if !ok {
			return nil, errors.NewInternalError("Expected 'type' in meta to be string, got %T", test.Attempt.Meta["type"])
		}

		testMethod, ok := test.Attempt.Meta["method"].(string)
		if !ok {
			return nil, errors.NewInternalError("Expected 'method' in meta to be string, got %T", test.Attempt.Meta["method"])
		}

		formattedTest := templating.ShellEscape(xUnitTestFilter(test.Name, testType, testMethod))
		if _, ok := testsSeen[formattedTest]; ok {
			continue
		}

		tests = append(tests, formattedTest)
		testsSeen[formattedTest] = struct{}{}
	}

	if len(tests) > 0 {
		return []map[string]string{{"filter": strings.Join(tests, " | ")}}, nil
	}

	return []map[string]string{}, nil
}
