package app

import (
	"log"
	"math"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	playerWindowMinWidth  = 320
	playerWindowMinHeight = 280
)

func (a *appState) playbackWindow() *mygo.Window {
	if a.playerWindow != nil {
		return a.playerWindow
	}
	return a.window
}

func (a *appState) createPlayerWindow(title string, requestID uint64) {
	if a.playerWindow != nil {
		return
	}
	bounds := mygo.Rectangle{Width: 1280, Height: 800}
	if a.window != nil {
		bounds = a.window.ContentBounds()
	}
	a.playerWindowRequest = requestID
	a.playerWindowSizedForRequest = 0
	a.playerWindow = mygo.NewWindow(mygo.WindowOptions{
		Title: title, X: bounds.X, Y: bounds.Y, Width: bounds.Width, Height: bounds.Height,
		MinWidth: playerWindowMinWidth, MinHeight: playerWindowMinHeight, TitleBarStyle: mygo.TitleBarHidden, TitleBarHeight: movieTitleBarHeight,
		BackgroundColor: "#000000", StateKey: "player", Content: ui.View(func(c *ui.Context) {
			if a.playerWindowRequest == requestID {
				a.playerWindowView(c)
			}
		}),
	})
	a.playerWindow.OnClose(func(e *mygo.CloseEvent) {
		e.PreventDefault()
		if e.Window == a.playerWindow {
			a.stopPlayback()
		}
	})
	window := a.playerWindow
	updateAspect := func() {
		if a.playerWindow == window && a.settings.LockPlaybackAspectRatio && a.playerVideoRatio > 0 {
			a.syncPlayerWindowAspect()
		}
	}
	window.OnMove(updateAspect)
	window.OnRestore(updateAspect)
	setWindowTheme(a.playerWindow)
	if err := a.playerWindow.SetIcon(appIconPNG); err != nil {
		log.Printf("set player window icon: %v", err)
	}
	a.registerPlayerOverlayHooks()
	a.playerWindow.Show()
}

func (a *appState) detachPlayerWindow() *mygo.Window {
	window := a.playerWindow
	a.playerWindow = nil
	a.playerWindowRequest = 0
	a.playerWindowSizedForRequest = 0
	a.playerVideoRatio, a.playerWindowRatio = 0, 0
	a.playerRatioSaveError = false
	a.taskbarButtons = playbackThumbState{}
	a.playbackLoadingPlayer = nil
	a.playerOverlayHooks = false
	return window
}

func (a *appState) updatePlayerVideoAspect(requestID uint64, snapshot PlayerSnapshot) {
	if a.playerWindow == nil || requestID == 0 || requestID != a.playerWindowRequest {
		return
	}
	ratio := 0.0
	if snapshot.VideoWidth > 0 && snapshot.VideoHeight > 0 {
		ratio = float64(snapshot.VideoWidth) / float64(snapshot.VideoHeight)
	}
	if a.playerVideoRatio != ratio {
		a.playerVideoRatio = ratio
		a.syncPlayerWindowAspect()
	}
}

func playableWindowAspect(ratio float64, area mygo.Rectangle) float64 {
	if ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) ||
		area.Width < playerWindowMinWidth || area.Height < playerWindowMinHeight ||
		float64(playerWindowMinWidth)/ratio > float64(area.Height) ||
		float64(playerWindowMinHeight)*ratio > float64(area.Width) {
		return 0
	}
	return ratio
}

func (a *appState) syncPlayerWindowAspect() {
	window := a.playerWindow
	if window == nil {
		return
	}
	ratio := 0.0
	if a.settings.LockPlaybackAspectRatio && a.playerVideoRatio > 0 {
		if window.IsMinimized() {
			return
		}
		bounds := window.ContentBounds()
		area := playerWindowWorkArea(bounds.X+bounds.Width/2, bounds.Y+bounds.Height/2)
		ratio = playableWindowAspect(a.playerVideoRatio, area)
	}
	if a.playerWindowRatio != ratio {
		window.SetAspectRatio(ratio)
		a.playerWindowRatio = ratio
	}
}

func (a *appState) savePlayerWindowAspect() {
	if err := SaveSettings(a.settings); err != nil {
		log.Printf("save player aspect ratio: %v", err)
		a.settings.LockPlaybackAspectRatio = !a.settings.LockPlaybackAspectRatio
		a.playerRatioSaveError = true
		return
	}
	a.playerRatioSaveError = false
	a.syncPlayerWindowAspect()
}

func (a *appState) sizePlayerWindowForVideo(requestID uint64, snapshot PlayerSnapshot) {
	window := a.playerWindow
	if window == nil || requestID == 0 || requestID != a.playerWindowRequest || a.playerWindowSizedForRequest == requestID || snapshot.VideoWidth <= 0 || snapshot.VideoHeight <= 0 {
		return
	}
	content := window.ContentBounds()
	centerX, centerY := content.X+content.Width/2, content.Y+content.Height/2
	workArea := playerWindowWorkArea(centerX, centerY)
	if workArea.Width <= 0 || workArea.Height <= 0 {
		workArea = mygo.Rectangle{Width: 1600, Height: 900}
	}
	maxWidth := max(1, int(float64(workArea.Width)*0.84))
	maxHeight := max(1, int(float64(workArea.Height)*0.84))
	aspect := float64(snapshot.VideoWidth) / float64(snapshot.VideoHeight)
	width, height := maxWidth, int(float64(maxWidth)/aspect)
	if height > maxHeight {
		height = maxHeight
		width = int(float64(height) * aspect)
	}
	width = min(workArea.Width, max(playerWindowMinWidth, width))
	height = min(workArea.Height, max(playerWindowMinHeight, height))
	x, y := centerX-width/2, centerY-height/2
	if workArea.Width >= width {
		x = min(max(x, workArea.X), workArea.X+workArea.Width-width)
	}
	if workArea.Height >= height {
		y = min(max(y, workArea.Y), workArea.Y+workArea.Height-height)
	}
	window.SetContentBounds(mygo.Rectangle{X: x, Y: y, Width: width, Height: height})
	a.playerWindowSizedForRequest = requestID
}

func playerWindowWorkArea(centerX, centerY int) mygo.Rectangle {
	displays := mygo.Screen.Displays()
	var nearest mygo.Rectangle
	nearestDistance := int64(^uint64(0) >> 1)
	for _, display := range displays {
		area := display.WorkArea
		if area.Width <= 0 || area.Height <= 0 {
			area = display.Bounds
		}
		if area.Width <= 0 || area.Height <= 0 {
			continue
		}
		if centerX >= area.X && centerX < area.X+area.Width && centerY >= area.Y && centerY < area.Y+area.Height {
			return area
		}
		dx := int64(0)
		if centerX < area.X {
			dx = int64(area.X - centerX)
		} else if centerX >= area.X+area.Width {
			dx = int64(centerX - (area.X + area.Width))
		}
		dy := int64(0)
		if centerY < area.Y {
			dy = int64(area.Y - centerY)
		} else if centerY >= area.Y+area.Height {
			dy = int64(centerY - (area.Y + area.Height))
		}
		distance := dx*dx + dy*dy
		if distance < nearestDistance {
			nearest, nearestDistance = area, distance
		}
	}
	return nearest
}

func (a *appState) playerWindowView(c *ui.Context) {
	c.SetTheme(movieTheme())
	c.Root().Background(ui.RGB(0, 0, 0))
	a.advancePlayerFullscreen(c)
	a.advancePlayerOverlayAnimation(c)
	a.playerView(c)
}
