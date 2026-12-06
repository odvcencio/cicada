package delivery

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// refuseSameFile returns an error when dst already exists and is the same file
// as src, whatever path form, symbolic link or hard link names it.
func refuseSameFile(src os.FileInfo, srcPath, dstPath string) error {
	dst, err := os.Stat(dstPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if os.SameFile(src, dst) {
		return fmt.Errorf("source %s and destination %s are the same file", srcPath, dstPath)
	}
	return nil
}

// TempFileHook, when set, is called with the name of each temporary file this
// package writes beside a destination. It returns a function the package calls
// when the file is renamed or removed. cmd/cicada sets it so that an interrupt
// removes the file; this package stays a leaf.
var TempFileHook func(path string) (release func())

// TempFilePrefix starts the name of every temporary file this package writes.
// It is the prefix that cmd/cicada's stale-file cleanup knows for a render's
// temporary files, so a file a killed process left behind is removed later.
const TempFilePrefix = ".cicada-render-"

// createBeside makes a temporary file in the folder of dst. The caller writes
// it, closes it and renames it over dst; on failure it removes the name and
// leaves dst as it was. The caller calls release when it is done with the name.
func createBeside(dst string) (f *os.File, release func(), err error) {
	f, err = os.CreateTemp(filepath.Dir(dst), TempFilePrefix+"out-"+filepath.Base(dst)+"-*")
	if err != nil {
		return nil, nil, err
	}
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, nil, err
	}
	release = func() {}
	if TempFileHook != nil {
		release = TempFileHook(f.Name())
	}
	return f, release, nil
}
