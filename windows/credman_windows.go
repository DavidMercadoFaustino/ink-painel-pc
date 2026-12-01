//go:build windows

package main

// Reading (never writing) a generic credential from Windows Credential Manager: newer Claude Code
// builds on Windows keep the claude.ai login there instead of ~/.claude/.credentials.json.

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi32      = windows.NewLazySystemDLL("advapi32.dll")
	procCredReadW = advapi32.NewProc("CredReadW")
	procCredFree  = advapi32.NewProc("CredFree")
)

const credTypeGeneric = 1

// credentialW is CREDENTIALW (wincred.h); Go's alignment matches the C layout on 64-bit Windows.
type credentialW struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        windows.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

// readGenericCredential: the text stored under target, if there is such a credential.
func readGenericCredential(target string) (string, bool) {
	if procCredReadW.Find() != nil {
		return "", false
	}
	t, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return "", false
	}
	var cred *credentialW
	if r, _, _ := procCredReadW.Call(uintptr(unsafe.Pointer(t)), credTypeGeneric, 0, uintptr(unsafe.Pointer(&cred))); r == 0 || cred == nil {
		return "", false
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(cred)))
	if cred.CredentialBlobSize == 0 || cred.CredentialBlob == nil {
		return "", false
	}
	b := unsafe.Slice(cred.CredentialBlob, cred.CredentialBlobSize)
	return string(append([]byte(nil), b...)), true
}
