package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPortForwardRuleNormalizeAndValidate(t *testing.T) {
	norm := PortForwardRule{RemotePort: 8080}.Normalized()
	if norm.RemoteHost != "127.0.0.1" {
		t.Fatalf("expected default remote host 127.0.0.1, got %q", norm.RemoteHost)
	}
	if norm.Label != "Port 8080" {
		t.Fatalf("expected default label 'Port 8080', got %q", norm.Label)
	}
	if norm.ID != "pf-8080" {
		t.Fatalf("expected default id 'pf-8080', got %q", norm.ID)
	}
	if err := norm.Validate(); err != nil {
		t.Fatalf("normalized rule should validate: %v", err)
	}

	validCases := []PortForwardRule{
		{ID: "web", Label: "Web", LocalPort: 0, RemoteHost: "localhost", RemotePort: 3000},
		{ID: "v6", Label: "IPv6", LocalPort: 65535, RemoteHost: "::1", RemotePort: 65535},
	}
	for i, tc := range validCases {
		if err := tc.Validate(); err != nil {
			t.Fatalf("valid case %d failed: %v", i, err)
		}
	}

	badCases := []struct {
		name string
		rule PortForwardRule
	}{
		{"negative local port", PortForwardRule{LocalPort: -1, RemotePort: 80}},
		{"local port overflow", PortForwardRule{LocalPort: 65536, RemotePort: 80}},
		{"zero remote port", PortForwardRule{RemotePort: 0}},
		{"negative remote port", PortForwardRule{RemotePort: -22}},
		{"remote port overflow", PortForwardRule{RemotePort: 70000}},
		{"leading dash remote host", PortForwardRule{RemoteHost: "-oEvil", RemotePort: 80}},
		{"shell metachar remote host", PortForwardRule{RemoteHost: "127.0.0.1;id", RemotePort: 80}},
		{"at-sign remote host", PortForwardRule{RemoteHost: "user@127.0.0.1", RemotePort: 80}},
		{"control char remote host", PortForwardRule{RemoteHost: "127.0.0.1\x00", RemotePort: 80}},
	}
	for _, tc := range badCases {
		if err := tc.rule.Validate(); err == nil {
			t.Errorf("%s: expected validation error for %+v", tc.name, tc.rule)
		}
	}
}

func TestHostEntryNormalizeValidateAndBuilders(t *testing.T) {
	// Normalization defaults
	n1 := HostEntry{Host: "  10.0.0.5  ", IdentityFile: "  ~/.ssh/id_ed25519  ", Tunnels: []PortForwardRule{{RemotePort: 5173}}}.Normalized()
	if n1.Name != "10.0.0.5" || n1.Port != 22 || n1.Auth != "key" || n1.RemoteServeDir != defaultRemoteDir || n1.RemoteServePort != defaultServePort || n1.Source != "manual" || n1.ID != "ssh-10-0-0-5" {
		t.Fatalf("unexpected normalized host with key: %+v", n1)
	}
	if len(n1.Tunnels) != 1 || n1.Tunnels[0].ID != "pf-5173" || n1.Tunnels[0].RemoteHost != "127.0.0.1" {
		t.Fatalf("expected normalized tunnel, got %+v", n1.Tunnels)
	}

	n2 := HostEntry{Host: "dev.example.com"}.Normalized()
	if n2.Auth != "agent" {
		t.Fatalf("expected default auth 'agent' without IdentityFile, got %q", n2.Auth)
	}
	if got := n2.DisplayEndpoint(); got != "dev.example.com" {
		t.Fatalf("DisplayEndpoint bare host = %q", got)
	}
	target, err := n2.Target()
	if err != nil || target != "dev.example.com" {
		t.Fatalf("Target bare host = (%q, %v)", target, err)
	}

	// Comprehensive injection & guardrail rejection tests
	badHosts := []struct {
		name  string
		entry HostEntry
	}{
		{"empty host", HostEntry{}},
		{"whitespace host", HostEntry{Host: "   "}},
		{"host leading dash", HostEntry{Host: "-oProxyCommand=id"}},
		{"host NUL", HostEntry{Host: "example.com\x00evil"}},
		{"host DEL", HostEntry{Host: "example.com\x7f"}},
		{"host newline", HostEntry{Host: "example.com\nid"}},
		{"host tab", HostEntry{Host: "example.com\t-v"}},
		{"host backtick", HostEntry{Host: "`id`.example.com"}},
		{"host dollar", HostEntry{Host: "$(id).example.com"}},
		{"host pipe", HostEntry{Host: "a|b"}},
		{"host backslash", HostEntry{Host: `a\b`}},
		{"host at-sign", HostEntry{Host: "root@10.0.0.1"}},
		{"user leading dash", HostEntry{Host: "10.0.0.1", User: "-oStrictHostKeyChecking=no"}},
		{"user control char", HostEntry{Host: "10.0.0.1", User: "dev\x1f"}},
		{"user shell char", HostEntry{Host: "10.0.0.1", User: "dev&id"}},
		{"user at-sign", HostEntry{Host: "10.0.0.1", User: "a@b"}},
		{"negative port", HostEntry{Host: "10.0.0.1", Port: -1}},
		{"overflow port", HostEntry{Host: "10.0.0.1", Port: 65536}},
		{"negative serve port", HostEntry{Host: "10.0.0.1", RemoteServePort: -5}},
		{"overflow serve port", HostEntry{Host: "10.0.0.1", RemoteServePort: 70000}},
		{"unsupported auth", HostEntry{Host: "10.0.0.1", Auth: "password"}},
		{"identity leading dash", HostEntry{Host: "10.0.0.1", IdentityFile: "-i/etc/passwd"}},
		{"identity control char", HostEntry{Host: "10.0.0.1", IdentityFile: "/tmp/key\x00"}},
		{"proxyjump empty hop middle", HostEntry{Host: "10.0.0.1", ProxyJump: "jump1,,jump2"}},
		{"proxyjump empty trailing hop", HostEntry{Host: "10.0.0.1", ProxyJump: "jump1,"}},
		{"proxyjump leading dash second hop", HostEntry{Host: "10.0.0.1", ProxyJump: "jump1,-oProxyCommand=id"}},
		{"proxyjump multiple at", HostEntry{Host: "10.0.0.1", ProxyJump: "a@b@c"}},
		{"proxyjump shell char", HostEntry{Host: "10.0.0.1", ProxyJump: "jump1;whoami"}},
		{"remote_serve_dir leading dash", HostEntry{Host: "10.0.0.1", RemoteServeDir: "-rf"}},
		{"remote_serve_dir control char", HostEntry{Host: "10.0.0.1", RemoteServeDir: "/tmp/a\x07b"}},
		{"remote_serve_dir quote", HostEntry{Host: "10.0.0.1", RemoteServeDir: "/tmp/a'b"}},
		{"remote_serve_dir subshell", HostEntry{Host: "10.0.0.1", RemoteServeDir: "/tmp/$(id)"}},
		{"remote_work_dir newline", HostEntry{Host: "10.0.0.1", RemoteWorkDir: "~/proj\nid"}},
		{"remote_work_dir NUL", HostEntry{Host: "10.0.0.1", RemoteWorkDir: "~/proj\x00"}},
		{"invalid tunnel inside host", HostEntry{Host: "10.0.0.1", Tunnels: []PortForwardRule{{LocalPort: 99999, RemotePort: 80}}}},
	}
	for _, tc := range badHosts {
		if err := tc.entry.Validate(); err == nil {
			t.Errorf("%s: expected Validate() error for %+v", tc.name, tc.entry)
		}
		if _, err := tc.entry.Target(); err == nil {
			t.Errorf("%s: expected Target() error", tc.name)
		}
		if _, err := tc.entry.BuildSSHArgs("id"); err == nil {
			t.Errorf("%s: expected BuildSSHArgs() error", tc.name)
		}
		if _, err := tc.entry.BuildSCPArgs("/tmp/a", "/tmp/b"); err == nil {
			t.Errorf("%s: expected BuildSCPArgs() error", tc.name)
		}
		if _, err := tc.entry.BuildInteractiveSSHCommand(); err == nil {
			t.Errorf("%s: expected BuildInteractiveSSHCommand() error", tc.name)
		}
	}

	// Valid multi-hop ProxyJump, IPv6, spaces/quotes in workdir, SCP args & error cases
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	full := HostEntry{
		Name:          "prod-v6",
		Host:          "2001:db8::10",
		User:          "deploy",
		Port:          2222,
		Auth:          "KEY",
		IdentityFile:  "~/.ssh/id_prod",
		ProxyJump:     "u1@bastion1:22, u2@bastion2:2200",
		ForwardAgent:  true,
		RemoteWorkDir: "~/team's repo/app",
	}
	if err := full.Validate(); err != nil {
		t.Fatalf("full host should be valid: %v", err)
	}
	if ep := full.DisplayEndpoint(); ep != "deploy@2001:db8::10:2222" {
		t.Fatalf("unexpected DisplayEndpoint: %q", ep)
	}

	sshArgs, err := full.BuildSSHArgs("echo", "ok")
	if err != nil {
		t.Fatalf("BuildSSHArgs: %v", err)
	}
	expectedIDPath := filepath.Join(tmpHome, ".ssh", "id_prod")
	joinedSSH := strings.Join(sshArgs, " ")
	for _, want := range []string{
		"-o BatchMode=yes",
		"-p 2222",
		"-i " + expectedIDPath,
		"-J u1@bastion1:22, u2@bastion2:2200",
		"-A",
		"-- deploy@2001:db8::10 echo ok",
	} {
		if !strings.Contains(joinedSSH, want) {
			t.Errorf("BuildSSHArgs missing %q in %v", want, sshArgs)
		}
	}

	scpArgs, err := full.BuildSCPArgs("/tmp/mycode-serve", "~/.mycode/remote/mycode-serve.upload")
	if err != nil {
		t.Fatalf("BuildSCPArgs: %v", err)
	}
	joinedSCP := strings.Join(scpArgs, " ")
	for _, want := range []string{
		"-o BatchMode=yes",
		"-P 2222",
		"-i " + expectedIDPath,
		"-J u1@bastion1:22, u2@bastion2:2200",
		"-- /tmp/mycode-serve deploy@2001:db8::10:~/.mycode/remote/mycode-serve.upload",
	} {
		if !strings.Contains(joinedSCP, want) {
			t.Errorf("BuildSCPArgs missing %q in %v", want, scpArgs)
		}
	}

	// SCP path validation guardrails
	for _, tc := range []struct {
		src, dst string
	}{
		{"", "/tmp/dst"},
		{"   ", "/tmp/dst"},
		{"-oProxyCommand=id", "/tmp/dst"},
		{"/tmp/src", ""},
		{"/tmp/src", "   "},
		{"/tmp/src", "-oEvil"},
		{"/tmp/src", "/tmp/dst\x00"},
		{"/tmp/src", "/tmp/dst\n"},
	} {
		if _, err := full.BuildSCPArgs(tc.src, tc.dst); err == nil {
			t.Errorf("BuildSCPArgs(%q, %q): expected error", tc.src, tc.dst)
		}
	}

	// Interactive command without RemoteWorkDir vs with RemoteWorkDir containing single quotes
	bare := HostEntry{Host: "devbox", User: "alice"}
	bareCmd, err := bare.BuildInteractiveSSHCommand()
	if err != nil {
		t.Fatalf("bare BuildInteractiveSSHCommand: %v", err)
	}
	if bareCmd != "ssh -- 'alice@devbox'" {
		t.Fatalf("unexpected bare interactive cmd: %q", bareCmd)
	}

	fullCmd, err := full.BuildInteractiveSSHCommand()
	if err != nil {
		t.Fatalf("full BuildInteractiveSSHCommand: %v", err)
	}
	if !strings.Contains(fullCmd, "-t -- 'deploy@2001:db8::10'") || !strings.Contains(fullCmd, `'\''`) {
		t.Fatalf("expected properly escaped single quote and -t in interactive cmd, got %q", fullCmd)
	}
}

func TestRemoteShellPathExprAndExpandLocalHome(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	if got := expandLocalHome("~"); got != tmpHome {
		t.Fatalf("expandLocalHome(~) = %q, want %q", got, tmpHome)
	}
	if got := expandLocalHome("~/keys/id_ed25519"); got != filepath.Join(tmpHome, "keys/id_ed25519") {
		t.Fatalf("expandLocalHome(~/...) = %q", got)
	}
	if got := expandLocalHome("/etc/ssh/key"); got != "/etc/ssh/key" {
		t.Fatalf("expandLocalHome(abs) = %q", got)
	}
	if got := expandLocalHome("relative/key"); got != "relative/key" {
		t.Fatalf("expandLocalHome(rel) = %q", got)
	}

	cases := []struct {
		in   string
		want string
	}{
		{"~", `"$HOME"`},
		{"  ~  ", `"$HOME"`},
		{"~/projects/my app", `"$HOME"/'projects/my app'`},
		{"~/it's/dir", `"$HOME"/'it'\''s/dir'`},
		{"/srv/mycode", `'/srv/mycode'`},
		{"/srv/o'reilly", `'/srv/o'\''reilly'`},
	}
	for _, tc := range cases {
		if got := remoteShellPathExpr(tc.in); got != tc.want {
			t.Errorf("remoteShellPathExpr(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseQuickSSHSpec(t *testing.T) {
	valid := []struct {
		raw      string
		wantUser string
		wantHost string
		wantPort int
	}{
		{"ubuntu@10.0.0.42", "ubuntu", "10.0.0.42", 22},
		{"ubuntu@10.0.0.42:2222", "ubuntu", "10.0.0.42", 2222},
		{"dev.internal:2200", "", "dev.internal", 2200},
		{"gpu-alias", "", "gpu-alias", 22},
		{"  ops@[::1]:2222  ", "ops", "::1", 2222},
		{"[2001:db8::5]:2201", "", "2001:db8::5", 2201},
		{"2001:db8::5", "", "2001:db8::5", 22},
	}
	for _, tc := range valid {
		got, err := ParseQuickSSHSpec(tc.raw)
		if err != nil {
			t.Errorf("ParseQuickSSHSpec(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if got.User != tc.wantUser || got.Host != tc.wantHost || got.Port != tc.wantPort || got.Source != "manual" {
			t.Errorf("ParseQuickSSHSpec(%q) = %+v, want user=%q host=%q port=%d", tc.raw, got, tc.wantUser, tc.wantHost, tc.wantPort)
		}
	}

	invalid := []string{
		"",
		"   ",
		"ubuntu@10.0.0.1:0",
		"ubuntu@10.0.0.1:70000",
		"ubuntu@10.0.0.1:notaport",
		"ubuntu@10.0.0.1:-22",
		"-p 2222 ubuntu@10.0.0.1",
		"-oProxyCommand=id",
		"ubuntu@-oProxyCommand=id",
		"-oUser=root@10.0.0.1",
		"a@b@c",
		"10.0.0.1;id",
		"10.0.0.1\nwhoami",
	}
	for _, raw := range invalid {
		if got, err := ParseQuickSSHSpec(raw); err == nil {
			t.Errorf("ParseQuickSSHSpec(%q) expected error, got %+v", raw, got)
		}
	}
}

func TestParseSSHConfigRecursiveCycleDepthAndDirectives(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	defPath, err := DefaultSSHConfigPath()
	if err != nil || defPath != filepath.Join(tmpHome, ".ssh", "config") {
		t.Fatalf("DefaultSSHConfigPath() = (%q, %v)", defPath, err)
	}

	// Non-existent file returns error
	if _, err := ParseSSHConfig(filepath.Join(tmpHome, "missing_config")); err == nil {
		t.Fatal("expected error parsing nonexistent SSH config")
	}

	// Test A -> B -> A mutual cycle, self-include, missing include, directory match, quoted include dir, and precedence
	rootDir := t.TempDir()
	subDir := filepath.Join(rootDir, "sub dir")
	nestedDir := filepath.Join(subDir, "ignored_subdir.conf")
	if err := os.MkdirAll(nestedDir, 0o700); err != nil {
		t.Fatal(err)
	}

	fileA := filepath.Join(rootDir, "config")
	fileB := filepath.Join(subDir, "b.conf")
	fileC := filepath.Join(subDir, "c.conf")

	if err := os.WriteFile(fileB, []byte(`
# Mutual cycle back to main config and self-include
Include ../config b.conf missing/*.conf
Host alpha
  HostName = 10.1.0.1 # inline comment
  User "ops"
  Port=2222
  IdentityFile "~/.ssh/id with space"
  ProxyJump none
  ForwardAgent yes
  # Second HostName in same block must not overwrite first
  HostName 10.9.9.9
  User ignored-second-user
  Port 9999
  IdentityFile ~/.ssh/ignored
`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(fileC, []byte(`
Host beta *.prod !beta-bad gamma
  HostName 10.2.0.2
  User ml
  ProxyJump "jump1.internal,jump2.internal"
  ForwardAgent no
Host bad-injected
  HostName -oProxyCommand=id
`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(fileA, []byte(`
Include "sub dir/*.conf"
Host *
  User default-wildcard-user
  Port 2299
Match host *.internal
  User match-user
Host alpha
  HostName 10.99.99.99
  User duplicate-should-be-skipped
Host bare-alias
  Port invalid-port
  ForwardAgent YES
`), 0o600); err != nil {
		t.Fatal(err)
	}

	hosts, err := ParseSSHConfig(fileA)
	if err != nil {
		t.Fatalf("ParseSSHConfig failed: %v", err)
	}
	// Expected concrete valid hosts: alpha (from b.conf), beta, gamma (from c.conf), bare-alias (from fileA)
	// Skipped: Host *, Match ..., duplicate alpha in fileA, *.prod, !beta-bad, bad-injected, ignored_subdir.conf directory.
	if len(hosts) != 4 {
		t.Fatalf("expected 4 hosts, got %d: %+v", len(hosts), hosts)
	}
	byName := make(map[string]HostEntry, len(hosts))
	for _, h := range hosts {
		byName[h.Name] = h
	}

	alpha := byName["alpha"]
	if alpha.Host != "10.1.0.1" || alpha.User != "ops" || alpha.Port != 2222 || alpha.IdentityFile != "~/.ssh/id with space" || alpha.ProxyJump != "" || !alpha.ForwardAgent {
		t.Fatalf("unexpected alpha entry: %+v", alpha)
	}
	beta := byName["beta"]
	gamma := byName["gamma"]
	if beta.Host != "10.2.0.2" || beta.ProxyJump != "jump1.internal,jump2.internal" || beta.ForwardAgent || gamma.Host != "10.2.0.2" {
		t.Fatalf("unexpected beta/gamma entries: beta=%+v gamma=%+v", beta, gamma)
	}
	bare := byName["bare-alias"]
	if bare.Host != "bare-alias" || bare.Port != 22 || !bare.ForwardAgent {
		t.Fatalf("unexpected bare-alias entry: %+v", bare)
	}

	// Test maxSSHIncludeDepth cap (chain of depth 0..10)
	depthDir := t.TempDir()
	for i := 0; i <= maxSSHIncludeDepth+2; i++ {
		var content strings.Builder
		if i < maxSSHIncludeDepth+2 {
			fmt.Fprintf(&content, "Include level_%d.conf\n", i+1)
		}
		fmt.Fprintf(&content, "Host node-%d\n  HostName 10.0.0.%d\n", i, i+1)
		p := filepath.Join(depthDir, fmt.Sprintf("level_%d.conf", i))
		if err := os.WriteFile(p, []byte(content.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	depthHosts, err := ParseSSHConfig(filepath.Join(depthDir, "level_0.conf"))
	if err != nil {
		t.Fatalf("ParseSSHConfig depth chain failed: %v", err)
	}
	// depth 0 includes depth 1 ... up to depth 8 (maxSSHIncludeDepth); depth 8 skips Include so level 9 & 10 are NOT parsed.
	depthNames := make(map[string]bool)
	for _, h := range depthHosts {
		depthNames[h.Name] = true
	}
	if !depthNames["node-0"] || !depthNames[fmt.Sprintf("node-%d", maxSSHIncludeDepth)] {
		t.Fatalf("expected nodes 0..%d to be parsed, got %v", maxSSHIncludeDepth, depthNames)
	}
	if depthNames[fmt.Sprintf("node-%d", maxSSHIncludeDepth+1)] {
		t.Fatalf("depth cap exceeded: node-%d should not have been included", maxSSHIncludeDepth+1)
	}

	// Direct parseSSHConfigRecursive guard when depth > maxSSHIncludeDepth
	if res, err := parseSSHConfigRecursive(fileA, maxSSHIncludeDepth+1, map[string]bool{}, map[string]bool{}); err != nil || len(res) != 0 {
		t.Fatalf("expected empty result beyond max depth, got (%v, %v)", res, err)
	}
}

func TestParseSSHConfigReaderAndHelpers(t *testing.T) {
	cfg := `
# Include should be ignored when baseDir is empty
Include /etc/ssh/ssh_config.d/*.conf
SingleTokenWithoutValue
Host "quoted-host"
  HostName="10.5.5.5" # comment after value
  User=dev
  IdentityFile="/path/with # hash/key"
`
	hosts, err := ParseSSHConfigReader(strings.NewReader(cfg))
	if err != nil {
		t.Fatalf("ParseSSHConfigReader: %v", err)
	}
	if len(hosts) != 1 {
		t.Fatalf("expected 1 host, got %+v", hosts)
	}
	h := hosts[0]
	if h.Name != "quoted-host" || h.Host != "10.5.5.5" || h.User != "dev" || h.IdentityFile != "/path/with # hash/key" {
		t.Fatalf("unexpected reader host: %+v", h)
	}

	// Test helper edge cases directly
	if got := stripSSHComment(`key "val # inside" # outside`); strings.TrimSpace(got) != `key "val # inside"` {
		t.Fatalf("stripSSHComment = %q", got)
	}
	if k, v, ok := splitSSHDirective("OnlyKey"); ok || k != "" || v != "" {
		t.Fatalf("expected false for single token directive, got (%q, %q, %v)", k, v, ok)
	}
	if fields := splitSSHFields(`a  "b c"	d`); len(fields) != 3 || fields[0] != "a" || fields[1] != "b c" || fields[2] != "d" {
		t.Fatalf("splitSSHFields = %#v", fields)
	}
	if got := sanitizeID("!!!"); got != "host" {
		t.Fatalf("sanitizeID('!!!') = %q, want 'host'", got)
	}
	if got := sanitizeID("  GPU_Box.01  "); got != "gpu_box-01" {
		t.Fatalf("sanitizeID = %q", got)
	}
}

func TestDefaultLegacyPrefsPathAndLoadLegacySSHServers(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	// MYCODE_HOME override (with tilde)
	t.Setenv("MYCODE_HOME", "~/custom-mycode")
	t.Setenv("MYCODE_DEV", "")
	if got := DefaultLegacyPrefsPath(); got != filepath.Join(tmpHome, "custom-mycode", "preferences.json") {
		t.Fatalf("MYCODE_HOME path = %q", got)
	}

	// Default prod vs dev
	t.Setenv("MYCODE_HOME", "")
	t.Setenv("MYCODE_DEV", "")
	prodPath := DefaultLegacyPrefsPath()
	if !strings.HasSuffix(prodPath, filepath.Join("mycode", "preferences.json")) {
		t.Fatalf("expected mycode/preferences.json, got %q", prodPath)
	}

	for _, devVal := range []string{"1", "true", "YES", "on"} {
		t.Setenv("MYCODE_DEV", devVal)
		devPath := DefaultLegacyPrefsPath()
		if !strings.HasSuffix(devPath, filepath.Join("mycode-dev", "preferences.json")) {
			t.Fatalf("MYCODE_DEV=%q: expected mycode-dev/preferences.json, got %q", devVal, devPath)
		}
	}

	// LoadLegacySSHServers edge cases
	if hosts, err := LoadLegacySSHServers(""); err != nil || hosts != nil {
		t.Fatalf("empty path = (%v, %v)", hosts, err)
	}
	if hosts, err := LoadLegacySSHServers(filepath.Join(tmpHome, "nonexistent.json")); err != nil || hosts != nil {
		t.Fatalf("nonexistent path = (%v, %v)", hosts, err)
	}
	// Passing a directory causes a non-NotExist read error
	if _, err := LoadLegacySSHServers(tmpHome); err == nil {
		t.Fatal("expected error reading directory as preferences.json")
	}

	// Malformed JSON
	badJSON := filepath.Join(tmpHome, "bad.json")
	if err := os.WriteFile(badJSON, []byte(`{"ssh_servers": [`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLegacySSHServers(badJSON); err == nil {
		t.Fatal("expected error for malformed JSON")
	}

	// Empty ssh_servers
	emptyJSON := filepath.Join(tmpHome, "empty.json")
	if err := os.WriteFile(emptyJSON, []byte(`{"ssh_servers":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if hosts, err := LoadLegacySSHServers(emptyJSON); err != nil || len(hosts) != 0 {
		t.Fatalf("empty ssh_servers = (%v, %v)", hosts, err)
	}

	// Mix of valid entries (default port vs custom port) and invalid entry (skipped)
	mixedJSON := filepath.Join(tmpHome, "mixed.json")
	payload := `{
  "ssh_servers": [
    {"id":"leg-1","name":"box-default","host":"10.0.1.10","user":"dev","remote_dir":"~/.mycode/srv"},
    {"id":"leg-bad","name":"evil","host":"-oProxyCommand=id"},
    {"id":"leg-2","name":"box-custom","host":"10.0.1.11","user":"ops","port":2222,"auth":"key","identity_file":"~/.ssh/id_ops","remote_port":9555}
  ]
}`
	if err := os.WriteFile(mixedJSON, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	hosts, err := LoadLegacySSHServers(mixedJSON)
	if err != nil {
		t.Fatalf("LoadLegacySSHServers mixed: %v", err)
	}
	if len(hosts) != 2 {
		t.Fatalf("expected 2 valid migrated hosts, got %d: %+v", len(hosts), hosts)
	}
	if hosts[0].RemoteServePort != defaultServePort || hosts[0].Source != "migrated" || len(hosts[0].Tunnels) != 1 || hosts[0].Tunnels[0].RemotePort != defaultServePort {
		t.Fatalf("unexpected first migrated host: %+v", hosts[0])
	}
	if hosts[1].Port != 2222 || hosts[1].Auth != "key" || hosts[1].RemoteServePort != 9555 || hosts[1].Tunnels[0].RemotePort != 9555 {
		t.Fatalf("unexpected second migrated host: %+v", hosts[1])
	}
}
