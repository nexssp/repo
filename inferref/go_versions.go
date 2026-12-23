package inferref

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	gomodule "golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

const goModuleListTimeout = 30 * time.Second

type goModule struct {
	Path    string    `json:"Path"`
	Version string    `json:"Version"`
	Main    bool      `json:"Main"`
	Replace *goModule `json:"Replace"`
}

type goModuleSelection struct {
	ModulePath string
	Version    string
	Ref        string
}

// listGoModules asks the Go tool for the active module graph. Read-only mode
// prevents srcpack from changing the project's go.mod or go.sum files.
func listGoModules(ctx context.Context, projectDir string) ([]goModule, error) {
	if projectDir == "" {
		return nil, errors.New("project directory is unavailable")
	}
	absoluteDir, err := filepath.Abs(projectDir)
	if err != nil {
		return nil, fmt.Errorf("resolve Go module context: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, goModuleListTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "go", "list", "-m", "-json", "-mod=readonly", "all")
	cmd.Dir = absoluteDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if runErr := cmd.Run(); runErr != nil {
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return nil, fmt.Errorf("go list -m -json -mod=readonly all: %s", detail)
		}
		return nil, fmt.Errorf("go list -m -json -mod=readonly all: %w", runErr)
	}
	return parseGoModules(stdout.Bytes())
}

func parseGoModules(data []byte) ([]goModule, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	var modules []goModule
	for {
		var item goModule
		err := decoder.Decode(&item)
		if errors.Is(err, io.EOF) {
			return modules, nil
		}
		if err != nil {
			return nil, fmt.Errorf("parse Go module list: %w", err)
		}
		modules = append(modules, item)
	}
}

// resolveGoModule selects a Go module only when the remote selector identifies
// one unambiguous module in that repository. A whole-repository selector is
// pinned only when the graph has exactly one root module for that repository.
func resolveGoModule(spec Target, modules []goModule) (goModuleSelection, bool) {
	all := make([]goModuleCandidate, 0, 1)
	for _, item := range modules {
		candidate, ok := moduleCandidate(item, spec.Repo)
		if ok {
			all = append(all, candidate)
		}
	}
	if len(all) == 0 {
		return goModuleSelection{}, false
	}

	if spec.Path == "" {
		if len(all) != 1 || moduleSourceDir(all[0]) != "" {
			return goModuleSelection{}, false
		}
		return selectionFor(all[0]), true
	}
	for _, candidate := range all {
		if selectorOverlapsUnknownVersionedModule(spec.Path, candidate) {
			return goModuleSelection{}, false
		}
	}

	best := -1
	var selected goModuleCandidate
	count := 0
	for _, candidate := range all {
		if !selectorInsideModule(spec.Path, candidate) {
			continue
		}
		specificity := len(moduleSourceDir(candidate))
		if specificity > best {
			best = specificity
			selected = candidate
			count = 1
		} else if specificity == best {
			count++
		}
	}
	if count != 1 {
		return goModuleSelection{}, false
	}
	for _, candidate := range all {
		if candidate.module.Path == selected.module.Path && candidate.module.Version == selected.module.Version {
			continue
		}
		moduleDir := moduleSourceDir(candidate)
		if moduleDir != "" && strings.HasPrefix(moduleDir, spec.Path+"/") {
			return goModuleSelection{}, false
		}
	}
	return selectionFor(selected), true
}

type goModuleCandidate struct {
	module    goModule
	dir       string
	pathMajor string
}

func moduleCandidate(item goModule, repo string) (goModuleCandidate, bool) {
	prefix, pathMajor, ok := gomodule.SplitPathVersion(item.Path)
	if !ok {
		return goModuleCandidate{}, false
	}
	base := "github.com/" + strings.ToLower(repo)
	prefixLower := strings.ToLower(prefix)
	if prefixLower != base && !strings.HasPrefix(prefixLower, base+"/") {
		return goModuleCandidate{}, false
	}
	dir := strings.TrimPrefix(prefix[len(base):], "/")
	return goModuleCandidate{module: item, dir: dir, pathMajor: pathMajor}, true
}

func selectorInsideModule(selectorPath string, candidate goModuleCandidate) bool {
	moduleDir := moduleSourceDir(candidate)
	return selectorPath == moduleDir || moduleDir == "" || strings.HasPrefix(selectorPath, moduleDir+"/")
}

func moduleSourceDir(candidate goModuleCandidate) string {
	majorDir := strings.TrimPrefix(candidate.pathMajor, "/")
	if candidate.dir == "" {
		return majorDir
	}
	if majorDir == "" {
		return candidate.dir
	}
	return candidate.dir + "/" + majorDir
}

// A nested module path ending in /vN can live in dir or dir/vN. The active
// module graph does not reliably report its repository-relative source root.
func selectorOverlapsUnknownVersionedModule(selectorPath string, candidate goModuleCandidate) bool {
	if candidate.dir == "" || candidate.pathMajor == "" {
		return false
	}
	return pathsOverlap(selectorPath, candidate.dir) || pathsOverlap(selectorPath, moduleSourceDir(candidate))
}

func pathsOverlap(left, right string) bool {
	return left == right || strings.HasPrefix(left, right+"/") || strings.HasPrefix(right, left+"/")
}

func selectionFor(candidate goModuleCandidate) goModuleSelection {
	selection := goModuleSelection{ModulePath: candidate.module.Path, Version: candidate.module.Version}
	if candidate.module.Main || candidate.module.Replace != nil || candidate.module.Version == "" {
		return selection
	}
	ref, ok := moduleGitRef(candidate.module.Version, candidate.pathMajor, candidate.dir)
	if ok {
		selection.Ref = ref
	}
	return selection
}

func moduleGitRef(version, pathMajor, moduleDir string) (string, bool) {
	if version == "" || gomodule.CheckPathMajor(version, pathMajor) != nil {
		return "", false
	}
	if _, err := gomodule.PseudoVersionRev(version); err == nil {
		// Go pseudo-versions contain only a 12-character revision prefix. The
		// GitHub fetch path used by srcpack requires a fetchable ref; GitHub does
		// not accept that abbreviated object ID, so do not guess a tag.
		return "", false
	}

	tagVersion := strings.TrimSuffix(version, "+incompatible")
	if !semver.IsValid(tagVersion) || semver.Canonical(tagVersion) != tagVersion {
		return "", false
	}
	tag := tagVersion
	if moduleDir != "" {
		tag = moduleDir + "/" + tag
	}
	return "refs/tags/" + tag, true
}
