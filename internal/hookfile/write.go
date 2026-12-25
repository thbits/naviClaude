package hookfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// WriteFile replaces the file at path in one step, so a crash or a full disk leaves the old
// one. A symlink stays a symlink and an existing file keeps its mode; perm is for a new one.
func WriteFile(path string, data []byte, perm os.FileMode) error {
	return writeFile(path, data, perm, func() error { return nil })
}

// writeFile is WriteFile with a last check: an error from ready leaves the file as it is.
func writeFile(path string, data []byte, perm os.FileMode, ready func() error) (err error) {
	path = resolveLink(path)
	exists := false
	if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
		fi, serr := f.Stat()
		f.Close()
		if serr != nil {
			return serr
		}
		exists, perm = true, fi.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err // a read-only file is not ours to replace, although a rename could
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// The name must not end in .ts: Pi loads every such file in the extension's directory.
	name := filepath.Join(filepath.Dir(path), fmt.Sprintf(".%s-%d-%d.tmp", filepath.Base(path), os.Getpid(), time.Now().UnixNano()))
	tmp, err := createTemp(name, perm)
	if exists && (errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EROFS)) {
		// The file is writable although its directory is not, as with a mount in a container.
		if err := ready(); err != nil {
			return err
		}
		return os.WriteFile(path, data, perm)
	}
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			_ = os.Remove(name)
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if exists { // the umask applied to perm above
		if err = tmp.Chmod(perm); err != nil {
			return err
		}
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = ready(); err != nil {
		return err
	}
	err = rename(name, path)
	if exists && (errors.Is(err, syscall.EBUSY) || errors.Is(err, syscall.EXDEV)) {
		// A file mounted on its own, as dev containers do with settings, cannot be replaced.
		_ = os.Remove(name)
		return os.WriteFile(path, data, perm)
	}
	if err != nil {
		return err
	}
	// Persist the rename itself; best effort, as not every filesystem allows it.
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// rename is os.Rename; tests make it fail as on a mounted file.
var rename = os.Rename

// createTemp opens a new file at name; tests make it fail as on a full disk.
var createTemp = func(name string, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
}

// resolveLink follows path to the file it names, also when that file does not exist yet.
func resolveLink(path string) string {
	for range 40 { // the usual limit on nested links
		if real, err := filepath.EvalSymlinks(path); err == nil {
			return real
		}
		link, err := os.Readlink(path)
		if err != nil {
			return path
		}
		if !filepath.IsAbs(link) {
			dir := filepath.Dir(path)
			if real, err := filepath.EvalSymlinks(dir); err == nil {
				dir = real // ".." in the link counts from the real directory
			}
			link = filepath.Join(dir, link)
		}
		path = link
	}
	return path
}

// Backup stores data under name in the state dir, readable by the user alone: settings may hold keys.
func Backup(name string, data []byte) error {
	path := filepath.Join(StateDir(), name)
	if err := os.Chmod(path, 0o600); err != nil && !os.IsNotExist(err) {
		return err
	}
	return WriteFile(path, data, 0o600)
}

// RemoveEmptyDir removes dir if it is a real directory with nothing in it.
func RemoveEmptyDir(dir string) {
	if fi, err := os.Lstat(dir); err == nil && fi.IsDir() {
		_ = os.Remove(dir)
	}
}
