package main

import (
	"errors"
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func assertPrivateNoteFile(t *testing.T, name string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("recovery file inherits permissions: %v", err)
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 1 {
		t.Fatalf("expected one recovery file access rule: %v", err)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err = windows.GetAce(acl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != 0 ||
		!(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(user.User.Sid) ||
		ace.Mask&windows.FILE_READ_DATA == 0 || ace.Mask&windows.FILE_WRITE_DATA == 0 {
		t.Fatal("expected access for this Windows user only")
	}
}

func TestPrivateNoteTemp(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f, err := createNoteTemp(root, "new.tmp")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	assertPrivateNoteFile(t, dir+"\\new.tmp")
	if other, err := createNoteTemp(root, "new.tmp"); !errors.Is(err, os.ErrExist) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("exclusive create returned %v", err)
	}
	for _, name := range []string{"../escaped.tmp", "new.tmp:stream", "."} {
		if other, err := createNoteTemp(root, name); err == nil {
			other.Close()
			t.Fatalf("unexpected creation for %q", name)
		}
	}
}
