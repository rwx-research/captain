package parsing_test

import (
	"strings"

	"github.com/rwx-research/captain-cli/internal/parsing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("JavaScriptBunParser", func() {
	DescribeTable("orders the lineage from the outermost describe to the test",
		func(className string, expected []string) {
			testResults, err := parsing.JavaScriptBunParser{}.Parse(strings.NewReader(
				`<testsuites><testsuite><testcase name="adds" classname="` + className + `" /></testsuite></testsuites>`,
			))
			Expect(err).ToNot(HaveOccurred())
			Expect(testResults.Tests).To(HaveLen(1))
			Expect(testResults.Tests[0].Lineage).To(Equal(expected))
		},
		Entry("without a describe", "", []string{"adds"}),
		Entry("nested", "inner &gt; outer", []string{"outer", "inner", "adds"}),
		Entry("nested, before Bun 1.3", "inner &amp;gt; outer", []string{"outer", "inner", "adds"}),
	)
})
