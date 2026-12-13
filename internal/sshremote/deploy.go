package sshremote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// CommandRunner abstracts external ssh/scp execution for deterministic unit tests.
type CommandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

func defaultCommandRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	return cmd.CombinedOutput()
}

// RemoteProbe summarizes the remote host's OS/arch and existing mycode-serve binary state.
type RemoteProbe struct {
	Reachable    bool   `json:"reachable"`
	OS           string `json:"os,omitempty"`
	Arch         string `json:"arch,omitempty"`
	RemoteBinary string `json:"remote_binary,omitempty"`
	RemoteSHA256 string `json:"remote_sha256,omitempty"`
	Error        string `json:"error,omitempty"`
}

// DeployResult reports the outcome of a zero-config remote binary deploy.
type DeployResult struct {
	Uploaded     bool        `json:"uploaded"`
	LocalSHA256  string      `json:"local_sha256"`
	RemoteBinary string      `json:"remote_binary"`
	Probe        RemoteProbe `json:"probe"`
}

// ProbeRemote inspects the remote machine over SSH to check connectivity,
// platform (uname -sm), and whether mycode-serve is already installed with its SHA-256.
func ProbeRemote(ctx context.Context, srv Server) RemoteProbe {
	return probeRemoteWithRunner(ctx, srv, defaultCommandRunner)
}

func probeRemoteWithRunner(ctx context.Context, srv Server, run CommandRunner) RemoteProbe {
	if err := srv.Validate(); err != nil {
		return RemoteProbe{Error: err.Error()}
	}
	norm := srv.Normalized()
	remoteBin := strings.TrimRight(norm.RemoteDir, "/") + "/mycode-serve"
	// Probe platform + existing binary digest in a single SSH round-trip.
	remoteCmd := fmt.Sprintf(
		`uname -s; uname -m; if [ -x %s ]; then (sha256sum %s 2>/dev/null || shasum -a 256 %s 2>/dev/null) | awk '{print $1}'; else echo NONE; fi`,
		remoteBin, remoteBin, remoteBin,
	)
	args, err := norm.BuildSSHArgs(remoteCmd)
	if err != nil {
		return RemoteProbe{Error: err.Error()}
	}
	out, err := run(ctx, "ssh", args...)
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return RemoteProbe{Error: msg}
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	probe := RemoteProbe{Reachable: true, RemoteBinary: remoteBin}
	if len(lines) >= 1 {
		probe.OS = strings.ToLower(strings.TrimSpace(lines[0]))
	}
	if len(lines) >= 2 {
		probe.Arch = normalizeRemoteArch(strings.TrimSpace(lines[1]))
	}
	if len(lines) >= 3 {
		sha := strings.TrimSpace(lines[2])
		if len(sha) == 64 && sha != "NONE" {
			probe.RemoteSHA256 = strings.ToLower(sha)
		}
	}
	return probe
}

// DeployRemoteServer ensures localBinaryPath is deployed to srv's RemoteDir/mycode-serve,
// skipping scp upload when the remote SHA-256 already matches.
func DeployRemoteServer(ctx context.Context, srv Server, localBinaryPath string) (DeployResult, error) {
	return deployRemoteServerWithRunner(ctx, srv, localBinaryPath, defaultCommandRunner)
}

func deployRemoteServerWithRunner(ctx context.Context, srv Server, localBinaryPath string, run CommandRunner) (DeployResult, error) {
	if err := srv.Validate(); err != nil {
		return DeployResult{}, err
	}
	localSHA, err := fileSHA256(localBinaryPath)
	if err != nil {
		return DeployResult{}, fmt.Errorf("sshremote: hash local binary: %w", err)
	}
	norm := srv.Normalized()
	probe := probeRemoteWithRunner(ctx, norm, run)
	if !probe.Reachable {
		return DeployResult{LocalSHA256: localSHA, Probe: probe}, errors.New(probe.Error)
	}

	res := DeployResult{
		LocalSHA256:  localSHA,
		RemoteBinary: probe.RemoteBinary,
		Probe:        probe,
	}
	if probe.RemoteSHA256 == localSHA {
		return res, nil
	}

	// 1. Ensure remote target directory exists.
	mkdirArgs, err := norm.BuildSSHArgs("mkdir -p " + norm.RemoteDir)
	if err != nil {
		return res, err
	}
	if out, err := run(ctx, "ssh", mkdirArgs...); err != nil {
		return res, fmt.Errorf("sshremote: remote mkdir failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	// 2. Upload headless binary atomically via temporary suffix then mv + chmod 0700.
	remoteTmp := probe.RemoteBinary + ".upload"
	scpArgs, err := norm.BuildSCPArgs(localBinaryPath, remoteTmp)
	if err != nil {
		return res, err
	}
	if out, err := run(ctx, "scp", scpArgs...); err != nil {
		return res, fmt.Errorf("sshremote: scp upload failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	installCmd := fmt.Sprintf("chmod 0700 %s && mv -f %s %s", remoteTmp, remoteTmp, probe.RemoteBinary)
	installArgs, err := norm.BuildSSHArgs(installCmd)
	if err != nil {
		return res, err
	}
	if out, err := run(ctx, "ssh", installArgs...); err != nil {
		return res, fmt.Errorf("sshremote: finalize remote binary failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}

	res.Uploaded = true
	res.Probe.RemoteSHA256 = localSHA
	return res, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func normalizeRemoteArch(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}
