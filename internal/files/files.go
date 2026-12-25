// Package files writes tap's own files: replaced whole, readable only by their owner, and
// changed by one process at a time.
package files

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Locked runs change while holding an exclusive lock kept beside path, creating the directory
// when it is missing. Every tap process that edits path takes the same lock.
func Locked(path string, change func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	return change()
}

// Replace writes data to a new file of mode 0600 and renames it to path, so a reader sees the
// old contents or the new ones and never a part. A symlink at path is replaced, not followed.
func Replace(path string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".tap-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(data); err == nil {
		err = temp.Sync()
	}
	if closed := temp.Close(); err == nil {
		err = closed
	}
	if err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// ReadPrivate reads a file that must be a regular one only its owner can read, since it holds
// credentials or shapes what tap trusts. A missing file gives nil and no error.
func ReadPrivate(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s", path)
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("%s must be a file only you can read: run \"chmod 600 %s\"", path, path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s", path)
	}
	return b, nil
}
