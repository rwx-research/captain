package mint

import (
	"os"

	"github.com/rwx-research/captain-cli/internal/errors"
	"github.com/rwx-research/captain-cli/internal/fs"
)

// spotInterruptionExitCode is the exit code with which a test command, such as ABQ, tells RWX that it
// stopped early because the task's spot instance is about to be interrupted.
const spotInterruptionExitCode = 86

// StoppedForSpotInterruption reports whether a command stopped early because RWX gave notice that the
// task's spot instance is about to be interrupted. RWX then retries the task, so the command's exit
// code must reach RWX unchanged, and quickly.
func StoppedForSpotInterruption(fs fs.FileSystem, cmdErr error) bool {
	executionErr, ok := errors.AsExecutionError(cmdErr)
	if !ok || executionErr.Code != spotInterruptionExitCode {
		return false
	}

	// RWX writes this file when it gives notice; without it, 86 is an ordinary failure.
	noticeFile := os.Getenv("RWX_SPOT_INTERRUPTION_FILE")
	if noticeFile == "" {
		return false
	}
	_, err := fs.Stat(noticeFile)
	return err == nil
}
