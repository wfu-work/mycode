//go:build darwin

package main

import (
	"sync"
	"time"

	"github.com/ebitengine/purego"
)

type darwinPermSyms struct {
	once             sync.Once
	axTrusted        func() bool
	cgPreflight      func() bool
	cgRequestScreen  func() bool
	loadErr          string
}

var macPermSyms darwinPermSyms

func (d *darwinPermSyms) init() {
	d.once.Do(func() {
		if lib, err := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err == nil {
			if sym, serr := purego.Dlsym(lib, "AXIsProcessTrusted"); serr == nil && sym != 0 {
				purego.RegisterFunc(&d.axTrusted, sym)
			}
		} else {
			d.loadErr = err.Error()
		}
		if lib, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err == nil {
			if sym, serr := purego.Dlsym(lib, "CGPreflightScreenCaptureAccess"); serr == nil && sym != 0 {
				purego.RegisterFunc(&d.cgPreflight, sym)
			}
			if sym, serr := purego.Dlsym(lib, "CGRequestScreenCaptureAccess"); serr == nil && sym != 0 {
				purego.RegisterFunc(&d.cgRequestScreen, sym)
			}
		} else if d.loadErr == "" {
			d.loadErr = err.Error()
		}
	})
}

func probeMacOSPermissions(requestScreen bool) PermissionStatus {
	macPermSyms.init()
	st := PermissionStatus{
		Supported: true,
		CheckedAt: time.Now().UTC(),
		Note:      macPermSyms.loadErr,
	}
	if macPermSyms.axTrusted != nil {
		st.Accessibility = macPermSyms.axTrusted()
	}
	if requestScreen && macPermSyms.cgRequestScreen != nil {
		st.ScreenRecording = macPermSyms.cgRequestScreen()
	} else if macPermSyms.cgPreflight != nil {
		st.ScreenRecording = macPermSyms.cgPreflight()
	}
	return st
}
