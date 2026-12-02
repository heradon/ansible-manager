// Package version contains build-time version information.
package version

// Version is set at build time with -ldflags "-X ansible-manager/internal/version.Version=...".
var Version = "0.1.0-dev"

// Commit is set at build time.
var Commit = "unknown"

// Built is set at build time.
var Built = "unknown"
