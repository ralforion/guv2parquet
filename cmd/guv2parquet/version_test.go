package main

import (
	"bytes"
	"runtime/debug"
	"strings"
	"testing"
)

func TestFormatVersion(t *testing.T) {
	vcs := func(kv ...string) []debug.BuildSetting {
		var s []debug.BuildSetting
		for i := 0; i+1 < len(kv); i += 2 {
			s = append(s, debug.BuildSetting{Key: kv[i], Value: kv[i+1]})
		}
		return s
	}
	tests := []struct {
		name    string
		v, c, d string
		bi      *debug.BuildInfo
		want    string
	}{
		{name: "nothing known", want: "dev"},
		{name: "devel build info only", bi: &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, want: "dev"},
		{name: "goreleaser ldflags", v: "0.1.0", c: "abc1234", d: "2026-11-29T10:00:00Z",
			want: "0.1.0 (commit abc1234, built 2026-11-29T10:00:00Z)"},
		{name: "ldflags win over build info", v: "0.1.0", c: "abc1234", d: "2026-11-29T10:00:00Z",
			bi:   &debug.BuildInfo{Main: debug.Module{Version: "v9.9.9"}, Settings: vcs("vcs.revision", "fffffffffffffff", "vcs.time", "2020-01-01T00:00:00Z")},
			want: "0.1.0 (commit abc1234, built 2026-11-29T10:00:00Z)"},
		{name: "go install at tag", bi: &debug.BuildInfo{Main: debug.Module{Version: "v0.1.0"}}, want: "v0.1.0"},
		{name: "go build in checkout", bi: &debug.BuildInfo{Main: debug.Module{Version: "(devel)"},
			Settings: vcs("vcs.revision", "d17a8e1c0ffee1234567", "vcs.time", "2026-11-28T18:00:00Z", "vcs.modified", "false")},
			want: "dev (commit d17a8e1, built 2026-11-28T18:00:00Z)"},
		{name: "modified checkout", bi: &debug.BuildInfo{Main: debug.Module{Version: "(devel)"},
			Settings: vcs("vcs.revision", "d17a8e1c0ffee1234567", "vcs.modified", "true")},
			want: "dev (commit d17a8e1-dirty)"},
		{name: "pseudo-version already marks dirty", bi: &debug.BuildInfo{Main: debug.Module{Version: "v0.1.1-0.20261129100000-d17a8e1c0ffe+dirty"},
			Settings: vcs("vcs.revision", "d17a8e1c0ffee1234567", "vcs.modified", "true")},
			want: "v0.1.1-0.20261129100000-d17a8e1c0ffe+dirty (commit d17a8e1)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatVersion(tt.v, tt.c, tt.d, tt.bi); got != tt.want {
				t.Fatalf("formatVersion = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestVersionFlag(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"-v"}} {
		var out bytes.Buffer
		if code := run(args, &out, &out); code != 0 {
			t.Fatalf("%v: exit code %d, output %q", args, code, out.String())
		}
		if !strings.HasPrefix(out.String(), "guv2parquet version ") {
			t.Fatalf("%v: output %q", args, out.String())
		}
	}
}
