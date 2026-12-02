//go:build !linux

package executor

import (
	"os"
	"os/exec"
	"time"
)

func setProcessGroup(cmd *exec.Cmd) {}

func terminateProcessGroup(pid int, grace time.Duration) {
	if pid <= 1 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

func processLooksLikeJob(pid int, jobID string) bool { return false }
