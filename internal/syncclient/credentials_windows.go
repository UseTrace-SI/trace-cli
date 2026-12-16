//go:build windows

package syncclient

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	credTypeGeneric        = 1
	credPersistLocal       = 2
	maxWindowsCredBlobSize = 2560 // Windows CRED_MAX_CREDENTIAL_BLOB_SIZE (5 * 512 bytes)
)

var (
	advapi32    = windows.NewLazySystemDLL("advapi32.dll")
	credWriteW  = advapi32.NewProc("CredWriteW")
	credReadW   = advapi32.NewProc("CredReadW")
	credDeleteW = advapi32.NewProc("CredDeleteW")
	credFree    = advapi32.NewProc("CredFree")
)

// winCredential mirrors the Win32 CREDENTIALW struct layout on 32/64-bit Windows.
type winCredential struct {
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

func winTargetName(remote string) string {
	return service + ":" + remote
}

func saveOSCredentials(remote, value string) error {
	blob := []byte(value)
	if len(blob) == 0 || len(blob) > maxWindowsCredBlobSize {
		return errors.New("credentials exceed Windows Credential Manager size limit")
	}
	target, err := windows.UTF16PtrFromString(winTargetName(remote))
	if err != nil {
		return err
	}
	user, err := windows.UTF16PtrFromString(remote)
	if err != nil {
		return err
	}
	cred := winCredential{
		Type:               credTypeGeneric,
		TargetName:         target,
		CredentialBlobSize: uint32(len(blob)),
		CredentialBlob:     &blob[0],
		Persist:            credPersistLocal,
		UserName:           user,
	}
	if err := credWriteW.Find(); err != nil {
		return fmt.Errorf("CredWriteW: %w", err)
	}
	r1, _, callErr := syscall.SyscallN(credWriteW.Addr(), uintptr(unsafe.Pointer(&cred)), 0)
	runtime.KeepAlive(&cred)
	runtime.KeepAlive(target)
	runtime.KeepAlive(user)
	runtime.KeepAlive(blob)
	if r1 == 0 {
		if callErr != 0 {
			return fmt.Errorf("CredWriteW: %w", callErr)
		}
		return errors.New("CredWriteW failed")
	}
	return nil
}

func loadOSCredentials(remote string) (Credentials, error) {
	if err := credReadW.Find(); err != nil {
		return Credentials{}, fmt.Errorf("CredReadW: %w", err)
	}
	if err := credFree.Find(); err != nil {
		return Credentials{}, fmt.Errorf("CredFree: %w", err)
	}
	target, err := windows.UTF16PtrFromString(winTargetName(remote))
	if err != nil {
		return Credentials{}, err
	}
	var cred *winCredential
	r1, _, callErr := syscall.SyscallN(
		credReadW.Addr(),
		uintptr(unsafe.Pointer(target)),
		uintptr(credTypeGeneric),
		0,
		uintptr(unsafe.Pointer(&cred)),
	)
	runtime.KeepAlive(target)
	runtime.KeepAlive(&cred)
	if r1 == 0 || cred == nil {
		if callErr != 0 {
			return Credentials{}, fmt.Errorf("CredReadW: %w", callErr)
		}
		return Credentials{}, errors.New("CredReadW failed")
	}
	defer func() {
		_, _, _ = syscall.SyscallN(credFree.Addr(), uintptr(unsafe.Pointer(cred)))
	}()
	if cred.CredentialBlob == nil || cred.CredentialBlobSize == 0 || cred.CredentialBlobSize > maxWindowsCredBlobSize {
		return Credentials{}, errors.New("empty Windows credential blob")
	}
	raw := unsafe.Slice(cred.CredentialBlob, cred.CredentialBlobSize)
	return decodeCredentials(string(raw))
}

func deleteOSCredentials(remote string) {
	if err := credDeleteW.Find(); err != nil {
		return
	}
	target, err := windows.UTF16PtrFromString(winTargetName(remote))
	if err != nil {
		return
	}
	_, _, _ = syscall.SyscallN(
		credDeleteW.Addr(),
		uintptr(unsafe.Pointer(target)),
		uintptr(credTypeGeneric),
		0,
	)
	runtime.KeepAlive(target)
}
