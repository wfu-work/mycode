package agent

import (
	"fmt"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

type processGroup struct {
	mu  sync.Mutex
	job windows.Handle
}

func (p *agentProcess) startGroup() error {
	p.group.mu.Lock()
	// Assign the process to its job before it can spawn any descendants.
	p.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err := p.Cmd.Start(); err != nil {
		p.group.mu.Unlock()
		return err
	}
	err := p.attachJob()
	if err != nil {
		_ = p.Process.Kill()
	}
	p.group.mu.Unlock()
	if err != nil {
		_ = p.Wait()
	}
	return err
}

func (p *agentProcess) attachJob() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("create agent process job: %w", err)
	}
	p.group.job = job
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return fmt.Errorf("configure agent process job: %w", err)
	}
	var assignErr error
	if err := p.Process.WithHandle(func(handle uintptr) {
		assignErr = windows.AssignProcessToJobObject(job, windows.Handle(handle))
	}); err != nil {
		return fmt.Errorf("get agent process handle: %w", err)
	}
	if assignErr != nil {
		return fmt.Errorf("assign agent process to job: %w", assignErr)
	}
	if err := resumeProcess(uint32(p.Process.Pid)); err != nil {
		return fmt.Errorf("resume agent process: %w", err)
	}
	return nil
}

func resumeProcess(pid uint32) error {
	// os/exec retains the process handle and closes the initial thread
	// handle. A suspended process has only its initial thread.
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

func (p *agentProcess) terminate() bool { return false }

func (p *agentProcess) kill() error {
	p.group.mu.Lock()
	defer p.group.mu.Unlock()
	if p.group.job == 0 {
		return os.ErrProcessDone
	}
	if err := windows.CloseHandle(p.group.job); err != nil {
		return err
	}
	p.group.job = 0
	return nil
}

func (p *agentProcess) releaseGroup() {
	_ = p.kill()
}
