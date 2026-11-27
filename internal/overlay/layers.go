// Package overlay combines a read-only lower tree with an agent-local upper tree.
package overlay

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

type Entry struct {
	Name    string
	Mode    os.FileMode
	Size    int64
	ModTime int64
	Upper   bool
}

type Layers struct {
	Lower    string
	Upper    string
	Excluded []string
}

func New(lower, upper string) (Layers, error) {
	resolvedLower, err := filepath.EvalSymlinks(lower)
	if err != nil {
		return Layers{}, fmt.Errorf("resolve lower directory: %w", err)
	}
	resolvedLower, err = filepath.Abs(resolvedLower)
	if err != nil {
		return Layers{}, fmt.Errorf("resolve absolute lower directory: %w", err)
	}
	info, err := os.Stat(resolvedLower)
	if err != nil {
		return Layers{}, fmt.Errorf("stat lower directory: %w", err)
	}
	if !info.IsDir() {
		return Layers{}, fmt.Errorf("lower path is not a directory")
	}
	resolvedUpper, err := filepath.Abs(upper)
	if err != nil {
		return Layers{}, fmt.Errorf("resolve absolute upper directory: %w", err)
	}
	if err := os.MkdirAll(resolvedUpper, 0o755); err != nil {
		return Layers{}, fmt.Errorf("create upper directory: %w", err)
	}
	return Layers{Lower: resolvedLower, Upper: resolvedUpper}, nil
}

func (l Layers) Stat(relative string) (os.FileInfo, error) {
	clean, err := cleanRelative(relative)
	if err != nil {
		return nil, err
	}
	if l.excluded(clean) {
		return nil, os.ErrNotExist
	}
	if hidden, err := l.hidden(clean); err != nil {
		return nil, err
	} else if hidden {
		return nil, os.ErrNotExist
	}
	upperPath, err := joinWithin(l.Upper, clean)
	if err != nil {
		return nil, err
	}
	if info, err := os.Lstat(upperPath); err == nil {
		return info, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	lowerPath, err := joinWithin(l.Lower, clean)
	if err != nil {
		return nil, err
	}
	if err := validateSymlink(l.Lower, lowerPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return os.Lstat(lowerPath)
}

func (l Layers) LinkTarget(relative string) (string, error) {
	clean, err := cleanRelative(relative)
	if err != nil {
		return "", err
	}
	if l.excluded(clean) {
		return "", os.ErrNotExist
	}
	upperPath := filepath.Join(l.Upper, clean)
	if info, err := os.Lstat(upperPath); err == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			return "", syscall.EINVAL
		}
		return os.Readlink(upperPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	lowerPath := filepath.Join(l.Lower, clean)
	if err := validateSymlink(l.Lower, lowerPath); err != nil {
		return "", err
	}
	return os.Readlink(lowerPath)
}

func (l Layers) ReadDir(relative string) ([]Entry, error) {
	clean, err := cleanRelative(relative)
	if err != nil {
		return nil, err
	}
	info, err := l.Stat(clean)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, syscall.ENOTDIR
	}

	upperDir, err := joinWithin(l.Upper, clean)
	if err != nil {
		return nil, err
	}
	lowerDir, err := joinWithin(l.Lower, clean)
	if err != nil {
		return nil, err
	}
	entries, err := l.mergeDirectories(clean, lowerDir, upperDir)
	if err != nil {
		return nil, err
	}
	filtered := entries[:0]
	for _, entry := range entries {
		relative := entry.Name
		if clean != "." {
			relative = filepath.Join(clean, entry.Name)
		}
		if !l.excluded(relative) {
			filtered = append(filtered, entry)
		}
	}
	return filtered, nil
}

func (l Layers) Open(relative string, flags int) (*os.File, error) {
	clean, err := cleanRelative(relative)
	if err != nil {
		return nil, err
	}
	info, err := l.Stat(clean)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, syscall.EISDIR
	}

	write := flags&(os.O_WRONLY|os.O_RDWR|os.O_APPEND|os.O_CREATE|os.O_TRUNC) != 0
	if write {
		if err := l.CopyUp(clean, flags&os.O_TRUNC != 0); err != nil {
			return nil, err
		}
		return os.OpenFile(filepath.Join(l.Upper, clean), flags, 0o644)
	}

	path := filepath.Join(l.Lower, clean)
	if _, err := os.Lstat(filepath.Join(l.Upper, clean)); err == nil {
		path = filepath.Join(l.Upper, clean)
	}
	return os.OpenFile(path, flags, 0)
}

func (l Layers) Create(parent, name string, flags int, mode uint32) (*os.File, error) {
	parent, err := cleanRelative(parent)
	if err != nil {
		return nil, err
	}
	relative, err := childRelative(parent, name)
	if err != nil {
		return nil, err
	}
	if l.excluded(relative) {
		return nil, syscall.EPERM
	}
	if flags&os.O_EXCL != 0 {
		if _, err := l.Stat(relative); err == nil {
			return nil, os.ErrExist
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if err := l.ensureUpperDirectory(parent); err != nil {
		return nil, err
	}
	if err := l.clearWhiteout(relative); err != nil {
		return nil, err
	}
	path, err := joinWithin(l.Upper, relative)
	if err != nil {
		return nil, err
	}
	return os.OpenFile(path, flags, os.FileMode(mode).Perm())
}

func (l Layers) Mkdir(parent, name string, mode uint32) error {
	parent, err := cleanRelative(parent)
	if err != nil {
		return err
	}
	relative, err := childRelative(parent, name)
	if err != nil {
		return err
	}
	if l.excluded(relative) {
		return syscall.EPERM
	}
	if _, err := l.Stat(relative); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := l.ensureUpperDirectory(parent); err != nil {
		return err
	}
	if err := l.clearWhiteout(relative); err != nil {
		return err
	}
	return os.Mkdir(filepath.Join(l.Upper, relative), os.FileMode(mode).Perm())
}

func (l Layers) RemoveFile(relative string) error {
	clean, err := cleanRelative(relative)
	if err != nil || clean == "." {
		return syscall.EINVAL
	}
	if l.excluded(clean) {
		return syscall.ENOENT
	}
	upperPath := filepath.Join(l.Upper, clean)
	removedUpper := false
	if info, err := os.Lstat(upperPath); err == nil {
		if info.IsDir() {
			return syscall.EISDIR
		}
		if err := os.Remove(upperPath); err != nil {
			return err
		}
		removedUpper = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lowerPath := filepath.Join(l.Lower, clean)
	if _, err := os.Lstat(lowerPath); err == nil {
		return l.writeWhiteout(clean)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if removedUpper {
		return nil
	}
	return os.ErrNotExist
}

func (l Layers) RemoveDir(relative string) error {
	clean, err := cleanRelative(relative)
	if err != nil || clean == "." {
		return syscall.EINVAL
	}
	if l.excluded(clean) {
		return syscall.ENOENT
	}
	entries, err := l.ReadDir(clean)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return syscall.ENOTEMPTY
	}
	upperPath := filepath.Join(l.Upper, clean)
	if info, err := os.Lstat(upperPath); err == nil {
		if !info.IsDir() {
			return syscall.ENOTDIR
		}
		if err := os.Remove(upperPath); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lowerPath := filepath.Join(l.Lower, clean)
	if _, err := os.Lstat(lowerPath); err == nil {
		return l.writeWhiteout(clean)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (l Layers) Rename(oldRelative, newParent, newName string, flags uint32) error {
	oldRelative, err := cleanRelative(oldRelative)
	if err != nil || oldRelative == "." {
		return syscall.EINVAL
	}
	newParent, err = cleanRelative(newParent)
	if err != nil {
		return err
	}
	newRelative, err := childRelative(newParent, newName)
	if err != nil {
		return err
	}
	if l.excluded(oldRelative) || l.excluded(newRelative) {
		return syscall.EPERM
	}
	if oldRelative == newRelative {
		return nil
	}
	swap := flags&unix.RENAME_SWAP != 0
	exclusive := flags&unix.RENAME_EXCL != 0
	if swap && exclusive {
		return syscall.EINVAL
	}
	if err := l.CopyTreeUp(oldRelative); err != nil {
		return err
	}
	if err := l.ensureUpperDirectory(newParent); err != nil {
		return err
	}
	if exclusive {
		if _, err := l.Stat(newRelative); err == nil {
			return os.ErrExist
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if swap {
		if _, err := l.Stat(newRelative); err != nil {
			return err
		}
		if err := l.CopyTreeUp(newRelative); err != nil {
			return err
		}
	} else if !exclusive {
		if err := l.removeDestination(newRelative); err != nil {
			return err
		}
	}
	oldUpper := filepath.Join(l.Upper, oldRelative)
	newUpper := filepath.Join(l.Upper, newRelative)
	if flags == 0 {
		err = os.Rename(oldUpper, newUpper)
	} else {
		err = unix.RenamexNp(oldUpper, newUpper, flags)
	}
	if err != nil {
		return err
	}
	if err := l.clearWhiteout(newRelative); err != nil {
		return err
	}
	if swap {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(l.Lower, oldRelative)); err == nil {
		return l.writeWhiteout(oldRelative)
	}
	return nil
}

func (l Layers) excluded(relative string) bool {
	clean := filepath.Clean(relative)
	for _, excluded := range l.Excluded {
		excluded = filepath.Clean(excluded)
		if excluded == "." || clean == excluded || strings.HasPrefix(clean, excluded+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (l Layers) hidden(relative string) (bool, error) {
	if relative == "." {
		return false, nil
	}
	parts := strings.Split(relative, string(filepath.Separator))
	for index := 1; index <= len(parts); index++ {
		parent := filepath.Join(parts[:index-1]...)
		if parent == "" {
			parent = "."
		}
		marker := filepath.Join(l.Upper, parent, whiteoutPrefix+parts[index-1])
		if _, err := os.Lstat(marker); err == nil {
			return true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

func (l Layers) mergeDirectories(relative, lowerDir, upperDir string) ([]Entry, error) {
	merged := make(map[string]Entry)
	if err := l.readEntries(relative, lowerDir, false, merged); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	if _, err := os.Lstat(filepath.Join(upperDir, opaqueMarker)); err == nil {
		clear(merged)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := l.readEntries(relative, upperDir, true, merged); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	upperEntries, err := os.ReadDir(upperDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, entry := range upperEntries {
		if strings.HasPrefix(entry.Name(), whiteoutPrefix) {
			delete(merged, strings.TrimPrefix(entry.Name(), whiteoutPrefix))
		}
	}

	result := make([]Entry, 0, len(merged))
	for _, entry := range merged {
		result = append(result, entry)
	}
	sortEntries(result)
	return result, nil
}

func (l Layers) readEntries(relative, directory string, upper bool, result map[string]Entry) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), whiteoutPrefix) {
			continue
		}
		entryPath := entry.Name()
		if relative != "." {
			entryPath = filepath.Join(relative, entry.Name())
		}
		if l.excluded(entryPath) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		result[entry.Name()] = Entry{
			Name:    entry.Name(),
			Mode:    info.Mode(),
			Size:    info.Size(),
			ModTime: info.ModTime().UnixNano(),
			Upper:   upper,
		}
	}
	return nil
}

func sortEntries(entries []Entry) {
	for index := 1; index < len(entries); index++ {
		for cursor := index; cursor > 0 && entries[cursor].Name < entries[cursor-1].Name; cursor-- {
			entries[cursor], entries[cursor-1] = entries[cursor-1], entries[cursor]
		}
	}
}
