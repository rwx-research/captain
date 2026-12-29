package targetedretries

import (
	"fmt"
	"strings"

	"github.com/rwx-research/captain-cli/internal/errors"
	"github.com/rwx-research/captain-cli/internal/templating"
	v1 "github.com/rwx-research/captain-cli/internal/testingschema/v1"
)

type PHPUnitSubstitution struct{}

func (s PHPUnitSubstitution) Example() string {
	return "vendor/bin/phpunit --filter '{{ filter }}' '{{ file }}'"
}

func (s PHPUnitSubstitution) ValidateTemplate(compiledTemplate templating.CompiledTemplate) error {
	keywords := compiledTemplate.Keywords()

	if len(keywords) == 0 {
		return errors.NewInputError(
			"Retrying Mocha requires a template with the 'filter' and 'file' keywords; no keywords were found",
		)
	}

	if len(keywords) != 2 {
		return errors.NewInputError(
			"Retrying Mocha requires a template with the 'filter' and 'file' keywords; these were found: %v",
			strings.Join(keywords, ", "),
		)
	}

	if (keywords[0] == "filter" && keywords[1] == "file") ||
		(keywords[0] == "file" && keywords[1] == "filter") {
		return nil
	}

	return errors.NewInputError(
		"Retrying Mocha requires a template with the 'filter' and 'file' keywords; '%v' and '%v' were found instead",
		keywords[0],
		keywords[1],
	)
}

func (s PHPUnitSubstitution) SubstitutionsFor(
	_ templating.CompiledTemplate,
	testResults v1.TestResults,
	filter func(v1.Test) bool,
) ([]map[string]string, error) {
	testsSeenByFile := map[string]map[string]struct{}{}

	for _, test := range testResults.Tests {
		if !filter(test) {
			continue
		}

		file := templating.ShellEscape(test.Location.File)
		if _, ok := testsSeenByFile[file]; !ok {
			testsSeenByFile[file] = map[string]struct{}{}
		}

		name := strings.ReplaceAll(templating.RegexpEscape(test.Attempt.Meta["name"].(string)), "/", `\/`)
		testsSeenByFile[file][templating.ShellEscape(fmt.Sprintf("/::%v$/", name))] = struct{}{}
	}

	substitutions := make([]map[string]string, 0)
	for file, testsSeen := range testsSeenByFile {
		for nameFilter := range testsSeen {
			substitutions = append(substitutions, map[string]string{
				"file":   file,
				"filter": nameFilter,
			})
		}
	}

	return substitutions, nil
}
