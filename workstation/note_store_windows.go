package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows does not enforce the group/other bits in mode 0600. Create
// recovery files with a protected DACL for this Windows user before the
// first byte is written, even when the parent grants other users access.
var noteSecurity = sync.OnceValues(func() (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
})

func createNoteTemp(root *os.Root, name string) (*os.File, error) {
	// Resolve the parent under os.Root. Hand the kernel only a local
	// leaf and the open directory handle, never a reconstituted path.
	leaf := filepath.Base(name)
	if !filepath.IsLocal(leaf) || leaf == "." || strings.Contains(leaf, ":") {
		return nil, os.ErrInvalid
	}
	parent, err := root.Open(filepath.Dir(name))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	object, err := windows.NewNTUnicodeString(leaf)
	if err != nil {
		return nil, err
	}
	sd, err := noteSecurity()
	if err != nil {
		return nil, err
	}
	attr := windows.OBJECT_ATTRIBUTES{
		RootDirectory:      windows.Handle(parent.Fd()),
		ObjectName:         object,
		Attributes:         windows.OBJ_CASE_INSENSITIVE | windows.OBJ_DONT_REPARSE,
		SecurityDescriptor: sd,
	}
	attr.Length = uint32(unsafe.Sizeof(attr))
	var f windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&f, windows.FILE_GENERIC_WRITE, &attr, &status, nil,
		windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		if nt, ok := err.(windows.NTStatus); ok {
			err = nt.Errno()
		}
		return nil, &os.PathError{Op: "create private recovery file", Path: name, Err: err}
	}
	return os.NewFile(uintptr(f), name), nil
}

func lockNoteStore(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{})
}
func unlockNoteStore(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{})
}

// Windows flushes the file contents but does not support syncing directory handles.
func syncNoteDirectory(f *os.File) error { return nil }
