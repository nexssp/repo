package inferref

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadNFlowCandidates(t *testing.T) {
	root := t.TempDir()
	const source = `@require nexssp/widget@v1.2.3
@pipeline run
  jobs.run
@end
`
	if err := os.WriteFile(filepath.Join(root, "main.nflow"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	got, ambiguous := loadNFlowCandidates(root, Target{Repo: "nexssp/widget"}, nil, false)
	if ambiguous || len(got) != 1 || got[0].Ref != "refs/tags/v1.2.3" || got[0].Strategy != "nflow-require" {
		t.Fatalf("candidates = %#v, ambiguous = %t", got, ambiguous)
	}
}

func TestLoadNFlowCandidatesRejectsConflicts(t *testing.T) {
	root := t.TempDir()
	const source = `@require nexssp/widget@v1.2.3
@require github.com/nexssp/widget@v1.4.0
`
	if err := os.WriteFile(filepath.Join(root, "main.nflow"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	got, ambiguous := loadNFlowCandidates(root, Target{Repo: "nexssp/widget"}, nil, false)
	if !ambiguous || len(got) != 2 {
		t.Fatalf("candidates = %#v, ambiguous = %t", got, ambiguous)
	}
}

func TestNFlowNestedModuleRefMapping(t *testing.T) {
	target := Target{Repo: "acme/widget"}
	rootOnly := []goModule{{Path: "github.com/acme/widget", Version: "v1.2.3"}}
	if got := nflowRequirementRef("github.com/acme/widget/sub/pkg", "v1.2.3", rootOnly, true, target); got != "refs/tags/v1.2.3" {
		t.Fatalf("subpackage ref = %q; want root tag", got)
	}
	nested := []goModule{
		{Path: "github.com/acme/widget", Version: "v1.2.3"},
		{Path: "github.com/acme/widget/sub", Version: "v1.4.0"},
	}
	if got := nflowRequirementRef("github.com/acme/widget/sub/pkg", "v1.4.0", nested, true, target); got != "refs/tags/sub/v1.4.0" {
		t.Fatalf("nested module ref = %q; want nested tag", got)
	}
	if got := nflowRequirementRef("github.com/acme/widget/sub/pkg", "v1.2.3", nested, true, target); got != "" {
		t.Fatalf("version-conflicting nested module produced %q", got)
	}
	replaced := []goModule{{Path: "github.com/acme/widget", Version: "v1.2.3", Replace: &goModule{Path: "../widget"}}}
	if got := nflowRequirementRef("github.com/acme/widget", "v1.2.3", replaced, true, target); got != "" {
		t.Fatalf("replaced module produced %q", got)
	}
}

func TestLoadNPMCandidates(t *testing.T) {
	root := t.TempDir()
	commit := strings.Repeat("a", 40)
	lock := `{"lockfileVersion":3,"packages":{"node_modules/widget":{"version":"1.2.3","resolved":"git+https://github.com/acme/widget.git#` + commit + `"}}}`
	if err := os.WriteFile(filepath.Join(root, "package-lock.json"), []byte(lock), 0o600); err != nil {
		t.Fatal(err)
	}
	got, ambiguous := loadNPMCandidates(root, Target{Repo: "acme/widget"})
	if ambiguous || len(got) != 1 || got[0].Ref != commit || got[0].Strategy != "npm-lock" {
		t.Fatalf("candidates = %#v, ambiguous = %t", got, ambiguous)
	}
}

func TestLoadNPMCandidatesRejectsConflictingCommits(t *testing.T) {
	root := t.TempDir()
	first, second := strings.Repeat("a", 40), strings.Repeat("b", 40)
	lock := `{"packages":{"node_modules/a":{"resolved":"git+https://github.com/acme/widget.git#` + first + `"},"node_modules/b":{"resolved":"git+https://github.com/acme/widget.git#` + second + `"}}}`
	if err := os.WriteFile(filepath.Join(root, "package-lock.json"), []byte(lock), 0o600); err != nil {
		t.Fatal(err)
	}
	_, ambiguous := loadNPMCandidates(root, Target{Repo: "acme/widget"})
	if !ambiguous {
		t.Fatal("conflicting npm lock commits were accepted")
	}
}

func TestLoadNPMManifestOnlyUsesImmutablePins(t *testing.T) {
	root := t.TempDir()
	commit := strings.Repeat("c", 40)
	manifest := `{"dependencies":{"pinned":"github:acme/widget#` + commit +
		`","tagged":"github:acme/tag#refs/tags/v1.2.3","branch":"github:acme/widget#main"}}`
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	got, ambiguous := loadNPMCandidates(root, Target{Repo: "acme/widget"})
	if ambiguous || len(got) != 1 || got[0].Ref != commit {
		t.Fatalf("candidates = %#v, ambiguous = %t", got, ambiguous)
	}
	tagged, ambiguous := loadNPMCandidates(root, Target{Repo: "acme/tag"})
	if ambiguous || len(tagged) != 1 || tagged[0].Ref != "refs/tags/v1.2.3" {
		t.Fatalf("tagged candidates = %#v, ambiguous = %t", tagged, ambiguous)
	}
}

func TestLoadNPMRecursesNestedLockDependencies(t *testing.T) {
	root := t.TempDir()
	commit := strings.Repeat("d", 40)
	lock := `{"dependencies":{"outer":{"dependencies":{"widget":{"resolved":"git+https://github.com/acme/widget.git#` + commit + `"}}}}}`
	if err := os.WriteFile(filepath.Join(root, "package-lock.json"), []byte(lock), 0o600); err != nil {
		t.Fatal(err)
	}
	got, ambiguous := loadNPMCandidates(root, Target{Repo: "acme/widget"})
	if ambiguous || len(got) != 1 || got[0].Ref != commit {
		t.Fatalf("candidates = %#v, ambiguous = %t", got, ambiguous)
	}
}
