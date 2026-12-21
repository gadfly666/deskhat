package tokenstore

import (
	"errors"
	"io/fs"
	"os"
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
