// Path handling confines every overlay operation to the configured roots.
package overlay

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	whiteoutPrefix = ".wh."
	opaqueMarker   = ".wh..wh..opq"
)

func cleanRelative(relative string) (string, error) {
	if relative == "" {
		return ".", nil
	}
	clean := filepath.Clean(relative)
	if filepath.IsAbs(clean) {
		return "", fmt.Errorf("overlay path must be relative")
	}
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("overlay path escapes its root")
	}
	return clean, nil
}

func childRelative(parent, name string) (string, error) {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return "", fmt.Errorf("invalid path component %q", name)
	}
	if parent == "." {
		return name, nil
	}
	return filepath.Join(parent, name), nil
}

func joinWithin(root, relative string) (string, error) {
	clean, err := cleanRelative(relative)
	if err != nil {
		return "", err
	}
	path := filepath.Join(root, clean)
	within, err := filepath.Rel(root, path)
	if err != nil {
		return "", err
	}
	if within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes root", relative)
	}
	return path, nil
}

func validateSymlink(root, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	target, err := os.Readlink(path)
	if err != nil {
		return err
	}
	if filepath.IsAbs(target) {
		return fmt.Errorf("absolute symlink %q is not allowed", path)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(path), target))
	within, err := filepath.Rel(root, resolved)
	if err != nil {
		return err
	}
	if within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) {
		return fmt.Errorf("symlink %q escapes the lower root", path)
	}
	if err := validateResolvedPath(root, resolved); err != nil {
		return fmt.Errorf("symlink %q: %w", path, err)
	}
	return nil
}

func validateResolvedPath(root, path string) error {
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		return ensureWithin(root, resolved)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	parent := filepath.Dir(path)
	for {
		resolvedParent, parentErr := filepath.EvalSymlinks(parent)
		if parentErr == nil {
			return ensureWithin(root, resolvedParent)
		}
		if !errors.Is(parentErr, os.ErrNotExist) {
			return parentErr
		}
		next := filepath.Dir(parent)
		if next == parent {
			return nil
		}
		parent = next
	}
}

func ensureWithin(root, path string) error {
	within, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}
	if within == ".." || strings.HasPrefix(within, ".."+string(filepath.Separator)) {
		return fmt.Errorf("resolved path escapes the lower root")
	}
	return nil
}
