package main

import (
	"fmt"
	"runtime/debug"
	"strings"
)

// Program identity, as in qvd2parquet: the banner opens every run, the help
// and the --version output.
const (
	programName = "guv2parquet"
	copyright   = "(c) 2026, RALFORION d.o.o."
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

// banner is the identification line printed at the start of every run (on
// stderr, so it never mixes into piped or compared output), as in qvd2parquet:
// "guv2parquet 0.4.0  (c) 2026, RALFORION d.o.o.". The leading "v" of a tag is
// dropped, so every build path renders the same string.
func banner() string {
	bi, _ := debug.ReadBuildInfo()
	v, _ := resolveVersion(version, commit, date, bi)
	return bannerFor(v)
}

func bannerFor(v string) string {
	return fmt.Sprintf("%s %s  %s", programName, strings.TrimPrefix(v, "v"), copyright)
}

// versionText is what --version prints: the banner, then commit and build
// time when known.
func versionText() string {
	bi, _ := debug.ReadBuildInfo()
	v, details := resolveVersion(version, commit, date, bi)
	if details == "" {
		return bannerFor(v)
	}
	return bannerFor(v) + "\n" + details
}

// formatVersion combines the ldflags values with the build info as fallback:
// "0.1.0 (commit abc1234, built 2026-11-29T10:00:00Z)", or "dev" when nothing
// is known.
func formatVersion(v, c, d string, bi *debug.BuildInfo) string {
	v, details := resolveVersion(v, c, d, bi)
	if details == "" {
		return v
	}
	return v + " (" + details + ")"
}

// resolveVersion returns the version ("0.1.0", "v0.1.0", "dev", or a
// pseudo-version) and the build details ("commit abc1234, built …"; "" if
// unknown): the ldflags values first, the build info as fallback.
func resolveVersion(v, c, d string, bi *debug.BuildInfo) (string, string) {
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
	return v, strings.Join(parts, ", ")
}
