package cmd

import (
	"fmt"
	"runtime/debug"

	"github.com/spf13/cobra"
)

const (
	defaultVersion = "dev"
	defaultCommit  = "none"
	defaultDate    = "unknown"
)

// Build metadata, injected via -ldflags "-X ..." (see Makefile).
var (
	Version   = defaultVersion
	GitCommit = defaultCommit
	BuildDate = defaultDate
)

type buildMetadata struct {
	Version, Commit, Date string
}

// resolveBuildMetadata fills in the metadata from info when nothing was
// injected at link time. Date then holds the commit time, the only time Go
// records. info may be nil.
func resolveBuildMetadata(embedded buildMetadata, info *debug.BuildInfo) buildMetadata {
	m := embedded
	if info == nil || m != (buildMetadata{defaultVersion, defaultCommit, defaultDate}) {
		return m
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		m.Version = v
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	if rev := settings["vcs.revision"]; rev != "" {
		// The length of `git rev-parse --short`, which the Makefile embeds.
		m.Commit = rev[:min(len(rev), 7)]
		if settings["vcs.modified"] == "true" {
			m.Commit += "-dirty"
		}
	}
	if t := settings["vcs.time"]; t != "" {
		m.Date = t
	}
	return m
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			info, _ := debug.ReadBuildInfo()
			m := resolveBuildMetadata(buildMetadata{Version, GitCommit, BuildDate}, info)
			fmt.Fprintf(cmd.OutOrStdout(), "pvectl version %s (commit %s, built %s)\n", m.Version, m.Commit, m.Date)
		},
	}
}
