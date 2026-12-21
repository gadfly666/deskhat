package tokenstore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"time"
)

// Stores finds an account's token where it lives: in exactly one place, and
// the file's existence is the record. Lookup reads the file if there is one,
// otherwise the OS store.
type Stores struct {
	File File
	OS   OSStore // nil when this system has none
	// NoOS explains a nil OS.
	NoOS error
}

// Open returns the file store and this system's OS store.
func Open(timeout time.Duration) (Stores, error) {
	dir, err := DefaultFileDir()
	if err != nil {
		return Stores{}, err
	}
	s := Stores{File: File{Dir: dir}}
	s.OS, s.NoOS = NewOS(timeout)
	return s, nil
}

// InFile reports whether the account's token lives in a file. A file
// deskhat may not read still counts, so Get reports what is wrong with it.
func (s Stores) InFile(account string) bool {
	_, err := os.Lstat(s.File.Path(account))
	return !errors.Is(err, fs.ErrNotExist)
}

// Get reads the account's token from wherever it lives, and says where:
// "file", "keychain" or "secret-service".
func (s Stores) Get(account string) (Secret, string, error) {
	if s.InFile(account) {
		sec, err := s.File.Get(account)
		return sec, "file", err
	}
	if s.OS == nil {
		return Secret{}, "", because(ErrNotFound, "no token stored for %s: there is no token file, and %v", account, s.NoOS)
	}
	if err := s.OS.Check(); err != nil {
		if errors.Is(err, ErrUnavailable) {
			return Secret{}, "", because(ErrNotFound, "no token file for %s, and %v", account, err)
		}
		return Secret{}, "", err
	}
	sec, err := s.OS.Get(account)
	return sec, s.OS.Kind(), err
}

// Put writes the account's secret back to where it was read from: "file",
// or the OS store's kind. One write replaces the whole value.
func (s Stores) Put(where, account string, sec Secret) error {
	if where == "file" {
		return s.File.Set(account, sec)
	}
	if s.OS == nil || s.OS.Kind() != where {
		return fmt.Errorf("no %s token store here", where)
	}
	return s.OS.Set(account, sec)
}

// Writable reports why the store at where can't be written now, if so.
func (s Stores) Writable(where string) error {
	if where == "file" {
		if err := syscall.Access(s.File.Dir, 2 /* W_OK */); err != nil {
			return fmt.Errorf("the token folder %s is not writable: %w", s.File.Dir, err)
		}
		return nil
	}
	if s.OS == nil {
		return s.NoOS
	}
	return s.OS.Check()
}
