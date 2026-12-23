package inferref

import (
	"strings"
	"testing"
)

func TestCargoCandidatesUseOnlyImmutableGitHubCommits(t *testing.T) {
	commit := strings.Repeat("a", 40)
	var metadata cargoMetadata
	metadata.Packages = append(metadata.Packages,
		struct {
			Name    string `json:"name"`
			Version string `json:"version"`
			Source  string `json:"source"`
		}{Name: "widget", Version: "1.2.3", Source: "git+https://github.com/acme/widget?branch=main#" + commit},
		struct {
			Name    string `json:"name"`
			Version string `json:"version"`
			Source  string `json:"source"`
		}{Name: "moving", Version: "2.0.0", Source: "git+https://github.com/acme/widget?branch=main#refs/heads/main"},
		struct {
			Name    string `json:"name"`
			Version string `json:"version"`
			Source  string `json:"source"`
		}{Name: "registry", Version: "3.0.0", Source: "registry+https://github.com/rust-lang/crates.io-index"},
	)
	got := cargoCandidates(metadata, Target{Repo: "acme/widget"})
	if len(got) != 1 || got[0].Ref != commit || got[0].Strategy != "cargo-lock" {
		t.Fatalf("cargo candidates = %#v", got)
	}
}

func TestComposerCandidatesUseGitCommits(t *testing.T) {
	commit := strings.Repeat("b", 40)
	var pkg composerLockPackage
	pkg.Name, pkg.Version = "acme/widget", "1.2.3"
	pkg.Source.Type, pkg.Source.URL, pkg.Source.Reference = "git", "https://github.com/acme/widget.git", commit
	got := composerCandidates(composerLockFile{Packages: []composerLockPackage{pkg}}, Target{Repo: "acme/widget"})
	if len(got) != 1 || got[0].Ref != commit || got[0].Strategy != "composer-lock" {
		t.Fatalf("composer candidates = %#v", got)
	}
}
