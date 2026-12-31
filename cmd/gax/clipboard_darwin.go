//go:build darwin && desktop

package main

import (
	"bytes"
	"image/png"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"structs"
)

type macPoint struct {
	_    structs.HostLayout
	X, Y float64
}

type macSize struct {
	_             structs.HostLayout
	Width, Height float64
}

type macRect struct {
	_      structs.HostLayout
	Origin macPoint
	Size   macSize
}

var (
	macObjcOnce     sync.Once
	macObjcErr      error
	macMsgSendAddr  uintptr
	macMsgStret     uintptr
	macSetRectFn    func(objc.ID, objc.SEL, macRect)
	macGetRectFn    func(objc.ID, objc.SEL) macRect
	macConvRectFn   func(objc.ID, objc.SEL, macRect, objc.ID) macRect
	macGetRectAddr  uintptr
	macConvRectAddr uintptr

	macSelMu    sync.RWMutex
	macSelCache = map[string]objc.SEL{}
)

func macLoadObjC() {
	macObjcOnce.Do(func() {
		if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
			macObjcErr = err
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_GLOBAL|purego.RTLD_NOW); err != nil {
			macObjcErr = err
			return
		}
		macMsgSendAddr, macObjcErr = purego.Dlsym(purego.RTLD_DEFAULT, "objc_msgSend")
		if macObjcErr != nil {
			return
		}
		macMsgStret = macMsgSendAddr
		if runtime.GOARCH == "amd64" {
			macMsgStret, macObjcErr = purego.Dlsym(purego.RTLD_DEFAULT, "objc_msgSend_stret")
			if macObjcErr != nil {
				return
			}
		}
		macGetRectAddr = macMsgSendAddr
		macConvRectAddr = macMsgSendAddr
		// NSRect is 32 bytes (> 16) and returned via sret on SysV x86_64.
		macGetRectAddr = macMsgStret
		macConvRectAddr = macMsgStret
		purego.RegisterFunc(&macSetRectFn, macMsgSendAddr)
		purego.RegisterFunc(&macGetRectFn, macGetRectAddr)
		purego.RegisterFunc(&macConvRectFn, macConvRectAddr)
	})
}

func macSel(name string) objc.SEL {
	macSelMu.RLock()
	s := macSelCache[name]
	macSelMu.RUnlock()
	if s != 0 {
		return s
	}
	s = objc.RegisterName(name)
	macSelMu.Lock()
	macSelCache[name] = s
	macSelMu.Unlock()
	return s
}

func macClass(name string) uintptr {
	macLoadObjC()
	return uintptr(objc.GetClass(name))
}

//go:uintptrescapes
func macSend(obj uintptr, selName string, args ...uintptr) uintptr {
	macLoadObjC()
	if obj == 0 || macMsgSendAddr == 0 {
		return 0
	}
	a := [12]uintptr{obj, uintptr(macSel(selName))}
	n := copy(a[2:], args)
	r, _, _ := purego.SyscallN(macMsgSendAddr, a[:n+2]...)
	return r
}

func macSendBool(obj uintptr, selName string, args ...uintptr) bool {
	return byte(macSend(obj, selName, args...)&0xff) != 0
}

func macGetRect(obj uintptr, selName string) macRect {
	macLoadObjC()
	if obj == 0 || macGetRectFn == nil {
		return macRect{}
	}
	return macGetRectFn(objc.ID(obj), macSel(selName))
}

func macConvertRectToView(obj uintptr, r macRect, toView uintptr) macRect {
	macLoadObjC()
	if obj == 0 || macConvRectFn == nil {
		return macRect{}
	}
	return macConvRectFn(objc.ID(obj), macSel("convertRect:toView:"), r, objc.ID(toView))
}

func macConvertRectFromView(obj uintptr, r macRect, fromView uintptr) macRect {
	macLoadObjC()
	if obj == 0 || macConvRectFn == nil {
		return macRect{}
	}
	return macConvRectFn(objc.ID(obj), macSel("convertRect:fromView:"), r, objc.ID(fromView))
}

func macSetFrame(obj uintptr, r macRect) {
	macLoadObjC()
	if obj != 0 && macSetRectFn != nil {
		macSetRectFn(objc.ID(obj), macSel("setFrame:"), r)
	}
}

func macPushPool() uintptr {
	return macSend(macSend(macClass("NSAutoreleasePool"), "alloc"), "init")
}

func macDrainPool(pool uintptr) {
	if pool != 0 {
		macSend(pool, "drain")
	}
}

// macOnLockedThread runs fn on a locked OS thread with its own autorelease
// pool. NSAutoreleasePool is thread-affine while purego syscalls are Go
// scheduling points, so an unlocked goroutine can migrate between macPushPool
// and macDrainPool and drain a pool created on another thread (SIGSEGV).
func macOnLockedThread(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := macPushPool()
	defer macDrainPool(pool)
	fn()
}

func macNSString(s string) uintptr {
	b := append([]byte(s), 0)
	p := macSend(macClass("NSString"), "stringWithUTF8String:", uintptr(unsafe.Pointer(&b[0])))
	runtime.KeepAlive(b)
	return p
}

// macGoString copies an NSString into a Go buffer through dataUsingEncoding:
// (UTF-8) so no ObjC-owned pointer is dereferenced and no uintptr is converted
// back to unsafe.Pointer. respondsToSelector: keeps a non-string pasteboard
// object from raising an uncaught NSException, which would abort the process.
func macGoString(s uintptr) string {
	if s == 0 || !macSendBool(s, "respondsToSelector:", uintptr(macSel("dataUsingEncoding:"))) {
		return ""
	}
	b, ok := macNSDataBytes(macSend(s, "dataUsingEncoding:", 4)) // NSUTF8StringEncoding
	if !ok {
		return ""
	}
	return string(b)
}

func macNSDataFromBytes(b []byte) uintptr {
	if len(b) == 0 {
		return macSend(macClass("NSData"), "data")
	}
	p := macSend(macClass("NSData"), "dataWithBytes:length:", uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	runtime.KeepAlive(b)
	return p
}

// macNSDataBytes copies NSData into a Go buffer through getBytes:length: rather
// than dereferencing the ObjC-owned bytes pointer.
func macNSDataBytes(d uintptr) ([]byte, bool) {
	if d == 0 || !macSendBool(d, "respondsToSelector:", uintptr(macSel("getBytes:length:"))) {
		return nil, false
	}
	n := macSend(d, "length")
	if n == 0 {
		return nil, false
	}
	out := make([]byte, int(n))
	macSend(d, "getBytes:length:", uintptr(unsafe.Pointer(&out[0])), n)
	runtime.KeepAlive(out)
	return out, true
}

func validPNGData(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	_, err := png.DecodeConfig(bytes.NewReader(b))
	return err == nil
}

func macTIFFDataToPNG(tiff uintptr) []byte {
	if tiff == 0 {
		return nil
	}
	rep := macSend(macClass("NSBitmapImageRep"), "imageRepWithData:", tiff)
	if rep == 0 {
		return nil
	}
	// NSBitmapImageFileTypePNG == 4 (verified against AppKit NSBitmapImageRep.h).
	pngData := macSend(rep, "representationUsingType:properties:", 4, 0)
	out, ok := macNSDataBytes(pngData)
	if !ok || !validPNGData(out) {
		return nil
	}
	return out
}

func macPasteboardPNG(pb uintptr) ([]byte, string, bool) {
	if pb == 0 {
		return nil, "", false
	}
	// 1. Native PNG pasteboard flavor.
	d := macSend(pb, "dataForType:", macNSString("public.png"))
	if raw, ok := macNSDataBytes(d); ok && validPNGData(raw) {
		return raw, "image/png", true
	}
	// 2. TIFF flavor decoded by NSBitmapImageRep and re-encoded as PNG.
	if tiff, ok := macNSDataBytes(macSend(pb, "dataForType:", macNSString("public.tiff"))); ok {
		if pngBytes := macTIFFDataToPNG(macNSDataFromBytes(tiff)); len(pngBytes) > 0 {
			return pngBytes, "image/png", true
		}
	}
	// 3. NSImage object read (handles NSImage / image file URLs on pasteboard).
	imgCls := uintptr(objc.GetClass("NSImage"))
	classes := macSend(macClass("NSArray"), "arrayWithObject:", imgCls)
	imgs := macSend(pb, "readObjectsForClasses:options:", classes, 0)
	if macSend(imgs, "count") > 0 {
		img := macSend(imgs, "objectAtIndex:", 0)
		if pngBytes := macTIFFDataToPNG(macSend(img, "TIFFRepresentation")); len(pngBytes) > 0 {
			return pngBytes, "image/png", true
		}
	}
	return nil, "", false
}

func readClipboardImageFromPasteboard(pb uintptr) ([]byte, string, bool) {
	var data []byte
	var mediaType string
	var ok bool
	macOnLockedThread(func() {
		data, mediaType, ok = macPasteboardPNG(pb)
	})
	return data, mediaType, ok
}

func readClipboardImage() ([]byte, string, bool) {
	var data []byte
	var mediaType string
	var ok bool
	macOnLockedThread(func() {
		pb := macSend(macClass("NSPasteboard"), "generalPasteboard")
		data, mediaType, ok = macPasteboardPNG(pb)
	})
	return data, mediaType, ok
}
