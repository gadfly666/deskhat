package tokenstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/gadfly666/deskhat/internal/ui"
)

// File keeps one JSON file per account in Dir. Dir is mode 700 and each
// file mode 600; anything looser, or owned by another user, is refused.
type File struct {
	Dir string
}

// DefaultFileDir is $XDG_DATA_HOME/deskhat/tokens, with XDG_DATA_HOME
// defaulting to ~/.local/share.
func DefaultFileDir() (string, error) {
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		data = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(data, "deskhat", "tokens"), nil
}

// Path is where the account's token file lives.
func (f File) Path(account string) string {
	return filepath.Join(f.Dir, account+".json")
}

func (f File) Get(account string) (Secret, error) {
	if err := checkPrivate(f.Dir, 0o700); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Secret{}, fmt.Errorf("%w for %s in %s", ErrNotFound, account, f.Dir)
		}
		return Secret{}, err
	}
	path := f.Path(account)
	fd, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return Secret{}, fmt.Errorf("%w for %s in %s", ErrNotFound, account, f.Dir)
	}
	if err != nil {
		return Secret{}, err
	}
	defer fd.Close()
	fi, err := fd.Stat()
	if err != nil {
		return Secret{}, err
	}
	if err := checkInfo(path, fi, 0o600); err != nil {
		return Secret{}, err
	}
	b, err := io.ReadAll(io.LimitReader(fd, 1<<20))
	if err != nil {
		return Secret{}, err
	}
	var s Secret
	if err := json.Unmarshal(b, &s); err != nil || s.Token == "" {
		return Secret{}, damaged("token file " + path)
	}
	return s, nil
}

func (f File) Set(account string, s Secret) error {
	if err := f.ensureDir(); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(f.Dir, ".tmp-*") // created mode 600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op once renamed
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), f.Path(account)); err != nil {
		return err
	}
	return syncDir(f.Dir)
}

func (f File) Delete(account string) error {
	err := os.Remove(f.Path(account))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// ensureDir creates Dir mode 700, or checks an existing one.
func (f File) ensureDir() error {
	if err := os.MkdirAll(filepath.Dir(f.Dir), 0o755); err != nil {
		return err
	}
	err := os.Mkdir(f.Dir, 0o700)
	switch {
	case err == nil:
		return os.Chmod(f.Dir, 0o700) // in case the umask took bits away
	case errors.Is(err, fs.ErrExist):
		return checkPrivate(f.Dir, 0o700)
	default:
		return err
	}
}

func checkPrivate(path string, want fs.FileMode) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	return checkInfo(path, fi, want)
}

// checkInfo refuses anything not owned by us, not of the right kind, or
// readable or writable by group or others.
func checkInfo(path string, fi fs.FileInfo, want fs.FileMode) error {
	kind := "token file"
	if want&0o100 != 0 {
		kind = "token folder"
		if !fi.IsDir() {
			return fmt.Errorf("%s %s is not a folder", kind, path)
		}
	} else if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s %s is not a regular file", kind, path)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fixable(nil, fmt.Sprintf("the %s belongs to another user, so deskhat will not read it", kind),
			ui.Path(path)+"\nRemove it, then run "+ui.Code("deskhat setup")+" again.",
			fmt.Sprintf("%s %s is owned by another user; deskhat will not read it. Remove it and run deskhat setup again", kind, path))
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fixable(nil, fmt.Sprintf("the %s is open to other users (mode %o), so deskhat will not use it", kind, fi.Mode().Perm()),
			"Make it yours alone with:\n"+ui.Code(fmt.Sprintf("chmod %o %s", want, shellQuote(path))),
			fmt.Sprintf("%s %s can be accessed by other users (mode %o); deskhat will not use it. Fix it with: chmod %o %s",
				kind, path, fi.Mode().Perm(), want, shellQuote(path)))
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	// Some file systems can't sync a folder; the rename is still done.
	if err := d.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	return nil
}
