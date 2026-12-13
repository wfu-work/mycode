// Package sshremote implements pure-Go, zero-CGO remote development server
// discovery (~/.ssh/config parsing), strict OpenSSH argument validation,
// automatic headless mycode-serve deployment, and supervised local port tunnels.
package sshremote

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// DefaultRemotePort is the default loopback port on which remote mycode-serve listens.
	DefaultRemotePort = 9420
	// DefaultRemoteDir is the default remote install folder for the headless binary.
	DefaultRemoteDir = "~/.mycode/remote"
)

// Server describes one saved SSH remote development machine.
type Server struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Host         string `json:"host"`
	User         string `json:"user,omitempty"`
	Port         int    `json:"port,omitempty"`
	Auth         string `json:"auth,omitempty"` // "agent" (default) or "key"
	IdentityFile string `json:"identity_file,omitempty"`
	RemoteDir    string `json:"remote_dir,omitempty"`
	RemotePort   int    `json:"remote_port,omitempty"`
}

// Normalized returns a copy with defaults populated and surrounding whitespace trimmed.
func (s Server) Normalized() Server {
	s.ID = strings.TrimSpace(s.ID)
	s.Name = strings.TrimSpace(s.Name)
	s.Host = strings.TrimSpace(s.Host)
	s.User = strings.TrimSpace(s.User)
	s.Auth = strings.ToLower(strings.TrimSpace(s.Auth))
	s.IdentityFile = strings.TrimSpace(s.IdentityFile)
	s.RemoteDir = strings.TrimSpace(s.RemoteDir)
	if s.Name == "" {
		s.Name = s.Host
	}
	if s.Port == 0 {
		s.Port = 22
	}
	if s.Auth == "" {
		if s.IdentityFile != "" {
			s.Auth = "key"
		} else {
			s.Auth = "agent"
		}
	}
	if s.RemoteDir == "" {
		s.RemoteDir = DefaultRemoteDir
	}
	if s.RemotePort <= 0 {
		s.RemotePort = DefaultRemotePort
	}
	return s
}

// Validate rejects malformed fields and OpenSSH argument-injection attempts
// (such as leading '-', whitespace, control characters, or embedded '@').
func (s Server) Validate() error {
	host := strings.TrimSpace(s.Host)
	if host == "" {
		return errors.New("sshremote: host is required")
	}
	if err := validateSSHToken("host", host, true); err != nil {
		return err
	}
	if user := strings.TrimSpace(s.User); user != "" {
		if err := validateSSHToken("user", user, true); err != nil {
			return err
		}
	}
	if s.Port < 0 || s.Port > 65535 {
		return fmt.Errorf("sshremote: invalid ssh port %d", s.Port)
	}
	if s.RemotePort < 0 || s.RemotePort > 65535 {
		return fmt.Errorf("sshremote: invalid remote port %d", s.RemotePort)
	}
	if auth := strings.ToLower(strings.TrimSpace(s.Auth)); auth != "" && auth != "agent" && auth != "key" {
		return fmt.Errorf("sshremote: unsupported auth mode %q", s.Auth)
	}
	if idFile := strings.TrimSpace(s.IdentityFile); idFile != "" {
		if strings.HasPrefix(idFile, "-") {
			return errors.New("sshremote: identity file must not start with '-'")
		}
		if containsControlChar(idFile) {
			return errors.New("sshremote: identity file contains control characters")
		}
	}
	if dir := strings.TrimSpace(s.RemoteDir); dir != "" {
		if strings.HasPrefix(dir, "-") || containsControlChar(dir) || strings.ContainsAny(dir, ";|&`$()<>'\"\n\r") {
			return errors.New("sshremote: remote_dir contains unsafe characters")
		}
	}
	return nil
}

// Target returns "user@host" or "host" after validating s.
func (s Server) Target() (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	norm := s.Normalized()
	if norm.User != "" {
		return norm.User + "@" + norm.Host, nil
	}
	return norm.Host, nil
}

// BuildSSHArgs builds hardened OpenSSH arguments with `--` before the target
// so hostnames or options can never trigger OpenSSH flag injection.
func (s Server) BuildSSHArgs(extra ...string) ([]string, error) {
	target, err := s.Target()
	if err != nil {
		return nil, err
	}
	norm := s.Normalized()
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=10",
		"-o", "ServerAliveInterval=30",
		"-o", "ServerAliveCountMax=3",
	}
	if norm.Port != 22 {
		args = append(args, "-p", strconv.Itoa(norm.Port))
	}
	if norm.IdentityFile != "" {
		args = append(args, "-i", expandLocalHome(norm.IdentityFile))
	}
	args = append(args, "--", target)
	args = append(args, extra...)
	return args, nil
}

// BuildSCPArgs builds hardened scp arguments for uploading localSrc to remoteDst.
func (s Server) BuildSCPArgs(localSrc, remoteDst string) ([]string, error) {
	target, err := s.Target()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(localSrc) == "" || strings.HasPrefix(strings.TrimSpace(localSrc), "-") {
		return nil, errors.New("sshremote: invalid local source path")
	}
	if strings.TrimSpace(remoteDst) == "" || strings.HasPrefix(strings.TrimSpace(remoteDst), "-") || containsControlChar(remoteDst) {
		return nil, errors.New("sshremote: invalid remote destination path")
	}
	norm := s.Normalized()
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=10",
	}
	if norm.Port != 22 {
		args = append(args, "-P", strconv.Itoa(norm.Port))
	}
	if norm.IdentityFile != "" {
		args = append(args, "-i", expandLocalHome(norm.IdentityFile))
	}
	args = append(args, "--", localSrc, target+":"+remoteDst)
	return args, nil
}

func validateSSHToken(field, value string, rejectAt bool) error {
	if strings.HasPrefix(value, "-") {
		return fmt.Errorf("sshremote: %s must not start with '-'", field)
	}
	if containsControlChar(value) {
		return fmt.Errorf("sshremote: %s contains control characters", field)
	}
	if strings.ContainsAny(value, " \t\r\n;|&`$()<>'\"\\") {
		return fmt.Errorf("sshremote: %s contains unsafe whitespace or shell characters", field)
	}
	if rejectAt && strings.Contains(value, "@") {
		return fmt.Errorf("sshremote: %s must not contain '@'", field)
	}
	return nil
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func expandLocalHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
