// Package recordings keeps the encrypted audio files behind the optional cloud
// copy of conversation recordings. Metadata lives in the store; this package
// never sees plaintext and never derives a file name from client input.
package recordings

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/google/uuid"
)

// Blobs stores one opaque blob per server-generated id.
type Blobs interface {
	// Write creates the blob from what fill writes. Either the complete blob
	// becomes durable and readable, or an error is returned.
	Write(id uuid.UUID, fill func(io.Writer) error) error
	// Open reads a complete blob; a missing one is fs.ErrNotExist.
	Open(id uuid.UUID) (io.ReadCloser, error)
	// Remove deletes the blob and any partial write; a missing blob is success.
	Remove(id uuid.UUID) error
}

// Files is the local-disk implementation of Blobs.
type Files struct{ dir string }

// ValidateDirectory reports whether dir is an absolute path to an existing
// directory that accepts new files.
func ValidateDirectory(dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("recordings directory must be an absolute path")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("recordings directory is not a directory")
	}
	probe, err := os.CreateTemp(dir, ".probe-*")
	if err != nil {
		return err
	}
	return errors.Join(probe.Close(), os.Remove(probe.Name()))
}

func NewFiles(dir string) (*Files, error) {
	if err := ValidateDirectory(dir); err != nil {
		return nil, err
	}
	return &Files{dir: dir}, nil
}

func (f *Files) path(id uuid.UUID) string { return filepath.Join(f.dir, id.String()+".rec") }
func (f *Files) temporaryPath(id uuid.UUID) string {
	return filepath.Join(f.dir, id.String()+".tmp")
}

func (f *Files) Write(id uuid.UUID, fill func(io.Writer) error) error {
	temporary := f.temporaryPath(id)
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = fill(file)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temporary, f.path(id))
	}
	if err != nil {
		// A leftover is removed later through the upload's reservation row.
		_ = os.Remove(temporary)
		return err
	}
	return f.syncDirectory()
}

// syncDirectory makes the rename survive a power loss, so a committed row never
// names a file that vanished. Windows offers no directory sync.
func (f *Files) syncDirectory() error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(f.dir)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func (f *Files) Open(id uuid.UUID) (io.ReadCloser, error) { return os.Open(f.path(id)) }

func (f *Files) Remove(id uuid.UUID) error {
	for _, path := range []string{f.temporaryPath(id), f.path(id)} {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
