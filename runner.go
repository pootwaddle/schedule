package main

import (
	"os/exec"

	"github.com/pootwaddle/slogger"
)

// maxOutputLog caps how much of a failed .bat's output log_output records.
const maxOutputLog = 4000

// runBat is every job's body: run the .bat under CMD and log a failure. The
// exit code of most .bats means little (jobcheck checks outcomes instead),
// but a non-zero one is still worth a line in the log.
func runBat(name, path string, logOutput bool) {
	slogger.With("job", name).Info("Running job")
	cmd := exec.Command("CMD", "/C", path)
	if !logOutput {
		if err := cmd.Run(); err != nil {
			slogger.With("job", name, "error", err).Error("Job failed")
		}
		return
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		if len(out) > maxOutputLog {
			out = append(out[:maxOutputLog], "\n...(truncated)"...)
		}
		slogger.With("job", name, "error", err, "output", string(out)).Error("Job failed")
	}
}
