// Copy-up implements overlay isolation without mutating the lower tree.
package overlay

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func (l Layers) CopyUp(relative string, truncate bool) error {
	clean, err := cleanRelative(relative)
	if err != nil || clean == "." {
		return syscall.EINVAL
	}
	if l.excluded(clean) {
		return syscall.EPERM
	}
	upperPath := filepath.Join(l.Upper, clean)
	if _, err := os.Lstat(upperPath); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lowerPath := filepath.Join(l.Lower, clean)
	info, err := os.Lstat(lowerPath)
	if err != nil {
		return err
	}
	if err := l.ensureUpperDirectory(filepath.Dir(clean)); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(l.Upper, filepath.Dir(clean), whiteoutPrefix+filepath.Base(clean))); err != nil &&
		!errors.Is(err, os.ErrNotExist) {
		return err
	}

	switch {
	case info.IsDir():
		return os.Mkdir(upperPath, info.Mode().Perm())
	case info.Mode()&os.ModeSymlink != 0:
		if err := validateSymlink(l.Lower, lowerPath); err != nil {
			return err
		}
		target, err := os.Readlink(lowerPath)
		if err != nil {
			return err
		}
		return os.Symlink(target, upperPath)
	case truncate:
		file, err := os.OpenFile(upperPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		if err != nil {
			return err
		}
		return file.Close()
	default:
		return copyRegularFile(lowerPath, upperPath, info)
	}
}

func (l Layers) CopyTreeUp(relative string) error {
	clean, err := cleanRelative(relative)
	if err != nil {
		return err
	}
	info, err := l.Stat(clean)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return l.CopyUp(clean, false)
	}
	return l.copyDirectoryUp(clean)
}

func (l Layers) copyDirectoryUp(relative string) error {
	upperPath := filepath.Join(l.Upper, relative)
	if info, err := os.Lstat(upperPath); err == nil {
		if !info.IsDir() {
			return syscall.ENOTDIR
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lowerPath := filepath.Join(l.Lower, relative)
	info, err := os.Stat(lowerPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(upperPath, info.Mode().Perm()); err != nil {
		return err
	}
	return filepath.WalkDir(lowerPath, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == lowerPath {
			return nil
		}
		subpath, err := filepath.Rel(l.Lower, path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		target := filepath.Join(l.Upper, subpath)
		if entry.IsDir() {
			if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
				return os.Mkdir(target, info.Mode().Perm())
			}
			return nil
		}
		if _, err := os.Lstat(target); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			if err := validateSymlink(l.Lower, path); err != nil {
				return err
			}
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		return copyRegularFile(path, target, info)
	})
}

func (l Layers) ensureUpperDirectory(relative string) error {
	clean, err := cleanRelative(relative)
	if err != nil {
		return err
	}
	if clean == "." {
		return nil
	}
	current := l.Upper
	for _, component := range strings.Split(clean, string(filepath.Separator)) {
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("upper path component %q is not a directory", current)
			}
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Mkdir(current, 0o755); err != nil {
			if errors.Is(err, os.ErrExist) {
				info, statErr := os.Lstat(current)
				if statErr == nil && info.IsDir() {
					continue
				}
			}
			return err
		}
	}
	return nil
}

func (l Layers) clearWhiteout(relative string) error {
	parent := filepath.Dir(relative)
	err := os.Remove(filepath.Join(l.Upper, parent, whiteoutPrefix+filepath.Base(relative)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (l Layers) writeWhiteout(relative string) error {
	parent := filepath.Dir(relative)
	if err := l.ensureUpperDirectory(parent); err != nil {
		return err
	}
	path := filepath.Join(l.Upper, parent, whiteoutPrefix+filepath.Base(relative))
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return file.Close()
}

func (l Layers) removeDestination(relative string) error {
	for _, root := range []string{l.Upper, l.Lower} {
		path := filepath.Join(root, relative)
		info, err := os.Lstat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if info.IsDir() {
			return syscall.EEXIST
		}
	}
	path := filepath.Join(l.Upper, relative)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func copyRegularFile(source, destination string, info os.FileInfo) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()

	temporary, err := os.CreateTemp(filepath.Dir(destination), ".copy-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(info.Mode().Perm()); err != nil {
		temporary.Close()
		return err
	}
	if _, err := io.Copy(temporary, input); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, destination)
}
