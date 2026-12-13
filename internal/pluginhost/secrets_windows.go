//go:build windows

package pluginhost

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const cryptprotectUIForbidden = 0x1

type windowsDataBlob struct {
	cbData uint32
	pbData *byte
}

var (
	modCrypt32             = syscall.NewLazyDLL("crypt32.dll")
	procCryptProtectData   = modCrypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = modCrypt32.NewProc("CryptUnprotectData")
	modKernel32Vault       = syscall.NewLazyDLL("kernel32.dll")
	procLocalFreeVault     = modKernel32Vault.NewProc("LocalFree")
)

type windowsDPAPICustodian struct {
	vaultDir string
}

func defaultOSKeyCustodian() keyCustodian {
	base := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if base == "" {
		base, _ = os.UserConfigDir()
	}
	if base == "" {
		return nil
	}
	return &windowsDPAPICustodian{
		vaultDir: filepath.Join(base, "MyCode", ".vault"),
	}
}

func (c *windowsDPAPICustodian) Name() string { return "windows-dpapi" }

func (c *windowsDPAPICustodian) blobPath(account string) string {
	return filepath.Join(c.vaultDir, filepath.Base(account)+".dpapi")
}

func makeWindowsBlob(b []byte) *windowsDataBlob {
	if len(b) == 0 {
		return &windowsDataBlob{}
	}
	return &windowsDataBlob{
		cbData: uint32(len(b)),
		pbData: &b[0],
	}
}

func dpapiProtect(plain, entropy []byte) ([]byte, error) {
	inBlob := makeWindowsBlob(plain)
	entBlob := makeWindowsBlob(entropy)
	var outBlob windowsDataBlob
	r1, _, callErr := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(inBlob)),
		0,
		uintptr(unsafe.Pointer(entBlob)),
		0,
		0,
		uintptr(cryptprotectUIForbidden),
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("CryptProtectData failed: %w", callErr)
	}
	defer procLocalFreeVault.Call(uintptr(unsafe.Pointer(outBlob.pbData)))
	if outBlob.cbData == 0 || outBlob.pbData == nil {
		return nil, errors.New("CryptProtectData returned empty blob")
	}
	out := make([]byte, outBlob.cbData)
	copy(out, unsafe.Slice(outBlob.pbData, outBlob.cbData))
	return out, nil
}

func dpapiUnprotect(sealed, entropy []byte) ([]byte, error) {
	inBlob := makeWindowsBlob(sealed)
	entBlob := makeWindowsBlob(entropy)
	var outBlob windowsDataBlob
	r1, _, callErr := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(inBlob)),
		0,
		uintptr(unsafe.Pointer(entBlob)),
		0,
		0,
		uintptr(cryptprotectUIForbidden),
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("CryptUnprotectData failed: %w", callErr)
	}
	defer procLocalFreeVault.Call(uintptr(unsafe.Pointer(outBlob.pbData)))
	if outBlob.cbData == 0 || outBlob.pbData == nil {
		return nil, errors.New("CryptUnprotectData returned empty blob")
	}
	out := make([]byte, outBlob.cbData)
	copy(out, unsafe.Slice(outBlob.pbData, outBlob.cbData))
	return out, nil
}

func (c *windowsDPAPICustodian) Load(account string) ([]byte, bool, error) {
	raw, err := os.ReadFile(c.blobPath(account))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	plain, err := dpapiUnprotect(raw, []byte(vaultServiceName+":"+account))
	if err != nil {
		return nil, false, err
	}
	if len(plain) != secretKeyBytes {
		return nil, false, errors.New("corrupted DPAPI master key length")
	}
	return plain, true, nil
}

func (c *windowsDPAPICustodian) Store(account string, key []byte) error {
	if len(key) != secretKeyBytes {
		return errors.New("invalid master key length")
	}
	if err := os.MkdirAll(c.vaultDir, 0o700); err != nil {
		return err
	}
	sealed, err := dpapiProtect(key, []byte(vaultServiceName+":"+account))
	if err != nil {
		return err
	}
	dest := c.blobPath(account)
	tmp := dest + ".tmp"
	if err := os.WriteFile(tmp, sealed, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
