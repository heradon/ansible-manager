//go:build linux

package executor

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// terminateProcessGroup stops the runner process group and every descendant.
// ansible-runner creates ansible-playbook through a pty in a separate process
// group, so killing only the runner's group can orphan the actual playbook.
func terminateProcessGroup(pid int, grace time.Duration) {
	if pid <= 1 {
		return
	}
	targets := collectProcessTree(pid)
	// Be polite first: SIGTERM to the group and each descendant, children last.
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	for i := len(targets) - 1; i >= 0; i-- {
		_ = syscall.Kill(targets[i], syscall.SIGTERM)
	}
	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		alive := false
		for _, p := range targets {
			if processRunning(p) {
				alive = true
				break
			}
		}
		if !alive {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	for _, p := range targets {
		if processRunning(p) {
			_ = syscall.Kill(p, syscall.SIGKILL)
		}
	}
	// Give the kernel a moment to reap and release the process table.
	for i := 0; i < 10; i++ {
		alive := false
		for _, p := range targets {
			if processRunning(p) {
				alive = true
				break
			}
		}
		if !alive {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func collectProcessTree(root int) []int {
	children := map[int][]int{}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return []int{root}
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile("/proc/" + entry.Name() + "/status")
		if err != nil {
			continue
		}
		ppid := -1
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.HasPrefix(line, "PPid:") {
				ppid, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "PPid:")))
				break
			}
		}
		if ppid > 0 {
			children[ppid] = append(children[ppid], pid)
		}
	}
	out := []int{root}
	queue := []int{root}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		for _, child := range children[parent] {
			if child == root {
				continue
			}
			out = append(out, child)
			queue = append(queue, child)
		}
	}
	return out
}

func processRunning(pid int) bool {
	if pid <= 1 {
		return false
	}
	// Zombies are already dead for our purposes.
	if raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) > 2 && (fields[2] == "Z" || fields[2] == "X") {
			return false
		}
	}
	return syscall.Kill(pid, 0) == nil
}

func processLooksLikeJob(pid int, jobID string) bool {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return false
	}
	cmdline := strings.ReplaceAll(string(raw), "\x00", " ")
	return strings.Contains(cmdline, jobID) && (strings.Contains(cmdline, "am_runner.py") || strings.Contains(cmdline, "ansible-runner"))
}
