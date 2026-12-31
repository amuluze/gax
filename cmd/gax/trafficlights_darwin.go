//go:build darwin && desktop

package main

func alignWindowTrafficLights(title string, titleBarHeight float64) {
	macOnLockedThread(func() { alignWindowTrafficLightsLocked(title, titleBarHeight) })
}

func alignWindowTrafficLightsLocked(title string, titleBarHeight float64) {
	win := macFindWindowByTitle(title)
	if win == 0 || titleBarHeight <= 0 {
		return
	}
	content := macSend(win, "contentView")
	if content == 0 {
		return
	}
	contentBounds := macGetRect(content, "bounds")
	contentInWin := macConvertRectToView(content, contentBounds, 0)
	topY := contentInWin.Origin.Y + contentInWin.Size.Height
	targetCenterY := topY - titleBarHeight/2
	for btnID := range uintptr(3) {
		btn := macSend(win, "standardWindowButton:", btnID)
		if btn == 0 {
			continue
		}
		f := macGetRect(btn, "frame")
		sv := macSend(btn, "superview")
		wantInWin := macRect{Origin: macPoint{X: 0, Y: targetCenterY - f.Size.Height/2}, Size: f.Size}
		wantInSV := macConvertRectFromView(sv, wantInWin, 0)
		f.Origin.Y = wantInSV.Origin.Y
		macSetFrame(btn, f)
	}
}

func macFindWindowByTitle(title string) uintptr {
	nsApp := macSend(macClass("NSApplication"), "sharedApplication")
	wins := macSend(nsApp, "windows")
	n := macSend(wins, "count")
	if n == 0 {
		return 0
	}
	var fallback uintptr
	for i := uintptr(0); i < n; i++ {
		w := macSend(wins, "objectAtIndex:", i)
		if fallback == 0 {
			fallback = w
		}
		if macGoString(macSend(w, "title")) == title {
			return w
		}
	}
	if n == 1 {
		return fallback
	}
	return 0
}
