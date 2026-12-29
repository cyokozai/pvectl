package cmd

import (
	"runtime/debug"
	"testing"
)

func TestResolveBuildMetadata(t *testing.T) {
	notEmbedded := buildMetadata{Version: "dev", Commit: "none", Date: "unknown"}
	info := func(version string, settings ...string) *debug.BuildInfo {
		bi := &debug.BuildInfo{Main: debug.Module{Version: version}}
		for i := 0; i+1 < len(settings); i += 2 {
			bi.Settings = append(bi.Settings, debug.BuildSetting{Key: settings[i], Value: settings[i+1]})
		}
		return bi
	}
	const (
		revision = "32e4ce9aaaabbbbccccddddeeeeffff000011112"
		vcsTime  = "2026-12-28T01:02:03Z"
		pseudo   = "v0.2.3-0.20261228010203-32e4ce9aaaab"
	)
	withVCS := []string{"vcs.revision", revision, "vcs.time", vcsTime, "vcs.modified", "false"}

	// vcs.time is when the commit was made, so it is never the build date.
	tests := []struct {
		name     string
		embedded buildMetadata
		info     *debug.BuildInfo
		want     buildMetadata
	}{
		{
			name:     "embedded values win over build info",
			embedded: buildMetadata{Version: "v0.3.0", Commit: "abc1234", Date: "2026-12-29T00:00:00Z"},
			info:     info("v0.2.2", withVCS...),
			want:     buildMetadata{Version: "v0.3.0", Commit: "abc1234", Date: "2026-12-29T00:00:00Z"},
		},
		{
			// make build without git still passes -ldflags, so VERSION falls
			// back to "dev" but the build date is set.
			name:     "embedded fallback values are kept as they are",
			embedded: buildMetadata{Version: "dev", Commit: "none", Date: "2026-12-29T00:00:00Z"},
			info:     info("v0.2.2", withVCS...),
			want:     buildMetadata{Version: "dev", Commit: "none", Date: "2026-12-29T00:00:00Z"},
		},
		{
			name:     "go install of a tag has a version and no vcs settings",
			embedded: notEmbedded,
			info:     info("v0.2.2"),
			want:     buildMetadata{Version: "v0.2.2", Commit: "none", Date: "unknown"},
		},
		{
			name:     "devel is not a version",
			embedded: notEmbedded,
			info:     info("(devel)"),
			want:     notEmbedded,
		},
		{
			name:     "empty version",
			embedded: notEmbedded,
			info:     info(""),
			want:     notEmbedded,
		},
		{
			name:     "pseudo-version with vcs settings",
			embedded: notEmbedded,
			info:     info(pseudo, withVCS...),
			want:     buildMetadata{Version: pseudo, Commit: "32e4ce9", Date: "unknown"},
		},
		{
			name:     "vcs settings without a version",
			embedded: notEmbedded,
			info:     info("(devel)", withVCS...),
			want:     buildMetadata{Version: "dev", Commit: "32e4ce9", Date: "unknown"},
		},
		{
			name:     "modified tree marks the commit",
			embedded: notEmbedded,
			info:     info(pseudo+"+dirty", "vcs.revision", revision, "vcs.time", vcsTime, "vcs.modified", "true"),
			want:     buildMetadata{Version: pseudo + "+dirty", Commit: "32e4ce9-dirty", Date: "unknown"},
		},
		{
			name:     "modified without a revision",
			embedded: notEmbedded,
			info:     info("(devel)", "vcs.modified", "true"),
			want:     notEmbedded,
		},
		{
			name:     "no build info",
			embedded: notEmbedded,
			info:     nil,
			want:     notEmbedded,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveBuildMetadata(tt.embedded, tt.info); got != tt.want {
				t.Errorf("resolveBuildMetadata() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
