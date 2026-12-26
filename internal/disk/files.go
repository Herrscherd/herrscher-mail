package disk

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

// DirMode is the permission of the directories the store creates.
const DirMode = 0o700

// ErrCorrupt reports a stored file that is not readable JSON.
var ErrCorrupt = errors.New("a stored file is not readable JSON")

// Files holds the file operations of the store, replaceable so that a test can make them fail.
type Files struct {
	Rename        func(oldpath, newpath string) error
	Remove        func(path string) error
	RemoveTree    func(path string) error
	SyncDirectory func(dir string) error
}

// OSFiles returns the file operations of the operating system.
func OSFiles() Files {
	return Files{Rename: os.Rename, Remove: os.Remove, RemoveTree: os.RemoveAll, SyncDirectory: syncDir}
}

// RemoveFile removes a file of the store, an absent file is not an error.
func (s *Store) RemoveFile(name string) error {
	err := s.files.Remove(filepath.Join(s.root, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// RemoveTree removes a directory tree through the injected operation.
func (s *Store) RemoveTree(path string) error {
	return s.files.RemoveTree(path)
}

// FileExists reports whether a file of the store exists.
func (s *Store) FileExists(name string) (bool, error) {
	_, err := os.Stat(filepath.Join(s.root, name))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// WriteJSON replaces a file of the store atomically with the JSON of value.
func (s *Store) WriteJSON(name string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	target := filepath.Join(s.root, name)
	temporary, err := os.CreateTemp(filepath.Dir(target), ".write-*")
	if err != nil {
		return err
	}
	if _, err := temporary.Write(raw); err != nil {
		return errors.Join(err, CloseAndRemove(temporary))
	}
	if err := temporary.Sync(); err != nil {
		return errors.Join(err, CloseAndRemove(temporary))
	}
	if err := temporary.Close(); err != nil {
		return errors.Join(err, os.Remove(temporary.Name()))
	}
	if err := s.files.Rename(temporary.Name(), target); err != nil {
		return errors.Join(err, os.Remove(temporary.Name()))
	}
	return s.files.SyncDirectory(filepath.Dir(target))
}

// ReadJSON decodes a file of the store into the given value, and reports whether the file exists.
func (s *Store) ReadJSON(name string, into any) (bool, error) {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return false, err
	}
	raw, readErr := root.ReadFile(name)
	closeErr := root.Close()
	if errors.Is(readErr, os.ErrNotExist) {
		return false, nil
	}
	if err := errors.Join(readErr, closeErr); err != nil {
		return false, err
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return true, ErrCorrupt
	}
	return true, nil
}

func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	handle, err := root.Open(".")
	if err != nil {
		return errors.Join(err, root.Close())
	}
	return errors.Join(handle.Sync(), handle.Close(), root.Close())
}

// CloseAndRemove closes a temporary file and removes it.
func CloseAndRemove(file *os.File) error {
	closeErr := file.Close()
	return errors.Join(closeErr, os.Remove(file.Name()))
}
