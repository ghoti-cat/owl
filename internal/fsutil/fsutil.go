// Package fsutil provides shared filesystem path containment and atomic write helpers.
package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PathWithinRoot reports whether target lexically equals root or resides inside
// root after filepath.Clean normalization.
func PathWithinRoot(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	cleanRoot := filepath.Clean(root)
	cleanTarget := filepath.Clean(target)
	if cleanRoot == string(filepath.Separator) {
		return strings.HasPrefix(cleanTarget, cleanRoot)
	}
	return cleanTarget == cleanRoot || strings.HasPrefix(cleanTarget, cleanRoot+string(filepath.Separator))
}

// ResolveContainedPathAny checks target against each non-empty root in roots
// and returns the first safely contained resolved path.
func ResolveContainedPathAny(roots []string, target string) (string, error) {
	var lastErr error
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		safePath, err := ResolveContainedPath(root, target)
		if err == nil {
			return safePath, nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", errors.New("no configured storage roots")
}

// ResolveContainedPath ensures target resolves strictly inside root (checking
// both lexical containment and symlink resolution) before any filesystem open,
// read, or delete.
func ResolveContainedPath(root, target string) (string, error) {
	root = strings.TrimSpace(root)
	target = strings.TrimSpace(target)
	if root == "" || target == "" {
		return "", errors.New("empty storage path")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	if err := checkRelativeInside(absRoot, absTarget); err != nil {
		return "", err
	}
	evalRoot, evalErr := filepath.EvalSymlinks(absRoot)
	if evalErr != nil {
		if errors.Is(evalErr, os.ErrNotExist) {
			return absTarget, nil
		}
		return "", evalErr
	}
	if evalTarget, targetErr := filepath.EvalSymlinks(absTarget); targetErr == nil {
		if err := checkRelativeInside(evalRoot, evalTarget); err != nil {
			return "", err
		}
		return evalTarget, nil
	}
	if evalParent, parentErr := filepath.EvalSymlinks(filepath.Dir(absTarget)); parentErr == nil {
		if err := checkRelativeInside(evalRoot, filepath.Join(evalParent, filepath.Base(absTarget))); err != nil {
			return "", err
		}
	}
	return absTarget, nil
}

func checkRelativeInside(base, target string) error {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return err
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return errors.New("path escapes storage root")
	}
	return nil
}

// WriteFileAtomic writes data to a temporary file in path's parent directory,
// fsyncs it, sets perm, and atomically renames it to path.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	cleanPath := filepath.Clean(strings.TrimSpace(path))
	if cleanPath == "" || cleanPath == "." {
		return errors.New("empty destination path")
	}
	dir := filepath.Dir(cleanPath)
	tmp, err := os.CreateTemp(dir, ".owl-tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpPath, cleanPath); err != nil {
		return fmt.Errorf("rename temp file: %w", err)
	}
	cleanup = false
	return nil
}
