package repo

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var remoteCacheDirName = regexp.MustCompile(`^([0-9a-f]{40})(-[0-9a-f]{16})?$`)

// RemoteCacheEntry describes one immutable materialized snapshot.
type RemoteCacheEntry struct {
	Directory  string    `json:"directory"`
	Commit     string    `json:"commit"`
	Repository string    `json:"repository"`
	SizeBytes  int64     `json:"size_bytes"`
	Files      int       `json:"files"`
	Modified   time.Time `json:"modified"`
}

// RemoteCacheInventory is the current cache root and its entries.
type RemoteCacheInventory struct {
	Root       string             `json:"root"`
	Entries    []RemoteCacheEntry `json:"entries"`
	TotalBytes int64              `json:"total_bytes"`
}

// RemoteCachePruneRequest selects snapshots to remove. DryRun reports without
// deleting. All must be explicit for an unfiltered destructive prune.
type RemoteCachePruneRequest struct {
	Repository    string `json:"repository,omitempty"`
	Commit        string `json:"commit,omitempty"`
	OlderThanDays int    `json:"older_than_days,omitempty"`
	All           bool   `json:"all,omitempty"`
	DryRun        bool   `json:"dry_run,omitempty"`
}

// RemoteCachePruneResult reports matched and removed snapshots.
type RemoteCachePruneResult struct {
	Root    string             `json:"root"`
	Matched []RemoteCacheEntry `json:"matched"`
	Removed []string           `json:"removed"`
	Bytes   int64              `json:"bytes"`
	DryRun  bool               `json:"dry_run"`
}

// RemoteCacheRoot returns the active remote snapshot cache directory.
func RemoteCacheRoot() string { return remoteCacheRoot() }

// ListRemoteCache inventories valid commit-keyed snapshot directories.
func ListRemoteCache() (RemoteCacheInventory, error) {
	root := remoteCacheRoot()
	inventory := RemoteCacheInventory{Root: root, Entries: []RemoteCacheEntry{}}
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return inventory, nil
	}
	if err != nil {
		return inventory, fmt.Errorf("list remote cache: %w", err)
	}
	for _, item := range entries {
		if !item.IsDir() {
			continue
		}
		entry, ok := describeRemoteCacheEntry(root, item.Name())
		if !ok {
			continue
		}
		inventory.Entries = append(inventory.Entries, entry)
		inventory.TotalBytes += entry.SizeBytes
	}
	return inventory, nil
}

func describeRemoteCacheEntry(root, name string) (RemoteCacheEntry, bool) {
	match := remoteCacheDirName.FindStringSubmatch(name)
	if match == nil {
		return RemoteCacheEntry{}, false
	}
	directory := filepath.Join(root, name)
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		return RemoteCacheEntry{}, false
	}
	entry := RemoteCacheEntry{
		Directory: name, Commit: match[1], Repository: readCachedRepository(directory),
		Modified: info.ModTime(),
	}
	err = filepath.WalkDir(directory, func(path string, item os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if item.IsDir() {
			return nil
		}
		info, infoErr := item.Info()
		if infoErr != nil {
			return infoErr
		}
		entry.SizeBytes += info.Size()
		entry.Files++
		if info.ModTime().After(entry.Modified) {
			entry.Modified = info.ModTime()
		}
		return nil
	})
	return entry, err == nil
}

func readCachedRepository(directory string) string {
	data, err := os.ReadFile(filepath.Join(directory, ".git", "config"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if value, ok := strings.CutPrefix(line, "url ="); ok {
			return normalizeRemoteCacheRepository(value)
		}
	}
	return ""
}

func normalizeRemoteCacheRepository(raw string) string {
	raw = strings.TrimSpace(raw)
	for _, prefix := range []string{"https://github.com/", "ssh://git@github.com/", "git@github.com:"} {
		raw = strings.TrimPrefix(raw, prefix)
	}
	raw = strings.TrimSuffix(strings.TrimSuffix(raw, "/"), ".git")
	return strings.ToLower(raw)
}

// PruneRemoteCache removes matching snapshots after validation. DryRun never
// deletes and allows an empty filter to preview the full cache.
func PruneRemoteCache(req RemoteCachePruneRequest, now time.Time) (RemoteCachePruneResult, error) {
	if req.OlderThanDays < 0 {
		return RemoteCachePruneResult{}, fmt.Errorf("remote cache prune: older_than_days must be non-negative")
	}
	if of := strings.TrimSpace(req.Repository); of != "" {
		req.Repository = normalizeRemoteCacheRepository(of)
	}
	if req.Commit != "" && !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(strings.ToLower(req.Commit)) {
		return RemoteCachePruneResult{}, fmt.Errorf("remote cache prune: commit must be a full 40-character SHA")
	}
	filtered := req.Repository != "" || req.Commit != "" || req.OlderThanDays > 0
	if !filtered && !req.All && !req.DryRun {
		return RemoteCachePruneResult{}, fmt.Errorf("remote cache prune: specify repository, commit, older_than_days, or all=true")
	}
	inventory, err := ListRemoteCache()
	if err != nil {
		return RemoteCachePruneResult{}, err
	}
	result := RemoteCachePruneResult{Root: inventory.Root, Matched: []RemoteCacheEntry{}, Removed: []string{}, DryRun: req.DryRun}
	for _, entry := range inventory.Entries {
		if req.Repository != "" && !strings.EqualFold(entry.Repository, req.Repository) {
			continue
		}
		if req.Commit != "" && !strings.EqualFold(entry.Commit, req.Commit) {
			continue
		}
		if req.OlderThanDays > 0 && now.Sub(entry.Modified) < time.Duration(req.OlderThanDays)*24*time.Hour {
			continue
		}
		result.Matched = append(result.Matched, entry)
		result.Bytes += entry.SizeBytes
		if req.DryRun {
			continue
		}
		if err := removeCachedDirectory(inventory.Root, entry.Directory); err != nil {
			return result, err
		}
		result.Removed = append(result.Removed, entry.Directory)
	}
	return result, nil
}

func removeCachedDirectory(root, name string) error {
	if !remoteCacheDirName.MatchString(name) {
		return fmt.Errorf("remote cache prune: refusing unrecognized directory %q", name)
	}
	target := filepath.Join(root, name)
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("remote cache prune: unsafe target %q", target)
	}
	if err := os.RemoveAll(target); err != nil {
		return fmt.Errorf("remote cache prune: remove %s: %w", name, err)
	}
	return nil
}
