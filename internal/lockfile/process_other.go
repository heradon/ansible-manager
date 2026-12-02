//go:build !linux && !darwin && !freebsd

package lockfile

// processAlive is conservative on platforms without a portable signal 0.
func processAlive(pid int) bool { return pid > 0 }
