//go:build darwin

package pluginhost

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestMacOSKeychainCustodianUsesStdinNotArgv(t *testing.T) {
	var (
		storedValue string
		storeArgs   []string
		storeStdin  string
	)
	cust := &macosKeychainCustodian{
		service: vaultServiceName,
		run: func(_ context.Context, stdin string, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "-i" {
				storeArgs = append([]string(nil), args...)
				storeStdin = stdin
				fields := strings.Fields(stdin)
				storedValue = fields[len(fields)-1]
				return "", nil
			}
			if len(args) > 0 && args[0] == "find-generic-password" {
				if storedValue == "" {
					return "", errors.New("exit status 44: The specified item could not be found in the keychain")
				}
				return storedValue + "\n", nil
			}
			return "", errors.New("unexpected security command")
		},
	}

	// Missing item returns (nil, false, nil) without error.
	if k, found, err := cust.Load("mycode-vault-0123456789ab"); err != nil || found || k != nil {
		t.Fatalf("expected missing keychain item to return found=false, got k=%v found=%v err=%v", k, found, err)
	}

	wantKey := bytes.Repeat([]byte{0x7E}, secretKeyBytes)
	wantB64 := base64.RawStdEncoding.EncodeToString(wantKey)
	if err := cust.Store("mycode-vault-0123456789ab", wantKey); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if len(storeArgs) != 1 || storeArgs[0] != "-i" {
		t.Fatalf("expected security -i stdin mode, got args=%v", storeArgs)
	}
	for _, a := range storeArgs {
		if strings.Contains(a, wantB64) {
			t.Fatalf("secret key leaked into command-line argv: %v", storeArgs)
		}
	}
	if !strings.Contains(storeStdin, "add-generic-password -U -s "+vaultServiceName+" -a mycode-vault-0123456789ab -w "+wantB64) {
		t.Fatalf("unexpected security -i stdin command: %q", storeStdin)
	}

	gotKey, found, err := cust.Load("mycode-vault-0123456789ab")
	if err != nil || !found || !bytes.Equal(gotKey, wantKey) {
		t.Fatalf("Load round-trip failed: found=%v match=%v err=%v", found, bytes.Equal(gotKey, wantKey), err)
	}
}
