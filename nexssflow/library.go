// Package nexssflow exposes the repository capabilities as a registered
// Nexss Flow bundle and embeds the public .nflow pipeline definitions.
package nexssflow

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
	repository "github.com/nexssp/repo"
	"github.com/nexssp/repo/inferref"
)

const ID = "repo"

//go:embed nflows
var sources embed.FS

func init() { compiler.Register(ID, Bundle) }

func newChangedPathsAction(provider repository.Provider) *action.BuiltAction[repository.ChangedPathsRequest, repository.ChangedPathsResult] {
	return action.New[repository.ChangedPathsRequest, repository.ChangedPathsResult](
		"repo.changed_paths",
		func(ctx context.Context, req repository.ChangedPathsRequest) (repository.ChangedPathsResult, error) {
			return provider.ChangedPaths(ctx, req)
		},
	).Description("Return changed repository paths selected by the request").Build()
}

func newUntrackedPathsAction(provider repository.UntrackedPathsProvider) *action.BuiltAction[repository.UntrackedPathsRequest, repository.UntrackedPathsResult] {
	return action.New[repository.UntrackedPathsRequest, repository.UntrackedPathsResult](
		"repo.untracked_paths",
		func(ctx context.Context, req repository.UntrackedPathsRequest) (repository.UntrackedPathsResult, error) {
			return provider.UntrackedPaths(ctx, req)
		},
	).Description("List sorted, non-ignored untracked repository paths").Build()
}

// Bundle returns the reusable repository action library and its public .nflow
// definitions. Local inspection actions are read-only; materialize fetches a
// public GitHub source into the dedicated cache without touching the worktree.
func Bundle(_ map[string]string) compiler.Bundle {
	provider := repository.New()
	inspect := action.New("repo.inspect", func(ctx context.Context, in map[string]any) (map[string]any, error) {
		result, err := provider.Inspect(ctx, repository.InspectRequest{Root: stringValue(in, "root")})
		return objectMap(result, err)
	}).Description("Inspect Git repository identity and working-tree status").Build()
	files := action.New("repo.files", func(ctx context.Context, in map[string]any) (map[string]any, error) {
		result, err := provider.Files(ctx, repository.FilesRequest{Root: stringValue(in, "root"), Path: stringValue(in, "path")})
		return objectMap(result, err)
	}).Description("List tracked and non-ignored untracked repository files").Build()
	diff := action.New("repo.diff", func(ctx context.Context, in map[string]any) (map[string]any, error) {
		result, err := provider.Diff(ctx, repository.DiffRequest{
			Root: stringValue(in, "root"), Staged: boolValue(in, "staged"),
			MaxBytes: limitValue(in["max_bytes"], repository.DefaultDiffBytes),
		})
		return objectMap(result, err)
	}).Description("Read the Git diff for tracked files").Build()
	pack := action.New("repo.pack", func(ctx context.Context, in map[string]any) (map[string]any, error) {
		result, err := provider.Pack(ctx, repository.PackRequest{
			Root: stringValue(in, "root"), Path: stringValue(in, "path"),
			MaxFiles: limitValue(in["max_files"], repository.DefaultMaxFiles),
			MaxBytes: limitValue(in["max_bytes"], repository.DefaultMaxBytes),
		})
		return objectMap(result, err)
	}).Description("Collect bounded text-file contents from a Git repository").Build()
	githubInspect := action.New("repo.github_inspect", func(ctx context.Context, in map[string]any) (map[string]any, error) {
		result, err := provider.InspectGitHub(ctx, repository.GitHubRequest{
			Repository: stringValue(in, "repository"), IncludeGoMod: boolValue(in, "include_go_mod"),
		})
		return objectMap(result, err)
	}).Description("Inspect GitHub repository metadata, head, tags/releases, and CI status").Build()
	githubTags := action.New("repo.github_tags", func(ctx context.Context, in map[string]any) (map[string]any, error) {
		result, err := provider.InspectGitHubTags(ctx, repository.GitHubRequest{Repository: stringValue(in, "repository")})
		return objectMap(result, err)
	}).Description("Inspect the newest GitHub repository tag without fetching commit or CI metadata").Build()
	githubNormalize := action.New("repo.github_normalize", func(_ context.Context, in map[string]any) (map[string]any, error) {
		result, err := repository.NormalizeGitHubRepository(stringValue(in, "repository"))
		return objectMap(result, err)
	}).Description("Validate and normalize a GitHub repository reference without network access").Build()
	githubLatestSemver := action.New("repo.github_latest_semver", func(ctx context.Context, in map[string]any) (map[string]any, error) {
		result, err := provider.LatestGitHubSemverTag(ctx, repository.GitHubRequest{Repository: stringValue(in, "repository")})
		return objectMap(result, err)
	}).Description("Find the highest Go-module-valid semantic-version GitHub tag").Build()
	githubModuleVersions := action.New[repository.GitHubModuleVersionRequest, repository.GitHubModuleVersionResult](
		"repo.github_module_versions", func(_ context.Context, req repository.GitHubModuleVersionRequest) (repository.GitHubModuleVersionResult, error) {
			return repository.CompareGitHubModuleVersions(req), nil
		}).Description("Compare go.mod requirements against caller-supplied latest module versions").Build()
	sync := action.New("repo.sync", func(ctx context.Context, in map[string]any) (map[string]any, error) {
		result, err := provider.Sync(ctx, repository.SyncRequest{Root: stringValue(in, "root"), Remote: stringValue(in, "remote")})
		return objectMap(result, err)
	}).Description("Compare the local branch head and tags with a Git remote without mutating anything").Build()
	materialize := action.New("repo.materialize", func(ctx context.Context, in map[string]any) (map[string]any, error) {
		result, err := repository.MaterializeRemote(ctx, stringValue(in, "source"))
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"root": result.Root, "path": result.Path, "commit": result.Commit,
			"repository": result.Repository, "cache_hit": result.CacheHit,
		}, nil
	}).Description("Fetch a public GitHub source snapshot into a commit-keyed cache with provenance").Build()
	cacheList := action.New[struct{}, repository.RemoteCacheInventory]("repo.cache_list", func(_ context.Context, _ struct{}) (repository.RemoteCacheInventory, error) {
		return repository.ListRemoteCache()
	}).Description("List commit-keyed remote materialization cache entries with repository, size, and age").Build()
	cachePrune := action.New[repository.RemoteCachePruneRequest, repository.RemoteCachePruneResult]("repo.cache_prune", func(_ context.Context, req repository.RemoteCachePruneRequest) (repository.RemoteCachePruneResult, error) {
		return repository.PruneRemoteCache(req, time.Now())
	}).Description("Preview or remove selected remote materialization cache snapshots").Build()

	return compiler.Bundle{
		ID: ID,
		Libraries: []action.Library{{
			Name:    ID,
			Actions: []action.AnyAction{inspect, files, diff, newChangedPathsAction(provider), newUntrackedPathsAction(provider), pack, sync, materialize, githubInspect, githubTags, githubNormalize, githubLatestSemver, githubModuleVersions, cacheList, cachePrune, inferref.InferAction},
		}},
		SourceModules:   sources,
		ExportedModules: []string{"nflows/repo.nflow"},
	}
}

func stringValue(input map[string]any, key string) string {
	value, _ := input[key].(string)
	return value
}

func boolValue(input map[string]any, key string) bool {
	value, _ := input[key].(bool)
	return value
}

func limitValue(value any, fallback int) int {
	switch n := value.(type) {
	case int:
		if n > 0 {
			return n
		}
	case int64:
		if n > 0 {
			return int(n)
		}
	case float64:
		if n > 0 {
			return int(n)
		}
	case string:
		if parsed, err := strconv.Atoi(n); err == nil && parsed > 0 {
			return parsed
		}
	}
	return fallback
}

func objectMap(value any, err error) (map[string]any, error) {
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode repository result: %w", err)
	}
	var out map[string]any
	if err := json.Unmarshal(encoded, &out); err != nil {
		return nil, fmt.Errorf("decode repository result: %w", err)
	}
	return out, nil
}
