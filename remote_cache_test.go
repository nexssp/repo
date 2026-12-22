package repo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRemoteCacheListAndPrune(t *testing.T) {
	root := t.TempDir()
	t.Setenv("NEXSS_REPO_CACHE_DIR", root)
	first := strings.Repeat("a", 40)
	second := strings.Repeat("b", 40)
	for _, commit := range []string{first, second} {
		dir := filepath.Join(root, commit)
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("[remote \"origin\"]\n\turl = https://github.com/acme/widget.git\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("content"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := filepath.WalkDir(filepath.Join(root, first), func(path string, item os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		return os.Chtimes(path, old, old)
	}); err != nil {
		t.Fatal(err)
	}
	inventory, err := ListRemoteCache()
	if err != nil || len(inventory.Entries) != 2 || inventory.TotalBytes == 0 {
		t.Fatalf("inventory = %#v, err = %v", inventory, err)
	}
	for _, entry := range inventory.Entries {
		if entry.Repository != "acme/widget" {
			t.Fatalf("repository = %q", entry.Repository)
		}
	}
	if _, err := PruneRemoteCache(RemoteCachePruneRequest{}, time.Now()); err == nil {
		t.Fatal("unfiltered destructive prune was accepted")
	}
	preview, err := PruneRemoteCache(RemoteCachePruneRequest{Repository: "acme/widget", DryRun: true}, time.Now())
	if err != nil || len(preview.Matched) != 2 || len(preview.Removed) != 0 {
		t.Fatalf("preview = %#v, err = %v", preview, err)
	}
	pruned, err := PruneRemoteCache(RemoteCachePruneRequest{Repository: "acme/widget", OlderThanDays: 1}, time.Now())
	if err != nil || len(pruned.Removed) != 1 || pruned.Removed[0] != first {
		t.Fatalf("pruned = %#v, err = %v", pruned, err)
	}
	inventory, err = ListRemoteCache()
	if err != nil || len(inventory.Entries) != 1 || inventory.Entries[0].Commit != second {
		t.Fatalf("remaining inventory = %#v, err = %v", inventory, err)
	}
}
