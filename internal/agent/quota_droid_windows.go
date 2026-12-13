package agent

import (
	"bytes"
	"context"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	droidCredTypeGeneric = 1
	droidMaxCredBlobSize = 5 * 512
)

var (
	droidAdvapi32 = windows.NewLazySystemDLL("advapi32.dll")
	droidCredRead = droidAdvapi32.NewProc("CredReadW")
	droidCredFree = droidAdvapi32.NewProc("CredFree")
)

// Prefix of Win32 CREDENTIALW through the blob pointer.
type droidWindowsCredential struct {
	flags    uint32
	kind     uint32
	target   *uint16
	comment  *uint16
	written  windows.Filetime
	blobSize uint32
	blob     *byte
}

func (s quotaSource) readDroidSecureKey(_ context.Context, account string) []byte {
	return readDroidWindowsKey(account, readDroidWindowsCredential)
}

func readDroidWindowsCredential(target string) []byte {
	targetName, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return nil
	}
	var credential *droidWindowsCredential
	ok, _, _ := droidCredRead.Call(uintptr(unsafe.Pointer(targetName)), droidCredTypeGeneric, 0, uintptr(unsafe.Pointer(&credential)))
	if ok == 0 || credential == nil {
		return nil
	}
	defer droidCredFree.Call(uintptr(unsafe.Pointer(credential)))
	if credential.blob == nil || credential.blobSize == 0 || credential.blobSize > droidMaxCredBlobSize {
		return nil
	}
	// CredFree releases the blob along with the credential.
	return bytes.Clone(unsafe.Slice(credential.blob, credential.blobSize))
}
