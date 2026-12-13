//go:build linux

package pluginhost

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

type linuxSecretServiceCustodian struct {
	service string
	bin     string
}

func defaultOSKeyCustodian() keyCustodian {
	if strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
		return nil
	}
	bin, err := exec.LookPath("secret-tool")
	if err != nil || bin == "" {
		return nil
	}
	return &linuxSecretServiceCustodian{
		service: vaultServiceName,
		bin:     bin,
	}
}

func (c *linuxSecretServiceCustodian) Name() string { return "linux-secret-service" }

func (c *linuxSecretServiceCustodian) Load(account string) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, c.bin, "lookup", "service", c.service, "account", account)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if strings.TrimSpace(stdout.String()) == "" && strings.TrimSpace(stderr.String()) == "" {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("secret-tool lookup: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	out := strings.TrimSpace(stdout.String())
	if out == "" {
		return nil, false, nil
	}
	key, err := decodeMasterKeyString(out)
	if err != nil {
		return nil, false, err
	}
	return key, true, nil
}

// Store persists key via secret-tool stdin so secret material never enters process argv.
func (c *linuxSecretServiceCustodian) Store(account string, key []byte) error {
	if len(key) != secretKeyBytes {
		return errors.New("invalid master key length")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, c.bin, "store", "--label=MyCode Plugin Secrets", "service", c.service, "account", account)
	cmd.Stdin = strings.NewReader(base64.RawStdEncoding.EncodeToString(key))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("secret-tool store: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
