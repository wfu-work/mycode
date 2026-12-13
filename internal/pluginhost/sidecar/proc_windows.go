//go:build windows

package sidecar

import (
	"fmt"
	"os"
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

type managedProc struct {
	*exec.Cmd
	mu  sync.Mutex
	job windows.Handle
}

func wrapCmd(cmd *exec.Cmd) *managedProc {
	return &managedProc{Cmd: cmd}
}

func (p *managedProc) startGroup() error {
	p.mu.Lock()
	if p.SysProcAttr == nil {
		p.SysProcAttr = &windows.SysProcAttr{}
	}
	// Start suspended so the process joins the Job Object before spawning any children.
	p.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW
	if err := p.Cmd.Start(); err != nil {
		p.mu.Unlock()
		return err
	}
	err := p.attachJobLocked()
	if err != nil {
		_ = p.Process.Kill()
	}
	p.mu.Unlock()
	if err != nil {
		_ = p.Wait()
	}
	return err
}

func (p *managedProc) attachJobLocked() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("sidecar: create windows job object: %w", err)
	}
	p.job = job
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)),
		uint32(unsafe.Sizeof(limits)),
	); err != nil {
		_ = windows.CloseHandle(job)
		p.job = 0
		return fmt.Errorf("sidecar: configure windows job object: %w", err)
	}
	var assignErr error
	if err := p.Process.WithHandle(func(handle uintptr) {
		assignErr = windows.AssignProcessToJobObject(job, windows.Handle(handle))
	}); err != nil {
		_ = windows.CloseHandle(job)
		p.job = 0
		return fmt.Errorf("sidecar: acquire process handle: %w", err)
	}
	if assignErr != nil {
		_ = windows.CloseHandle(job)
		p.job = 0
		return fmt.Errorf("sidecar: assign process to job object: %w", assignErr)
	}
	if err := resumeMainThread(uint32(p.Process.Pid)); err != nil {
		_ = windows.CloseHandle(job)
		p.job = 0
		return fmt.Errorf("sidecar: resume suspended process: %w", err)
	}
	return nil
}

func resumeMainThread(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err := windows.Thread32First(snapshot, &entry); ; err = windows.Thread32Next(snapshot, &entry) {
		if err != nil {
			return err
		}
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(thread)
		_, err = windows.ResumeThread(thread)
		return err
	}
}

func (p *managedProc) terminateGroup() {}

func (p *managedProc) killGroup() error {
	if p == nil {
		return os.ErrProcessDone
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.job == 0 {
		if p.Cmd != nil && p.Process != nil {
			return p.Process.Kill()
		}
		return os.ErrProcessDone
	}
	err := windows.CloseHandle(p.job)
	p.job = 0
	return err
}

func (p *managedProc) releaseGroup() {
	_ = p.killGroup()
}
