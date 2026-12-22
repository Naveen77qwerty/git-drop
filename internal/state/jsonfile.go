// Package state persists git-drop's mutable data (ledger, registry, recovery
// records) as versioned JSON with atomic replacement and cross-process locking.
package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// ReadJSON decodes the JSON document at path into dst.
//
// Unknown fields are tolerated: schema-version checks belong to the store, so
// a file written by a newer version is reported as such rather than as a
// field error. Errors name the operation and path but never echo contents.
// A missing file returns an error satisfying errors.Is(err, fs.ErrNotExist).
func ReadJSON(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return opError("read", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(dst); err != nil {
		return opError("read", path, fmt.Errorf("invalid JSON: %w", err))
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return opError("read", path, errors.New("invalid JSON: trailing data after the document"))
	}
	return nil
}

// WriteJSONAtomic replaces the file at path with the JSON encoding of value.
//
// The document is indented and ends with a newline. It is written to a
// temporary file in the same directory with the exact permissions in mode,
// synced, then renamed over path, and the directory is synced where the
// platform supports it. If any step fails the previous file is left intact and
// the temporary file is removed. The parent directory must already exist.
func WriteJSONAtomic(path string, value any, mode fs.FileMode) (err error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return opError("write", path, fmt.Errorf("encode: %w", err))
	}
	data = append(data, '\n')

	dir, base := filepath.Split(path)
	if dir == "" {
		dir = "."
	}
	tmp, err := os.CreateTemp(dir, "."+base+".tmp-*")
	if err != nil {
		return opError("write", path, err)
	}
	tmpName := tmp.Name()
	renamed := false
	defer func() {
		if err != nil && !renamed {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()

	if err = tmp.Chmod(mode); err != nil {
		return opError("write", path, err)
	}
	if _, err = tmp.Write(data); err != nil {
		return opError("write", path, err)
	}
	if err = tmp.Sync(); err != nil {
		return opError("write", path, err)
	}
	if err = tmp.Close(); err != nil {
		return opError("write", path, err)
	}
	if err = os.Rename(tmpName, path); err != nil {
		return opError("write", path, err)
	}
	renamed = true
	if err = syncDir(dir); err != nil {
		// The new file is already in place; only its durability is uncertain.
		return opError("write", path, err)
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	return nil
}

// opError labels err with the operation and path, unwrapping *fs.PathError so
// the path is not repeated.
func opError(op, path string, err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return fmt.Errorf("%s %s: %w", op, path, err)
}
