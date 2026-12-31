//go:build darwin && desktop

package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/amuluze/kite/app"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(30 + x%200), G: uint8(40 + y%200), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writePNGToPasteboard(t *testing.T, pb uintptr, pngBytes []byte, asImageObject bool) {
	t.Helper()
	macOnLockedThread(func() {
		macSend(pb, "clearContents")
		dataObj := macNSDataFromBytes(pngBytes)
		if asImageObject {
			img := macSend(macSend(macClass("NSImage"), "alloc"), "initWithData:", dataObj)
			if img == 0 {
				t.Fatal("NSImage initWithData returned nil")
			}
			defer macSend(img, "release")
			arr := macSend(macClass("NSArray"), "arrayWithObject:", img)
			if !macSendBool(pb, "writeObjects:", arr) {
				t.Fatal("writeObjects NSImage failed")
			}
			return
		}
		if !macSendBool(pb, "setData:forType:", dataObj, macNSString("public.png")) {
			t.Fatal("setData public.png failed")
		}
	})
}

func TestClipboardImageBridgeUniquePasteboard(t *testing.T) {
	pngBytes := makeTestPNG(t, 37, 23)
	macOnLockedThread(func() {
		pb := macSend(macSend(macClass("NSPasteboard"), "pasteboardWithUniqueName"), "retain")
		if pb == 0 {
			t.Fatal("pasteboardWithUniqueName returned nil")
		}
		defer func() {
			macSend(pb, "releaseGlobally")
			macSend(pb, "release")
		}()

		// Text-only pasteboard must not be reported as an image.
		macSend(pb, "clearContents")
		if !macSendBool(pb, "setString:forType:", macNSString("plain text only"), macNSString("public.utf8-plain-text")) {
			t.Fatal("setString failed")
		}
		if data, mt, ok := readClipboardImageFromPasteboard(pb); ok || len(data) != 0 || mt != "" {
			t.Fatalf("text-only pasteboard returned image: len=%d mediaType=%q ok=%v", len(data), mt, ok)
		}

		// Raw PNG flavor path.
		writePNGToPasteboard(t, pb, pngBytes, false)
		got, mt, ok := readClipboardImageFromPasteboard(pb)
		if !ok || mt != "image/png" || !validPNGData(got) {
			t.Fatalf("PNG flavor read failed: mt=%q ok=%v bytes=%d", mt, ok, len(got))
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(got))
		if err != nil || cfg.Width != 37 || cfg.Height != 23 {
			t.Fatalf("PNG flavor dimensions = %+v err=%v, want 37x23", cfg, err)
		}

		// NSImage object path (exercises TIFF/NSImage -> PNG conversion).
		writePNGToPasteboard(t, pb, pngBytes, true)
		got2, mt2, ok2 := readClipboardImageFromPasteboard(pb)
		if !ok2 || mt2 != "image/png" || !validPNGData(got2) {
			t.Fatalf("NSImage flavor read failed: mt=%q ok=%v bytes=%d types=%v", mt2, ok2, len(got2), pbTypeStrings(pb))
		}
		cfg2, err := png.DecodeConfig(bytes.NewReader(got2))
		if err != nil || cfg2.Width != 37 || cfg2.Height != 23 {
			t.Fatalf("NSImage converted dimensions = %+v err=%v, want 37x23", cfg2, err)
		}
	})
}

type savedPBItem map[string][]byte

func snapshotPasteboard(pb uintptr) []savedPBItem {
	items := macSend(pb, "pasteboardItems")
	n := macSend(items, "count")
	out := make([]savedPBItem, 0, n)
	for i := range n {
		it := macSend(items, "objectAtIndex:", i)
		types := macSend(it, "types")
		nt := macSend(types, "count")
		rec := savedPBItem{}
		for j := range nt {
			tObj := macSend(types, "objectAtIndex:", j)
			name := macGoString(tObj)
			if name == "" {
				continue
			}
			if b, ok := macNSDataBytes(macSend(it, "dataForType:", tObj)); ok {
				rec[name] = b
			}
		}
		out = append(out, rec)
	}
	return out
}

func restorePasteboard(pb uintptr, saved []savedPBItem) {
	macSend(pb, "clearContents")
	arr := macSend(macSend(macClass("NSMutableArray"), "alloc"), "init")
	defer macSend(arr, "release")
	for _, rec := range saved {
		it := macSend(macSend(macClass("NSPasteboardItem"), "alloc"), "init")
		for typ, data := range rec {
			macSendBool(it, "setData:forType:", macNSDataFromBytes(data), macNSString(typ))
		}
		macSend(arr, "addObject:", it)
		macSend(it, "release")
	}
	macSend(pb, "writeObjects:", arr)
}

func TestReadClipboardImageGeneralPasteboardRoundTrip(t *testing.T) {
	macOnLockedThread(func() {
		pb := macSend(macClass("NSPasteboard"), "generalPasteboard")
		saved := snapshotPasteboard(pb)
		defer restorePasteboard(pb, saved)

		pngBytes := makeTestPNG(t, 29, 19)
		// Write as NSImage object so generalPasteboard path exercises image conversion.
		writePNGToPasteboard(t, pb, pngBytes, true)
		got, mt, ok := readClipboardImage()
		if !ok || mt != "image/png" || !validPNGData(got) {
			t.Fatalf("generalPasteboard image read failed: mt=%q ok=%v bytes=%d", mt, ok, len(got))
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(got))
		if err != nil || cfg.Width != 29 || cfg.Height != 19 {
			t.Fatalf("generalPasteboard image dimensions = %+v err=%v, want 29x19", cfg, err)
		}

		restorePasteboard(pb, saved)
		after := snapshotPasteboard(pb)
		if len(after) != len(saved) {
			t.Fatalf("restored pasteboard item count = %d, want %d", len(after), len(saved))
		}
	})
}

func TestAlignWindowTrafficLightsCentersButtons(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "GAX_DESKTOP_TL_CHILD=1")
	out, err := runCmdWithTimeout(cmd, 30*time.Second)
	t.Logf("traffic lights child output:\n%s", out)
	if err != nil {
		t.Fatalf("traffic lights child failed: %v", err)
	}
}

func runTrafficLightsChild() error {
	title := fmt.Sprintf("gax-tl-check-%d", os.Getpid())
	a := app.NewApp()
	keepRunning := false
	var w *app.Window
	cfg := app.Config{
		Title: title, Width: 1180, Height: 780, MinWidth: 800, MinHeight: 600,
		Resizable: true, TitleBarStyle: app.TitleBarHidden, TerminateAfterLastWindowClosed: &keepRunning,
	}
	var errCh = make(chan error, 1)
	view := func() { kuiBuildEmptyView() }
	w0, err := a.NewWindow(cfg, view)
	if err != nil {
		return fmt.Errorf("NewWindow: %w", err)
	}
	w = w0
	eng := w.Engine()
	go func() {
		time.Sleep(300 * time.Millisecond)
		if !eng.Post(func() {
			var checkErr error
			alignWindowTrafficLights(title, 44)
			content := macSend(macFindWindowByTitle(title), "contentView")
			contentInWin := macConvertRectToView(content, macGetRect(content, "bounds"), 0)
			topY := contentInWin.Origin.Y + contentInWin.Size.Height
			win := macFindWindowByTitle(title)
			if win == 0 || content == 0 {
				checkErr = fmt.Errorf("window or contentView missing")
			} else {
				for btnID := range uintptr(3) {
					btn := macSend(win, "standardWindowButton:", btnID)
					if btn == 0 {
						checkErr = fmt.Errorf("standardWindowButton %d missing", btnID)
						break
					}
					f := macGetRect(btn, "frame")
					inWin := macConvertRectToView(macSend(btn, "superview"), f, 0)
					centerY := inWin.Origin.Y + f.Size.Height/2
					dist := topY - centerY
					if dist < 22-0.6 || dist > 22+0.6 {
						checkErr = fmt.Errorf("button %d center distance from content top = %.2f, want 22.0", btnID, dist)
						break
					}
				}
			}
			errCh <- checkErr
			w.Close()
			a.Quit()
		}) {
			errCh <- fmt.Errorf("engine.Post failed")
			w.Close()
			a.Quit()
		}
	}()
	runErr := a.Run()
	if e := <-errCh; e != nil {
		return e
	}
	return runErr
}

// kuiBuildEmptyView keeps the test window content minimal; traffic lights are native controls.
func kuiBuildEmptyView() {}

func pbTypeStrings(pb uintptr) []string {
	arr := macSend(pb, "types")
	out := make([]string, 0, macSend(arr, "count"))
	for i := range macSend(arr, "count") {
		out = append(out, macGoString(macSend(arr, "objectAtIndex:", i)))
	}
	return out
}
