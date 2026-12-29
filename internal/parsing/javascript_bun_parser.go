package parsing

import (
	"io"
	"regexp"
	"slices"

	v1 "github.com/rwx-research/captain-cli/internal/testingschema/v1"
)

type JavaScriptBunParser struct{}

// Bun before 1.3 escapes the separator twice.
var bunClassNameSeparator = regexp.MustCompile(` (?:>|&gt;) `)

func (p JavaScriptBunParser) Parse(data io.Reader) (*v1.TestResults, error) {
	return JUnitTestsuitesParser{lineageOf: p.lineageOf}.Parse(data)
}

func (p JavaScriptBunParser) lineageOf(testCase JUnitTestCase) []string {
	if testCase.ClassName == "" {
		return []string{testCase.Name}
	}

	innermostFirst := bunClassNameSeparator.Split(testCase.ClassName, -1)
	slices.Reverse(innermostFirst)
	return append(innermostFirst, testCase.Name)
}
