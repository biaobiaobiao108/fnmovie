package app

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"math"
	"runtime"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type playbackThumbState struct {
	visible, paused, canSeek bool
}

func playbackThumbButtons(playback PlaybackState) playbackThumbState {
	if !playback.Active || playback.Error != "" {
		return playbackThumbState{}
	}
	return playbackThumbState{
		visible: true, paused: playback.Paused,
		canSeek: playback.Duration > 0 && !math.IsInf(playback.Duration, 0),
	}
}

var playbackThumbIcons = sync.OnceValues(func() (map[string][]byte, error) {
	icons := make(map[string][]byte, 4)
	seekNumber := ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.2" stroke-linecap="round" stroke-linejoin="round"><path d="m8 11 1.5-1.5V16M8.2 16h2.6"/><rect x="12.6" y="9.5" width="3.4" height="6.5" rx="1.6"/></svg>`)).Image(32, 32, color.White)
	for _, name := range []string{"seek-back-10", "play", "pause", "seek-forward-10"} {
		icon := playerOverlayIcons[name].Image(32, 32, color.White)
		if name == "seek-back-10" || name == "seek-forward-10" {
			draw.Draw(icon, icon.Bounds(), seekNumber, image.Point{}, draw.Over)
		}
		// An outline keeps these marks legible on light and dark thumbnails.
		bitmap := image.NewRGBA(icon.Bounds())
		ink := image.NewUniform(color.NRGBA{R: 24, G: 27, B: 32, A: 255})
		for _, offset := range []image.Point{{X: -1}, {X: 1}, {Y: -1}, {Y: 1}} {
			draw.DrawMask(bitmap, icon.Bounds().Add(offset), ink, image.Point{}, icon, image.Point{}, draw.Over)
		}
		draw.Draw(bitmap, bitmap.Bounds(), icon, image.Point{}, draw.Over)
		var data bytes.Buffer
		if err := png.Encode(&data, bitmap); err != nil {
			return nil, err
		}
		icons[name] = data.Bytes()
	}
	return icons, nil
})

func (a *appState) syncPlaybackThumbBar() {
	a.setPlaybackThumbBar(playbackThumbButtons(a.playback))
}

func (a *appState) hidePlaybackThumbBar() {
	a.setPlaybackThumbBar(playbackThumbState{})
}

func (a *appState) setPlaybackThumbBar(state playbackThumbState) {
	window := a.playerWindow
	if runtime.GOOS != "windows" || window == nil || state == a.taskbarButtons {
		return
	}
	a.taskbarButtons = state
	icons, err := playbackThumbIcons()
	if err != nil {
		log.Printf("draw playback taskbar icons: %v", err)
		return
	}
	playIcon := "pause"
	if state.paused {
		playIcon = "play"
	}
	requestID := a.playerWindowRequest
	button := func(icon string, action playerAction, seek bool) mygo.ThumbButton {
		return mygo.ThumbButton{
			Icon: icons[icon], Hidden: !state.visible, Disabled: seek && !state.canSeek,
			Click: func(_ *mygo.ThumbButton, clicked *mygo.Window) {
				if a.canRunThumbAction(clicked, requestID, seek) {
					a.performPlayerAction(action, false)
					if a.playerOverlayWindow != nil {
						a.playerOverlayWindow.Invalidate()
					}
				}
			},
		}
	}
	if err := window.SetThumbBar([]mygo.ThumbButton{
		button("seek-back-10", playerSeekBack, true),
		button(playIcon, playerTogglePause, false),
		button("seek-forward-10", playerSeekForward, true),
	}); err != nil {
		log.Printf("set playback taskbar buttons: %v", err)
	}
}

func (a *appState) canRunThumbAction(window *mygo.Window, requestID uint64, seek bool) bool {
	if window == nil || window != a.playerWindow || requestID == 0 || requestID != a.playerWindowRequest || a.player == nil {
		return false
	}
	state := playbackThumbButtons(a.playback)
	return a.taskbarButtons.visible && state.visible && (!seek || state.canSeek)
}
