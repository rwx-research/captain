//go:build frameworks

package integration_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

// Runs the retry command from the Captain docs against the real test framework in $FRAMEWORK.
func TestRetriesOnlyFlakyTests(t *testing.T) {
	g := NewWithT(t)
	framework, runsDir := os.Getenv("FRAMEWORK"), t.TempDir()
	captain, err := filepath.Abs("../captain")
	g.Expect(err).NotTo(HaveOccurred())

	cmd := exec.CommandContext(t.Context(), captain, "run", framework)
	cmd.Dir = filepath.Join("frameworks", framework)
	cmd.Env = append(os.Environ(), "TEST_RUNS_DIR="+runsDir)
	output, runErr := cmd.CombinedOutput()

	runs := map[string]int{}
	entries, err := os.ReadDir(runsDir)
	g.Expect(err).NotTo(HaveOccurred())
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(runsDir, entry.Name()))
		g.Expect(err).NotTo(HaveOccurred())
		runs[entry.Name()] = strings.Count(string(data), "\n")
	}

	g.Expect(runs).To(Equal(map[string]int{
		"flaky-name": 2, "flaky-row": 2, "stable-name": 1, "stable-row": 1,
	}), string(output))
	g.Expect(runErr).NotTo(HaveOccurred(), string(output))
}
