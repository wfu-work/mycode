//go:build darwin

package pluginhost

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

type securityCmdRunner func(ctx context.Context, stdin string, args ...string) (string, error)

type macosKeychainCustodian struct {
	service string
	run     securityCmdRunner
}

func defaultOSKeyCustodian() keyCustodian {
	return &macosKeychainCustodian{
		service: vaultServiceName,
		run:     runMacOSSecurityCLI,
	}
}

func runMacOSSecurityCLI(ctx context.Context, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/security", args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		return stdout.String(), fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func (c *macosKeychainCustodian) Name() string { return "macos-keychain" }

func validKeychainToken(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		ok := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.'
		if !ok {
			return false
		}
	}
	return true
}

func (c *macosKeychainCustodian) Load(account string) ([]byte, bool, error) {
	if !validKeychainToken(account) || !validKeychainToken(c.service) {
		return nil, false, errors.New("invalid keychain identifier")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	out, err := c.run(ctx, "", "find-generic-password", "-s", c.service, "-a", account, "-w")
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "could not be found") || strings.Contains(lower, "exit status 44") {
			return nil, false, nil
		}
		return nil, false, err
	}
	key, decErr := decodeMasterKeyString(out)
	if decErr != nil {
		return nil, false, decErr
	}
	return key, true, nil
}

// Store writes key into the macOS login Keychain via `security -i` stdin so the
// secret material never appears in process argv or `ps` output.
func (c *macosKeychainCustodian) Store(account string, key []byte) error {
	if len(key) != secretKeyBytes {
		return errors.New("invalid master key length")
	}
	if !validKeychainToken(account) || !validKeychainToken(c.service) {
		return errors.New("invalid keychain identifier")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	b64 := base64.RawStdEncoding.EncodeToString(key)
	stdinCmd := fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n", c.service, account, b64)
	_, err := c.run(ctx, stdinCmd, "-i")
	return err
}
