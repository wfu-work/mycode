package capture

import (
	"fmt"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// These symbols remain loaded for the process lifetime. SCStream delegates
// and completion blocks may still be returning on framework-owned threads.
type ref = uintptr
type cmTime struct {
	Value int64
	Scale int32
	Flags uint32
	Epoch int64
}

var mac struct {
	mainDisplay   func() uint32
	sessionInfo   func() objc.ID
	preflight     func() bool
	request       func() bool
	release       func(ref)
	dict          func(ref, *ref, *ref, int, ref, ref) ref
	number        func(ref, int, *int32) ref
	pixelBuffer   func(ref) ref
	width, height func(ref) uintptr
	attachments   func(ref, bool) objc.ID
	description   func(ref) ref
	blockBuffer   func(ref) ref
	dataLength    func(ref) ref
	copyData      func(ref, ref, ref, *byte) int32
	parameterSet  func(ref, ref, **byte, *ref, *ref, *int32) int32

	create     func(ref, int32, int32, uint32, ref, ref, ref, ref, ref, *ref) int32
	set        func(ref, ref, ref) int32
	encode     func(ref, ref, cmTime, cmTime, ref, *uint32, objc.Block) int32
	finish     func(ref, cmTime) int32
	invalidate func(ref)

	yes, hardware, lowLatency, realtime, profile, baseline, fps, bitrate, keyInterval, forceFrame, frameStatus ref
	observer                                                                                                   objc.Class
}
var sel = objc.RegisterName

var load = sync.OnceValue(func() error {
	for _, name := range []string{"Foundation", "CoreGraphics", "CoreVideo", "CoreMedia", "VideoToolbox", "ScreenCaptureKit"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			return fmt.Errorf("%w (%s)", ErrUnsupported, name)
		}
	}
	class := objc.ID(objc.GetClass("SCShareableContent"))
	if class == 0 || !objc.Send[bool](class, sel("respondsToSelector:"), sel("getCurrentProcessShareableContentWithCompletionHandler:")) {
		return ErrUnsupported
	}

	var copyRef func(*ref, ref, uintptr) ref
	for name, dst := range map[string]any{
		"memcpy":                         &copyRef,
		"CGMainDisplayID":                &mac.mainDisplay,
		"CGSessionCopyCurrentDictionary": &mac.sessionInfo,
		"CGRequestScreenCaptureAccess":   &mac.request,
		"CGPreflightScreenCaptureAccess": &mac.preflight,
		"CFRelease":                      &mac.release,
		"CFDictionaryCreate":             &mac.dict,
		"CFNumberCreate":                 &mac.number,
		"CVPixelBufferGetWidth":          &mac.width, "CVPixelBufferGetHeight": &mac.height,
		"CMSampleBufferGetImageBuffer":                       &mac.pixelBuffer,
		"CMSampleBufferGetSampleAttachmentsArray":            &mac.attachments,
		"CMSampleBufferGetFormatDescription":                 &mac.description,
		"CMSampleBufferGetDataBuffer":                        &mac.blockBuffer,
		"CMBlockBufferGetDataLength":                         &mac.dataLength,
		"CMBlockBufferCopyDataBytes":                         &mac.copyData,
		"CMVideoFormatDescriptionGetH264ParameterSetAtIndex": &mac.parameterSet,
		"VTCompressionSessionCreate":                         &mac.create,
		"VTSessionSetProperty":                               &mac.set,
		"VTCompressionSessionEncodeFrameWithOutputHandler":   &mac.encode,
		"VTCompressionSessionCompleteFrames":                 &mac.finish,
		"VTCompressionSessionInvalidate":                     &mac.invalidate,
	} {
		fn, err := purego.Dlsym(purego.RTLD_DEFAULT, name)
		if err != nil {
			return fmt.Errorf("%w (%s)", ErrUnsupported, name)
		}
		purego.RegisterFunc(dst, fn)
	}
	// dlsym returns the address of each framework's exported CF reference.
	for name, dst := range map[string]*ref{
		"kCFBooleanTrue": &mac.yes,
		"kVTVideoEncoderSpecification_RequireHardwareAcceleratedVideoEncoder": &mac.hardware,
		"kVTVideoEncoderSpecification_EnableLowLatencyRateControl":            &mac.lowLatency,
		"kVTCompressionPropertyKey_RealTime":                                  &mac.realtime,
		"kVTCompressionPropertyKey_ProfileLevel":                              &mac.profile,
		"kVTProfileLevel_H264_ConstrainedBaseline_AutoLevel":                  &mac.baseline,
		"kVTCompressionPropertyKey_ExpectedFrameRate":                         &mac.fps,
		"kVTCompressionPropertyKey_AverageBitRate":                            &mac.bitrate,
		"kVTCompressionPropertyKey_MaxKeyFrameInterval":                       &mac.keyInterval,
		"kVTEncodeFrameOptionKey_ForceKeyFrame":                               &mac.forceFrame,
		"SCStreamFrameInfoStatus":                                             &mac.frameStatus,
	} {
		addr, err := purego.Dlsym(purego.RTLD_DEFAULT, name)
		if err != nil {
			return fmt.Errorf("%w (%s)", ErrUnsupported, name)
		}
		copyRef(dst, addr, 8) // macOS arm64 and amd64 are both LP64.
		if *dst == 0 {
			return fmt.Errorf("%w (%s)", ErrUnsupported, name)
		}
	}
	var err error
	mac.observer, err = objc.RegisterClass("MyCodeWindowStreamOutput", objc.GetClass("NSObject"),
		[]*objc.Protocol{objc.GetProtocol("SCStreamOutput"), objc.GetProtocol("SCStreamDelegate")}, nil,
		[]objc.MethodDef{
			{Cmd: sel("stream:didOutputSampleBuffer:ofType:"), Fn: receiveScreen},
			{Cmd: sel("stream:didStopWithError:"), Fn: streamError},
		})
	return err
})

func Status() (bool, error) {
	if err := load(); err != nil {
		return false, err
	}
	return mac.preflight(), nil
}

// RequestPermission must only be called by an explicit local user action.
func RequestPermission() {
	if err := load(); err == nil && !mac.preflight() {
		mac.request()
	}
}

func Unlocked() bool {
	if load() != nil {
		return false
	}
	defer pool()()
	info := mac.sessionInfo()
	if info == 0 {
		return false
	}
	defer mac.release(ref(info))
	return !objc.Send[bool](get(info, "CGSSessionScreenIsLocked"), sel("boolValue")) && objc.Send[bool](get(info, "kCGSSessionOnConsoleKey"), sel("boolValue"))
}
