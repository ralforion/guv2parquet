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
		if first, _, _ := strings.Cut(out.String(), "\n"); first != banner() {
			t.Fatalf("%v: output %q, want the banner %q first", args, out.String(), banner())
		}
	}
}

// The banner as in qvd2parquet: name, version without "v", two spaces, copyright.
func TestBanner(t *testing.T) {
	for _, tt := range []struct{ v, want string }{
		{"0.4.1", "guv2parquet 0.4.1  (c) 2026, RALFORION d.o.o."},
		{"v0.4.1", "guv2parquet 0.4.1  (c) 2026, RALFORION d.o.o."},
		{"dev", "guv2parquet dev  (c) 2026, RALFORION d.o.o."},
	} {
		if got := bannerFor(tt.v); got != tt.want {
			t.Errorf("bannerFor(%q) = %q, want %q", tt.v, got, tt.want)
		}
	}
	v, details := resolveVersion("0.4.1", "c8a5165", "2026-12-08T14:37:08Z", nil)
	if v != "0.4.1" || details != "commit c8a5165, built 2026-12-08T14:37:08Z" {
		t.Errorf("resolveVersion = %q, %q", v, details)
	}
}

// Every run opens with the banner on stderr; stdout carries only the output.
func TestBannerOnEveryRun(t *testing.T) {
	stdout, stderr, err := runCLI(t, "inspect", "--in", refWorkbook)
	if err != nil {
		t.Fatal(err)
	}
	if first, _, _ := strings.Cut(stderr, "\n"); first != banner() {
		t.Errorf("inspect stderr starts %q, want the banner", first)
	}
	if strings.Contains(stdout, copyright) {
		t.Error("the banner is in stdout")
	}
	_, stderr, err = runCLI(t, "convert", "--in", refWorkbook, "--out", t.TempDir()+"/x.parquet")
	if err != nil || !strings.HasPrefix(stderr, banner()+"\n") {
		t.Errorf("convert stderr starts %q (%v)", firstLine(stderr), err)
	}
	stdout, stderr, err = runCLI(t, "--help")
	if err != nil || !strings.HasPrefix(stdout, banner()+"\n\n") || stderr != "" {
		t.Errorf("help: stdout %q, stderr %q (%v)", firstLine(stdout), stderr, err)
	}
	stdout, _, err = runCLI(t, "convert", "--help")
	if err != nil || !strings.HasPrefix(stdout, banner()+"\n\n") {
		t.Errorf("convert --help starts %q (%v)", firstLine(stdout), err)
	}
}

func firstLine(s string) string { first, _, _ := strings.Cut(s, "\n"); return first }
