package agent

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestDroidWindowsKey(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	for _, tc := range []struct {
		name        string
		account     string
		blob        []byte
		want        []byte
		wantLookups int
	}{
		{name: "keyring", account: "auth-encryption-key", blob: []byte(base64.StdEncoding.EncodeToString(key)), want: key, wantLookups: 1},
		{name: "missing", account: "auth-encryption-key", wantLookups: 1},
		{name: "invalid", account: "auth-encryption-key", blob: []byte("invalid key"), wantLookups: 1},
		{name: "macOS account", account: "auth-encryption-key-security-cli"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			got := readDroidWindowsKey(tc.account, func(target string) []byte {
				calls++
				if target != "Factory CLI/auth-encryption-key" {
					t.Fatalf("unexpected Credential Manager target %q", target)
				}
				return tc.blob
			})
			if !bytes.Equal(got, tc.want) || calls != tc.wantLookups {
				t.Fatalf("key match = %v, credential lookups = %d, want %d", bytes.Equal(got, tc.want), calls, tc.wantLookups)
			}
		})
	}
}

func TestDroidQuotaEncryptedLogin(t *testing.T) {
	for _, tc := range []struct {
		file    string
		account string
	}{
		{file: "auth.v2.file"},
		{file: "auth.v2.loginkeychain", account: "auth-encryption-key-security-cli"},
		{file: "auth.v2.keyring", account: "auth-encryption-key"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			if tc.account != "" && runtime.GOOS != "darwin" {
				t.Skip("macOS Keychain backend")
			}
			home := t.TempDir()
			dir := filepath.Join(home, ".factory")
			if tc.account == "" {
				dir = filepath.Join(home, "factory-override")
			}
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			key := []byte("0123456789abcdef0123456789abcdef")
			nonce := []byte("0123456789abcdef")
			block, err := aes.NewCipher(key)
			if err != nil {
				t.Fatal(err)
			}
			gcm, err := cipher.NewGCMWithNonceSize(block, len(nonce))
			if err != nil {
				t.Fatal(err)
			}
			sealed := gcm.Seal(nil, nonce, []byte(`{"access_token":"synthetic-login","active_organization_id":"org-test"}`), nil)
			encode := base64.StdEncoding.EncodeToString
			tagStart := len(sealed) - gcm.Overhead()
			encrypted := encode(nonce) + ":" + encode(sealed[tagStart:]) + ":" + encode(sealed[:tagStart])
			if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(encrypted), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.account == "" {
				if err := os.WriteFile(filepath.Join(dir, "auth.v2.key"), []byte(encode(key)), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			source := quotaSource{
				home: home,
				getenv: func(name string) string {
					if tc.account == "" && name == "FACTORY_HOME_OVERRIDE" {
						return dir
					}
					return ""
				},
				run: func(_ context.Context, bin string, _ []string, args ...string) ([]byte, error) {
					want := []string{"find-generic-password", "-s", "Factory CLI", "-a", tc.account, "-w"}
					if tc.account == "" || bin != "/usr/bin/security" || !slices.Equal(args, want) {
						t.Fatalf("unexpected Keychain command %s %v", bin, args)
					}
					return []byte(encode(key) + "\n"), nil
				},
				http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
					if r.Header.Get("Authorization") != "Bearer synthetic-login" {
						t.Error("missing OAuth authorization")
					}
					w := httptest.NewRecorder()
					switch r.URL.Path {
					case "/api/app/auth/me":
						w.WriteString(`{"organization":{"subscription":{"factoryTier":"test-plan"}}}`)
					case "/api/billing/limits":
						if r.Header.Get("X-Factory-Client") != "cli" || r.Header.Get("X-Factory-Org-Id") != "org-test" {
							t.Error("billing request did not carry the Droid client and active organization")
						}
						w.WriteString(`{"usesTokenRateLimitsBilling":true,"limits":{"standard":{"weekly":{"usedPercent":25}}}}`)
					default:
						t.Fatalf("unexpected path %s", r.URL.Path)
					}
					return w.Result(), nil
				})},
			}
			q, err := source.read(context.Background(), CLIStatus{Provider: ProviderDroid, Installed: true})
			if err != nil || q.Plan != "test-plan" || len(q.Windows) != 3 || q.Windows[1].UsedPercent != 25 {
				t.Fatalf("quota = %+v, err = %v", q, err)
			}
		})
	}
}

func TestDroidQuotaWithForbiddenAccountLookup(t *testing.T) {
	var paths []string
	source := quotaSource{
		getenv: func(name string) string {
			if name == "FACTORY_API_KEY" {
				return "fk-synthetic"
			}
			return ""
		},
		http: &http.Client{Transport: quotaTestTransport(func(r *http.Request) (*http.Response, error) {
			paths = append(paths, r.URL.Path)
			w := httptest.NewRecorder()
			switch r.URL.Path {
			case "/api/app/auth/me":
				w.WriteHeader(http.StatusForbidden)
			case "/api/billing/limits":
				if r.Header.Get("X-Factory-Client") != "web-app" {
					t.Error("billing request with an API key did not keep its existing client")
				}
				w.WriteString(`{"usesTokenRateLimitsBilling":true,"limits":{"standard":{"monthly":{"usedPercent":42}}}}`)
			default:
				t.Fatalf("unexpected path %s", r.URL.Path)
			}
			return w.Result(), nil
		})},
	}
	q, err := source.read(context.Background(), CLIStatus{Provider: ProviderDroid, Installed: true})
	if err != nil || len(q.Windows) != 3 || q.Windows[2].UsedPercent != 42 {
		t.Fatalf("quota = %+v, err = %v, requests = %v", q, err, paths)
	}
}
