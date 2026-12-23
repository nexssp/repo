package inferref

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	flowrequire "github.com/nexssp/flow/extensions/require"
	"github.com/nexssp/kernel/action"
)

// Target identifies a GitHub repository and an optional repository-relative path.
type Target struct {
	Repo string
	Path string
}

// InferRequest asks for a safe Git ref inferred from the project's Go module graph.
type InferRequest struct {
	Source     string `json:"source"`
	ProjectDir string `json:"project_dir"`
}

// InferResult reports an inferred immutable tag, or empty Ref when no safe
// unambiguous inference exists.
type InferResult struct {
	Ref         string `json:"ref"`
	Strategy    string `json:"strategy"`
	Ecosystem   string `json:"ecosystem"`
	ModulePath  string `json:"module_path"`
	Version     string `json:"version"`
	Description string `json:"description"`
}

var InferAction = action.New[InferRequest, InferResult]("repo.infer_ref", infer).
	Description("Infer an immutable Git tag from exact Go module requirements").
	Tag("srcpack", "refs", "go").
	Build()

func infer(ctx context.Context, req InferRequest) (InferResult, error) {
	if strings.Contains(req.Source, "?ref=") || strings.Contains(req.Source, "&ref=") {
		return InferResult{Description: "explicit selector ref"}, nil
	}
	target, ok := parseSelector(req.Source)
	if !ok {
		return InferResult{Description: "selector is not GitHub"}, nil
	}
	modules, err := listGoModules(ctx, req.ProjectDir)
	candidates := make([]InferResult, 0, 3)
	if err == nil {
		if selection, ok := resolveGoModule(target, modules); ok && selection.Ref != "" {
			candidates = append(candidates, InferResult{
				Ref: selection.Ref, Strategy: "go-module", Ecosystem: "go",
				ModulePath: selection.ModulePath, Version: selection.Version,
			})
		}
	}
	nflowCandidates, nflowAmbiguous := loadNFlowCandidates(req.ProjectDir, target, modules, err == nil)
	if nflowAmbiguous {
		return InferResult{Description: "conflicting NFlow require pins"}, nil
	}
	candidates = append(candidates, nflowCandidates...)
	npmCandidates, npmAmbiguous := loadNPMCandidates(req.ProjectDir, target)
	if npmAmbiguous {
		return InferResult{Description: "conflicting npm lock pins"}, nil
	}
	candidates = append(candidates, npmCandidates...)
	cargoCandidates, cargoAmbiguous := loadCargoCandidates(ctx, req.ProjectDir, target)
	if cargoAmbiguous {
		return InferResult{Description: "conflicting Cargo lock pins"}, nil
	}
	candidates = append(candidates, cargoCandidates...)
	composerCandidates, composerAmbiguous := loadComposerCandidates(req.ProjectDir, target)
	if composerAmbiguous {
		return InferResult{Description: "conflicting Composer lock pins"}, nil
	}
	candidates = append(candidates, composerCandidates...)
	if len(candidates) == 0 {
		if err != nil {
			return InferResult{Description: err.Error()}, nil
		}
		return InferResult{Description: "no unambiguous exact pin evidence"}, nil
	}
	first := candidates[0]
	for _, candidate := range candidates[1:] {
		if candidate.Ref != first.Ref {
			return InferResult{Description: "conflicting manifest evidence for " + first.Ref + " and " + candidate.Ref}, nil
		}
	}
	return first, nil
}

func parseSelector(source string) (Target, bool) {
	if !strings.HasPrefix(source, "github:") {
		return Target{}, false
	}
	rest := strings.TrimPrefix(source, "github:")
	if query := strings.IndexByte(rest, '?'); query >= 0 {
		rest = rest[:query]
	}
	repo := rest
	path := ""
	if before, after, found := strings.Cut(rest, "//"); found {
		repo, path = before, strings.Trim(after, "/")
	}
	repo = strings.ToLower(strings.Trim(repo, "/"))
	if strings.Count(repo, "/") != 1 {
		return Target{}, false
	}
	return Target{Repo: repo, Path: path}, true
}

func loadNFlowCandidates(projectDir string, target Target, modules []goModule, moduleGraphOK bool) ([]InferResult, bool) {
	if projectDir == "" {
		return nil, false
	}
	root, err := filepath.Abs(projectDir)
	if err != nil {
		return nil, false
	}
	refs := map[string]InferResult{}
	walkErr := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if path != root && skipManifestDirectory(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".nflow") {
			return nil
		}
		info, err := entry.Info()
		if err != nil || info.Size() > 1<<20 {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for lineNo, raw := range strings.Split(string(data), "\n") {
			spec, ok := nflowRequireSpec(strings.TrimSpace(raw))
			if !ok {
				continue
			}
			req, parseErr := flowrequire.Parse(spec, filepath.Dir(path), nil, path, lineNo+1)
			if parseErr != nil || req.Version == "" || !nflowImportMatchesRepository(req.Import, target.Repo) {
				continue
			}
			ref := nflowRequirementRef(req.Import, req.Version, modules, moduleGraphOK, target)
			if ref == "" {
				continue
			}
			refs[ref] = InferResult{
				Ref: ref, Strategy: "nflow-require", Ecosystem: "nflow",
				ModulePath: req.Import, Version: req.Version,
			}
		}
		return nil
	})
	if walkErr != nil {
		return nil, false
	}
	out := make([]InferResult, 0, len(refs))
	for _, candidate := range refs {
		out = append(out, candidate)
	}
	return out, len(out) > 1
}

func nflowImportMatchesRepository(importPath, repo string) bool {
	base := "github.com/" + strings.ToLower(repo)
	importPath = strings.ToLower(importPath)
	return importPath == base || strings.HasPrefix(importPath, base+"/")
}

func nflowRequirementRef(importPath, version string, modules []goModule, moduleGraphOK bool, target Target) string {
	base := "github.com/" + strings.ToLower(target.Repo)
	importPath = strings.ToLower(importPath)
	best := -1
	for _, item := range modules {
		if !goModuleContainsImport(item.Path, importPath) {
			continue
		}
		if candidate, ok := moduleCandidate(item, target.Repo); ok && len(candidate.module.Path) > best {
			best = len(candidate.module.Path)
		}
	}
	if best < 0 {
		if moduleGraphOK || importPath != base {
			return ""
		}
		ref, _ := moduleGitRef(version, "", "")
		return ref
	}
	selected := -1
	for i, item := range modules {
		if len(item.Path) != best || !goModuleContainsImport(item.Path, importPath) {
			continue
		}
		if selected >= 0 {
			return ""
		}
		selected = i
	}
	if selected < 0 {
		return ""
	}
	item := modules[selected]
	candidate, ok := moduleCandidate(item, target.Repo)
	if !ok || item.Main || item.Replace != nil || !strings.EqualFold(item.Version, version) {
		return ""
	}
	ref, _ := moduleGitRef(version, candidate.pathMajor, candidate.dir)
	return ref
}

func goModuleContainsImport(modulePath, importPath string) bool {
	modulePath = strings.ToLower(modulePath)
	importPath = strings.ToLower(importPath)
	return importPath == modulePath || strings.HasPrefix(importPath, modulePath+"/")
}

func nflowRequireSpec(line string) (string, bool) {
	if !strings.HasPrefix(line, "@require") {
		return "", false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(line, "@require"))
	if rest == "" || rest == line {
		return "", false
	}
	if idx := strings.IndexByte(rest, '{'); idx >= 0 {
		rest = strings.TrimSpace(rest[:idx])
	}
	return rest, true
}

func loadNPMCandidates(projectDir string, target Target) ([]InferResult, bool) {
	if projectDir == "" {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(projectDir, "package-lock.json"))
	refs := map[string]InferResult{}
	checkLock := func(resolved, version string) {
		repo, ref, ok := parseNPMLockGitHub(resolved)
		if !ok || !strings.EqualFold(repo, target.Repo) {
			return
		}
		refs[ref] = InferResult{
			Ref: ref, Strategy: "npm-lock", Ecosystem: "npm",
			ModulePath: "github.com/" + repo, Version: version,
		}
	}
	if err == nil {
		var lock npmLockFile
		if json.Unmarshal(data, &lock) != nil {
			return nil, false
		}
		for _, item := range lock.Packages {
			checkLock(item.Resolved, item.Version)
		}
		collectNPMDependencies(lock.Dependencies, func(item npmLockDependency) {
			checkLock(item.Resolved, item.Version)
		})
	} else {
		data, err = os.ReadFile(filepath.Join(projectDir, "package.json"))
		if err != nil {
			return nil, false
		}
		var manifest struct {
			Dependencies         map[string]string `json:"dependencies"`
			DevDependencies      map[string]string `json:"devDependencies"`
			OptionalDependencies map[string]string `json:"optionalDependencies"`
			PeerDependencies     map[string]string `json:"peerDependencies"`
		}
		if json.Unmarshal(data, &manifest) != nil {
			return nil, false
		}
		for _, section := range []map[string]string{manifest.Dependencies, manifest.DevDependencies, manifest.OptionalDependencies, manifest.PeerDependencies} {
			for _, raw := range section {
				repo, fragment, ok := parseNPMGitHubSource(raw)
				if !ok || !strings.EqualFold(repo, target.Repo) {
					continue
				}
				ref, ok := stableManifestRef(fragment)
				if !ok {
					continue
				}
				refs[ref] = InferResult{
					Ref: ref, Strategy: "npm-manifest", Ecosystem: "npm",
					ModulePath: "github.com/" + repo,
				}
			}
		}
	}
	out := make([]InferResult, 0, len(refs))
	for _, candidate := range refs {
		out = append(out, candidate)
	}
	return out, len(out) > 1
}

type npmLockPackage struct {
	Version  string `json:"version"`
	Resolved string `json:"resolved"`
}

type npmLockDependency struct {
	Version      string                       `json:"version"`
	Resolved     string                       `json:"resolved"`
	Dependencies map[string]npmLockDependency `json:"dependencies"`
}

type npmLockFile struct {
	Packages     map[string]npmLockPackage    `json:"packages"`
	Dependencies map[string]npmLockDependency `json:"dependencies"`
}

func collectNPMDependencies(dependencies map[string]npmLockDependency, visit func(npmLockDependency)) {
	for _, item := range dependencies {
		visit(item)
		collectNPMDependencies(item.Dependencies, visit)
	}
}

func parseNPMGitHubSource(raw string) (repo, ref string, ok bool) {
	raw = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "git+"))
	if value, hasPrefix := strings.CutPrefix(raw, "github:"); hasPrefix {
		base, fragment, _ := strings.Cut(value, "#")
		repo = normalizedNPMRepo(base)
		return repo, fragment, repo != ""
	}
	if value, hasPrefix := strings.CutPrefix(raw, "git@github.com:"); hasPrefix {
		base, fragment, _ := strings.Cut(value, "#")
		repo = normalizedNPMRepo(base)
		return repo, fragment, repo != ""
	}
	for _, prefix := range []string{"https://github.com/", "ssh://git@github.com/"} {
		if value, hasPrefix := strings.CutPrefix(raw, prefix); hasPrefix {
			base, fragment, _ := strings.Cut(value, "#")
			repo = normalizedNPMRepo(base)
			return repo, fragment, repo != ""
		}
	}
	return "", "", false
}

func normalizedNPMRepo(path string) string {
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	parts := strings.Split(path, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return strings.ToLower(parts[0] + "/" + parts[1])
}

func stableManifestRef(ref string) (string, bool) {
	if len(ref) == 40 || len(ref) == 64 {
		if _, err := hex.DecodeString(ref); err == nil {
			return strings.ToLower(ref), true
		}
	}
	if strings.HasPrefix(ref, "refs/tags/") && len(ref) > len("refs/tags/") {
		return ref, true
	}
	return "", false
}

func parseNPMLockGitHub(raw string) (repo, ref string, ok bool) {
	repo, fragment, ok := parseNPMGitHubSource(raw)
	if !ok {
		return "", "", false
	}
	commit, ok := stableManifestRef(fragment)
	if !ok || strings.HasPrefix(commit, "refs/") {
		return "", "", false
	}
	return repo, commit, true
}
func skipManifestDirectory(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch strings.ToLower(name) {
	case "node_modules", "vendor", "target", "dist", "build", "coverage":
		return true
	default:
		return false
	}
}
