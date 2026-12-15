package handler

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type FilesystemHandler struct {
	allowedDirs []string
}

func NewFilesystemHandler(allowedDirs []string) (*FilesystemHandler, error) {
	// Normalize and validate directories
	normalized := make([]string, 0, len(allowedDirs))
	for _, dir := range allowedDirs {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve path %s: %w", dir, err)
		}

		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf(
				"failed to access directory %s: %w",
				abs,
				err,
			)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("path is not a directory: %s", abs)
		}

		// Ensure the path ends with a separator to prevent prefix matching issues
		// For example, /tmp/foo should not match /tmp/foobar
		cleanPath := filepath.Clean(abs)
		if !strings.HasSuffix(cleanPath, string(filepath.Separator)) {
			cleanPath = cleanPath + string(filepath.Separator)
		}
		normalized = append(normalized, cleanPath)

		// Also register the symlink-resolved path. The allowed directory and
		// its resolved target are the same directory, but paths derived from
		// a resolved root (search traversal results, resource URIs) would not
		// match the unresolved literal prefix otherwise. This is consistent
		// with treating symlinks as user grants.
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			resolvedClean := filepath.Clean(resolved)
			if !strings.HasSuffix(resolvedClean, string(filepath.Separator)) {
				resolvedClean = resolvedClean + string(filepath.Separator)
			}
			if !slices.Contains(normalized, resolvedClean) {
				normalized = append(normalized, resolvedClean)
			}
		}
	}
	return &FilesystemHandler{
		allowedDirs: normalized,
	}, nil
}

// pathToResourceURI converts a file path to a resource URI
func pathToResourceURI(path string) string {
	return "file://" + path
}
