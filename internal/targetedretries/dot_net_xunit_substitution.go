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

// XunitXml.TestLogger appends the display name, from its first "(", to the method name.
// https://github.com/spekt/testlogger/blob/master/src/TestLogger/VSTest/Extensions/XunitTestAdapter.cs
func methodWithoutLoggerSuffix(displayName, testType, method string) string {
	defaultMethod, isDefaultName := strings.CutPrefix(displayName, testType+".")
	if isDefaultName && strings.HasPrefix(method, defaultMethod+"(") {
		return defaultMethod
	}

	if i := strings.Index(displayName, "("); i > 0 {
		return strings.TrimSuffix(method, displayName[i:])
	}

	return method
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

		fullyQualifiedName := testFilterSpecialCharacters.ReplaceAllStringFunc(
			fmt.Sprintf("%v.%v", testType, methodWithoutLoggerSuffix(test.Name, testType, testMethod)),
			escapeTestFilterCharacter,
		)
		formattedTest := templating.ShellEscape(fmt.Sprintf("FullyQualifiedName=%v", fullyQualifiedName))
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
