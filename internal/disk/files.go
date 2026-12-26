package disk

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	dirMode  = 0o700
	fileMode = 0o600
)

// ErrCorrupt reports a stored file that is not readable JSON.
var ErrCorrupt = errors.New("a stored file is not readable JSON")

// File is an open file of the store, as Files.Create returns it.
type File interface {
	Write(p []byte) (int, error)
	Sync() error
	Close() error
}

// Files holds the file operations of the store, replaceable so that a test can make them fail. Every name is relative to the root.
type Files struct {
	Create        func(root *os.Root, name string) (File, error)
	Rename        func(root *os.Root, oldname, newname string) error
	Remove        func(root *os.Root, name string) error
	RemoveTree    func(root *os.Root, name string) error
	SyncDirectory func(root *os.Root, dir string) error
}

// OSFiles returns the file operations of the operating system, each confined to the root it is given.
func OSFiles() Files {
	return Files{Create: createExclusive, Rename: renameWithin, Remove: removeWithin, RemoveTree: removeTreeWithin, SyncDirectory: syncDirectory}
}

func createExclusive(root *os.Root, name string) (File, error) {
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return nil, err
	}
	return file, nil
}

func renameWithin(root *os.Root, oldname, newname string) error {
	return root.Rename(oldname, newname)
}

func removeWithin(root *os.Root, name string) error {
	return root.Remove(name)
}

func removeTreeWithin(root *os.Root, name string) error {
	return root.RemoveAll(name)
}

func syncDirectory(root *os.Root, dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	handle, err := root.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(handle.Sync(), handle.Close())
}

func restrict(root *os.Root, dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	return root.Chmod(dir, dirMode)
}

func (s *Store) withRoot(operate func(*os.Root) error) error {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return err
	}
	return errors.Join(operate(root), root.Close())
}

func (s *Store) withRootIfPresent(operate func(*os.Root) error) error {
	root, err := os.OpenRoot(s.root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.Join(operate(root), root.Close())
}

func (s *Store) withDir(relative string, operate func(*os.Root) error) error {
	if err := os.MkdirAll(s.root, dirMode); err != nil {
		return err
	}
	return s.withRoot(func(root *os.Root) error {
		if err := prepareDirs(root, relative); err != nil {
			return err
		}
		return operate(root)
	})
}

func prepareDirs(root *os.Root, relative string) error {
	if err := restrict(root, "."); err != nil {
		return err
	}
	for _, dir := range dirChain(relative) {
		if err := makeDir(root, dir); err != nil {
			return err
		}
	}
	return nil
}

func dirChain(relative string) []string {
	var chain []string
	current := ""
	for part := range strings.SplitSeq(relative, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		chain = append(chain, current)
	}
	return chain
}

func makeDir(root *os.Root, dir string) error {
	if err := root.Mkdir(dir, dirMode); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return restrict(root, dir)
}

func entriesOf(root *os.Root, dir string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return entries, err
}

func (s *Store) listDir(dir string) ([]fs.DirEntry, error) {
	var entries []fs.DirEntry
	err := s.withRootIfPresent(func(root *os.Root) error {
		var listErr error
		entries, listErr = entriesOf(root, dir)
		return listErr
	})
	return entries, err
}

func (s *Store) removeIfPresent(root *os.Root, name string) error {
	err := s.files.Remove(root, name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// RemoveFile removes a file of the store, an absent file is not an error.
func (s *Store) RemoveFile(name string) error {
	return s.withRootIfPresent(func(root *os.Root) error {
		return s.removeIfPresent(root, name)
	})
}

func (s *Store) fileExists(name string) (bool, error) {
	exists := false
	err := s.withRootIfPresent(func(root *os.Root) error {
		_, statErr := root.Stat(name)
		if errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
		exists = statErr == nil
		return statErr
	})
	return exists, err
}

// WriteJSON replaces a file of the store atomically with the JSON of value, creating and tightening its folders.
func (s *Store) WriteJSON(name string, value any) error {
	return s.withDir(filepath.Dir(name), func(root *os.Root) error {
		return s.replaceJSON(root, name, value)
	})
}

func (s *Store) replaceJSON(root *os.Root, name string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.replaceFile(root, name, raw)
}

func (s *Store) replaceFile(root *os.Root, name string, raw []byte) error {
	dir := filepath.Dir(name)
	temporary := filepath.Join(dir, filepath.Base(name)+"."+rand.Text()+".tmp")
	file, err := s.files.Create(root, temporary)
	if err != nil {
		return err
	}
	failure := errors.Join(writeAndSync(file, raw), file.Close())
	if failure == nil {
		failure = s.files.Rename(root, temporary, name)
	}
	if failure != nil {
		return errors.Join(failure, s.removeIfPresent(root, temporary))
	}
	return s.files.SyncDirectory(root, dir)
}

func writeAndSync(file File, raw []byte) error {
	if _, err := file.Write(raw); err != nil {
		return err
	}
	return file.Sync()
}

// ReadJSON decodes a file of the store into the given value, and reports whether the file exists. Reading creates nothing.
func (s *Store) ReadJSON(name string, into any) (bool, error) {
	var raw []byte
	found := false
	err := s.withRootIfPresent(func(root *os.Root) error {
		content, readErr := root.ReadFile(name)
		if errors.Is(readErr, os.ErrNotExist) {
			return nil
		}
		raw, found = content, readErr == nil
		return readErr
	})
	if err != nil || !found {
		return false, err
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return true, ErrCorrupt
	}
	return true, nil
}
