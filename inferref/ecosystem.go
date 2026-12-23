package inferref

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type cargoMetadata struct {
	Packages []struct {
		Name    string `json:"name"`
		Version string `json:"version"`
		Source  string `json:"source"`
	} `json:"packages"`
}

func loadCargoCandidates(ctx context.Context, projectDir string, target Target) ([]InferResult, bool) {
	if projectDir == "" {
		return nil, false
	}
	manifest := filepath.Join(projectDir, "Cargo.toml")
	if !isRegularFile(manifest) || !isRegularFile(filepath.Join(projectDir, "Cargo.lock")) {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "cargo", "metadata", "--locked", "--offline", "--format-version", "1", "--manifest-path", manifest)
	cmd.Dir = projectDir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	var metadata cargoMetadata
	if json.Unmarshal(output, &metadata) != nil {
		return nil, false
	}
	return cargoCandidates(metadata, target), false
}

func cargoCandidates(metadata cargoMetadata, target Target) []InferResult {
	refs := map[string]InferResult{}
	for _, pkg := range metadata.Packages {
		repo, ref, ok := parseCargoSource(pkg.Source)
		if !ok || !strings.EqualFold(repo, target.Repo) {
			continue
		}
		if _, commit := commitRef(ref); !commit {
			continue
		}
		refs[ref] = InferResult{
			Ref: strings.ToLower(ref), Strategy: "cargo-lock", Ecosystem: "rust",
			ModulePath: "github.com/" + repo, Version: pkg.Version,
		}
	}
	return inferResultSlice(refs)
}

func parseCargoSource(source string) (repo, ref string, ok bool) {
	source = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(source), "git+"))
	before, fragment, found := strings.Cut(source, "#")
	if !found {
		return "", "", false
	}
	if idx := strings.IndexByte(before, '?'); idx >= 0 {
		before = before[:idx]
	}
	repo, _, ok = parseNPMGitHubSource(before + "#" + fragment)
	return repo, fragment, ok
}

func commitRef(ref string) (string, bool) {
	if len(ref) != 40 && len(ref) != 64 {
		return "", false
	}
	for _, r := range ref {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return "", false
		}
	}
	return strings.ToLower(ref), true
}

type composerLockFile struct {
	Packages    []composerLockPackage `json:"packages"`
	PackagesDev []composerLockPackage `json:"packages-dev"`
}

type composerLockPackage struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Source  struct {
		Type      string `json:"type"`
		URL       string `json:"url"`
		Reference string `json:"reference"`
	} `json:"source"`
}

func loadComposerCandidates(projectDir string, target Target) ([]InferResult, bool) {
	if projectDir == "" {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(projectDir, "composer.lock"))
	if err != nil {
		return nil, false
	}
	var lock composerLockFile
	if json.Unmarshal(data, &lock) != nil {
		return nil, false
	}
	candidates := composerCandidates(lock, target)
	return candidates, len(candidates) > 1
}

func composerCandidates(lock composerLockFile, target Target) []InferResult {
	refs := map[string]InferResult{}
	for _, packages := range [][]composerLockPackage{lock.Packages, lock.PackagesDev} {
		for _, pkg := range packages {
			if pkg.Source.Type != "git" {
				continue
			}
			repo, _, ok := parseNPMGitHubSource(pkg.Source.URL)
			if !ok || !strings.EqualFold(repo, target.Repo) {
				continue
			}
			ref, ok := commitRef(pkg.Source.Reference)
			if !ok {
				continue
			}
			refs[ref] = InferResult{
				Ref: ref, Strategy: "composer-lock", Ecosystem: "php",
				ModulePath: "github.com/" + repo, Version: pkg.Version,
			}
		}
	}
	return inferResultSlice(refs)
}

func inferResultSlice(refs map[string]InferResult) []InferResult {
	out := make([]InferResult, 0, len(refs))
	for _, candidate := range refs {
		out = append(out, candidate)
	}
	return out
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
