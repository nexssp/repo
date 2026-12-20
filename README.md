# Nexss Repository Capabilities

A **read-only** Go module for local Git and GitHub repository inspection.
Its typed `Provider` is the common contract for thin consumers (`repopeek`, `srcpack`, Flow bundles).
Local commands never mutate repository state. GitHub queries are read-only.

---

## Quick start

```sh
go run ./cmd/repo inspect --root .
go run ./cmd/repo files   --root . --path src
go run ./cmd/repo diff    --root . --staged
go run ./cmd/repo pack    --root . --max-files 100 --max-bytes 500000
go run ./cmd/repo sync    --root . --remote origin
go run ./cmd/repo github  nexssp/flow
```

JSON goes to **stdout**; diagnostics go to **stderr**.
On error the process exits non-zero and prints a single `error` object to stderr.

---

## What it does

| Capability | Local | GitHub |
|---|:---:|:---:|
| Repository summary (`inspect`) | ✅ | — |
| Tracked + non-ignored untracked files (`files`) | ✅ | — |
| Diff against `HEAD` or staged (`diff`) | ✅ | — |
| Changed paths (`ChangedPaths`) | ✅ | — |
| Bounded text packing (`pack`) | ✅ | — |
| Local ↔ remote ref comparison (`sync`) | ✅ | — |
| Repo metadata, HEAD, tags, release, CI (`InspectGitHub`) | — | ✅ |
| Tag listing (`InspectGitHubTags`) | — | ✅ |
| Highest semver tag (`LatestGitHubSemverTag`) | — | ✅ |
| Non-ignored untracked paths (`UntrackedPathsProvider`) | ✅ | — |

`Sync` uses `git ls-remote` — it **does not fetch** and does not modify the working tree.

---

## Safety limits

- `pack` reads **text files only**; skips symlinks and binaries.
- Default pack budget: **200 files / 1 MiB**. Override with `--max-files` / `--max-bytes`.
- GitHub unauthenticated requests are rate-limited. Set `GITHUB_TOKEN` or `GH_TOKEN`, or authenticate with `gh auth login`; the provider falls back to `gh auth token` and **never prints the token**.
- Local commands are read-only. `Sync` only reads remote refs.

---

## CLI reference

### `repo`

| Command | Description | Example |
|---|---|---|
| `inspect` | Repository summary | `repo inspect --root .` |
| `files` | Tracked + non-ignored untracked | `repo files --root . --path src` |
| `diff` | Changes vs `HEAD` or `--staged` | `repo diff --root . --staged` |
| `pack` | Bounded text packing | `repo pack --root . --max-files 100 --max-bytes 500000` |
| `sync` | Compare local refs with remote | `repo sync --root . --remote origin` |
| `github` | GitHub inspection | `repo github nexssp/flow` |

### `repopeek`

Accepts one or more `owner/name` values or full GitHub URLs.
`-f repos.txt` reads a list (one per line; blank lines and `#` comments ignored).

```sh
go run ./cmd/repopeek nexssp/flow
go run ./cmd/repopeek -f repos.txt
```

---

## Go API

The module exports a typed `Provider` interface.
Consumers should depend on the interface, not on concrete implementations.

```go
import "github.com/nexssp/repo"

provider := repo.New()

// Local inspection
summary, err := provider.Inspect(ctx, repo.InspectRequest{Root: "."})
files, err   := provider.Files(ctx, repo.FilesRequest{Root: ".", Path: "src"})
diff, err    := provider.Diff(ctx, repo.DiffRequest{Root: ".", Staged: true})
paths, err   := provider.ChangedPaths(ctx, repo.ChangedPathsRequest{Root: "."})
pack, err    := provider.Pack(ctx, repo.PackRequest{Root: ".", MaxFiles: 100, MaxBytes: 500_000})

// Remote ref comparison (no fetch)
sync, err := provider.Sync(ctx, repo.SyncRequest{Root: ".", Remote: "origin"})

// GitHub inspection
gh, err := provider.InspectGitHub(ctx, repo.GitHubRequest{
    Repository:   "nexssp/flow",
    IncludeGoMod: true, // optional: parse go.mod requirements
})

// Optional: untracked paths without expanding Provider
untracked, err := repo.NewUntrackedPathsProvider().UntrackedPaths(ctx, repo.UntrackedPathsRequest{Root: "."})
```

`InspectGitHub` returns one typed result containing repository metadata, default-branch HEAD, latest tag, latest release, and CI/check information.
CI state is one of: `PASSED`, `FAILED`, `RUNNING`, `NO CI`, `UNKNOWN`.

---

## Nexss Flow integration

Flow loads the same provider through the `nexssflow/` bundle.

### Definition file

A `.nflow` file only **defines** the pipeline. Inputs are passed at run time.

```nflow
@require github.com/nexssp/repo v0.1.0 as repo
@include repo:nflows/repo.nflow AS repo

repo.pipeline.inspect
```

### Running

```sh
go run . run repo_inspect.nflow '{"root":"."}' --json
```

GitHub inspection:

```nflow
@require github.com/nexssp/repo v0.1.0 as repo
@include repo:nflows/repo.nflow AS repo

repo.pipeline.github_inspect
```

```sh
go run . run repo_github_inspect.nflow '{"repository":"nexssp/flow"}' --json
```

With `go.mod` parsing:

```sh
go run . run repo_github_inspect.nflow '{"repository":"nexssp/flow","include_go_mod":true}' --json
```

### Exported pipelines

| Pipeline | Purpose |
|---|---|
| `repo.pipeline.inspect` | Local repository summary |
| `repo.pipeline.files` | File listing |
| `repo.pipeline.diff` | Diff (`staged` optional) |
| `repo.pipeline.pack` | Bounded text packing |
| `repo.pipeline.sync` | Local ↔ remote ref comparison |
| `repo.pipeline.github_inspect` | GitHub metadata, HEAD, tag, release, CI |
| `repo.pipeline.github_tags` | Tags only (skips commit/CI inspection) |
| `repo.pipeline.github_normalize` | Validate/canonicalize a GitHub name or URL (no network) |
| `repo.pipeline.github_latest_semver` | Highest valid Go-module semver tag |
| `repo.pipeline.github_module_versions` | Compare `go.mod` requirements with caller-supplied versions |

> **Note:** Older examples using `@{ ... } -> pipeline` are outdated.
> Pass inputs as the JSON argument to `run`, as shown above.

---

## MCP integration via `transportai`

`nexssp/repo` is protocol-agnostic. To expose its capabilities as MCP tools, wrap `Provider` in `action.New` and mount it in `tmcp`.

```go
package main

import (
	"context"
	"log"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/repo"
	"github.com/nexssp/transportai/tmcp"
)

type InspectRequest struct {
	Root string `json:"root"`
}

func main() {
	provider := repo.New()

	inspect := action.New("repo.inspect", func(ctx context.Context, req InspectRequest) (any, error) {
		return provider.Inspect(ctx, repo.InspectRequest{Root: req.Root})
	}).Build()

	diff := action.New("repo.diff", func(ctx context.Context, req repo.DiffRequest) (any, error) {
		return provider.Diff(ctx, req)
	}).Build()

	server := tmcp.New("repo-tools", "1.0.0")
	server.Mount([]action.AnyAction{inspect, diff})

	if err := server.ServeStdio(context.Background()); err != nil {
		log.Fatal(err)
	}
}
```

This is a thin adapter — limits, error handling and JSON encoding remain inside `nexssp/repo`.
See the `transportai` README for A2A and HTTP transport options.

---

## Errors and diagnostics

- **stdout** contains only machine-readable JSON (or `--json` output).
- **stderr** contains human diagnostics: `error`, `warning`, `debug` lines.
- A non-zero exit code means the command failed; the stderr `error` object includes a stable `code`, a human `message`, and optional `details`.
- Warnings (for example a missing `go.mod`) do not fail the command; they are reported on stderr and included in the JSON under `warnings`.

Common failure modes:

| Situation | What you get |
|---|---|
| Not a Git repository | Non-zero exit; stderr explains `root` is not a Git work tree |
| Remote not reachable | `sync` fails; error names the remote and the git error |
| GitHub rate limit | Error includes `rate limit`; set `GITHUB_TOKEN` or authenticate `gh` |
| Pack budget exceeded | `pack` stops at the limit and reports `truncated: true` |

---

## Development

```sh
go test ./...
go vet ./...
go run ./cmd/repo inspect --root .
```

Requires **Go 1.27.5** (see `go.mod`).
Dependencies: `nexssp/flow v0.128.0`, `nexssp/kernel v1.1.1`, `golang.org/x/mod v0.44.0`.

---
