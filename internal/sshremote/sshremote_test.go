package sshremote

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestServerValidationRejectsArgumentInjection(t *testing.T) {
	bad := []Server{
		{Host: ""},
		{Host: "-oProxyCommand=id"},
		{Host: "example.com;rm -rf /"},
		{Host: "user@example.com"},
		{Host: "example.com", User: "-evil"},
		{Host: "example.com", User: "alice@corp"},
		{Host: "example.com", Port: 70000},
		{Host: "example.com", IdentityFile: "-oBadOption"},
		{Host: "example.com", RemoteDir: "/tmp;id"},
		{Host: "example.com", Auth: "password"},
	}
	for i, srv := range bad {
		if err := srv.Validate(); err == nil {
			t.Fatalf("case[%d] (%+v): expected validation error, got nil", i, srv)
		}
	}

	good := Server{
		ID:           "devbox",
		Name:         "Dev Box",
		Host:         "100.64.0.12",
		User:         "ubuntu",
		Port:         2222,
		IdentityFile: "~/.ssh/id_ed25519",
	}
	args, err := good.BuildSSHArgs("uname -a")
	if err != nil {
		t.Fatalf("BuildSSHArgs: %v", err)
	}
	dash := slices.Index(args, "--")
	if dash < 0 || dash+2 >= len(args) || args[dash+1] != "ubuntu@100.64.0.12" {
		t.Fatalf("expected `-- ubuntu@100.64.0.12` in args: %v", args)
	}
	if !slices.Contains(args, "-p") || !slices.Contains(args, "2222") {
		t.Fatalf("expected custom port 2222 in args: %v", args)
	}
}

func TestParseSSHConfigReader(t *testing.T) {
	sample := `
# Global defaults (ignored)
Host *
    ServerAliveInterval 60

Host gpu-box
    HostName 10.20.30.40
    User mlops
    Port 2202
    IdentityFile "~/.ssh/gpu_ed25519"

Match host *.internal
    User ignored

Host prod-api staging-api *.wild
    HostName 192.168.1.50
    User deploy
`
	servers, err := ParseSSHConfigReader(strings.NewReader(sample))
	if err != nil {
		t.Fatalf("ParseSSHConfigReader: %v", err)
	}
	if len(servers) != 3 {
		t.Fatalf("expected 3 parsed servers, got %d: %+v", len(servers), servers)
	}
	if servers[0].Name != "gpu-box" || servers[0].Host != "10.20.30.40" || servers[0].User != "mlops" || servers[0].Port != 2202 || servers[0].IdentityFile != "~/.ssh/gpu_ed25519" {
		t.Fatalf("unexpected gpu-box entry: %+v", servers[0])
	}
	if servers[1].Name != "prod-api" || servers[2].Name != "staging-api" {
		t.Fatalf("expected multi-alias hosts parsed cleanly: %+v", servers[1:])
	}
}

func TestDeployRemoteServerSkipsWhenHashMatchesAndUploadsWhenStale(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "mycode-serve")
	if err := os.WriteFile(bin, []byte("fake-headless-binary-v1"), 0o700); err != nil {
		t.Fatal(err)
	}
	localSHA, err := fileSHA256(bin)
	if err != nil {
		t.Fatal(err)
	}
	srv := Server{ID: "box1", Host: "dev.example.com", User: "alice"}

	// Case 1: Remote already matches SHA-256 -> zero scp calls.
	var calls []string
	resSkip, err := deployRemoteServerWithRunner(context.Background(), srv, bin, func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, name)
		return []byte("Linux\nx86_64\n" + localSHA + "\n"), nil
	})
	if err != nil {
		t.Fatalf("deploy skip: %v", err)
	}
	if resSkip.Uploaded || len(calls) != 1 || calls[0] != "ssh" {
		t.Fatalf("expected skip without scp, got uploaded=%v calls=%v", resSkip.Uploaded, calls)
	}
	if resSkip.Probe.OS != "linux" || resSkip.Probe.Arch != "amd64" {
		t.Fatalf("unexpected probe platform: %+v", resSkip.Probe)
	}

	// Case 2: Remote missing binary -> probe(ssh), mkdir(ssh), upload(scp), finalize(ssh).
	calls = nil
	resUp, err := deployRemoteServerWithRunner(context.Background(), srv, bin, func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, name)
		if len(calls) == 1 {
			return []byte("Linux\naarch64\nNONE\n"), nil
		}
		return []byte(""), nil
	})
	if err != nil {
		t.Fatalf("deploy upload: %v", err)
	}
	if !resUp.Uploaded || !slices.Equal(calls, []string{"ssh", "ssh", "scp", "ssh"}) {
		t.Fatalf("expected [ssh ssh scp ssh] upload sequence, got uploaded=%v calls=%v", resUp.Uploaded, calls)
	}
}

func TestTunnelManagerLifecycle(t *testing.T) {
	mgr := NewTunnelManager()
	var capturedArgs []string
	mgr.startProcess = func(ctx context.Context, args []string) (func() error, error) {
		capturedArgs = append([]string(nil), args...)
		return func() error {
			<-ctx.Done()
			return nil
		}, nil
	}
	srv := Server{ID: "studio", Host: "100.64.1.2", User: "dev", RemotePort: 9420}
	st, err := mgr.Start(context.Background(), srv, 0)
	if err != nil {
		t.Fatalf("Start tunnel: %v", err)
	}
	if !st.Running || st.LocalPort <= 0 || !strings.HasPrefix(st.LocalURL, "http://127.0.0.1:") {
		t.Fatalf("unexpected tunnel status: %+v", st)
	}
	if !slices.Contains(capturedArgs, "-N") || !slices.Contains(capturedArgs, "-L") {
		t.Fatalf("expected -N and -L in ssh args: %v", capturedArgs)
	}
	mgr.Stop("studio")
	if after := mgr.Status("studio"); after.Running {
		t.Fatalf("expected tunnel stopped, got %+v", after)
	}
}
