package main

import (
	"runtime/debug"
	"strings"
)

// Set at release time by goreleaser:
//
//	-ldflags "-X main.version=0.1.0 -X main.commit=abc1234 -X main.date=2026-11-29T10:00:00Z"
//
// Without them (go build, go install …@v0.1.0) the values come from the
// build info Go embeds.
var (
	version string
	commit  string
	date    string
)

// versionString is what `guv2parquet --version` prints after "guv2parquet version ".
func versionString() string {
	bi, _ := debug.ReadBuildInfo()
	return formatVersion(version, commit, date, bi)
}

// formatVersion combines the ldflags values with the build info as fallback:
// "0.1.0 (commit abc1234, built 2026-11-29T10:00:00Z)", or "dev" when nothing
// is known.
func formatVersion(v, c, d string, bi *debug.BuildInfo) string {
	dirty := false
	if bi != nil {
		if v == "" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			v = bi.Main.Version // go install …@v0.1.0, or go build in a tagged checkout
		}
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				if c == "" {
					c = s.Value
				}
			case "vcs.time":
				if d == "" {
					d = s.Value
				}
			case "vcs.modified":
				dirty = s.Value == "true"
			}
		}
	}
	if v == "" {
		v = "dev"
	}
	if len(c) > 7 {
		c = c[:7]
	}
	if c != "" && dirty && !strings.HasSuffix(v, "+dirty") {
		c += "-dirty"
	}
	var parts []string
	if c != "" {
		parts = append(parts, "commit "+c)
	}
	if d != "" {
		parts = append(parts, "built "+d)
	}
	if len(parts) == 0 {
		return v
	}
	return v + " (" + strings.Join(parts, ", ") + ")"
}
