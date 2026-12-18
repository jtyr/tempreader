// Package version holds the build version set via the linker flags.
package version

// Version is set at build time with
// -ldflags "-X github.com/jtyr/tempreader/v2/internal/version.Version=...".
var Version = "dev"
