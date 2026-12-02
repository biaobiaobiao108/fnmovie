package app

import (
	"math"
	"testing"

	"github.com/egoist/mygo"
)

func TestPlayableWindowAspect(t *testing.T) {
	area := mygo.Rectangle{Width: 1280, Height: 720}
	for _, ratio := range []float64{16.0 / 9, 21.0 / 9, 9.0 / 16} {
		if got := playableWindowAspect(ratio, area); got != ratio {
			t.Errorf("ratio %.3f should fit the work area, got %.3f", ratio, got)
		}
	}
	for _, ratio := range []float64{0, math.NaN(), math.Inf(1), 1.0 / 3, 5} {
		if got := playableWindowAspect(ratio, area); got != 0 {
			t.Errorf("ratio %.3f should allow free resizing, got %.3f", ratio, got)
		}
	}
	if got := playableWindowAspect(16.0/9, mygo.Rectangle{Width: 600, Height: 200}); got != 0 {
		t.Fatal("window minimum height does not fit the work area")
	}
}

func TestPlaybackThumbnailControlsFollowCurrentSession(t *testing.T) {
	window := new(mygo.Window)
	other := new(mygo.Window)
	a := &appState{player: NewPlayer(), playerWindow: window, playerWindowRequest: 7}
	if playbackThumbButtons(a.playback).visible {
		t.Fatal("buttons shown before playback")
	}
	a.playback = PlaybackState{Active: true, Paused: true}
	a.taskbarButtons = playbackThumbButtons(a.playback)
	if !a.taskbarButtons.paused || !a.canRunThumbAction(window, 7, false) || a.canRunThumbAction(window, 7, true) {
		t.Fatal("unknown duration should allow resume, but not seeking")
	}
	a.playback.Duration = 90
	if !a.canRunThumbAction(window, 7, true) || a.canRunThumbAction(window, 6, true) || a.canRunThumbAction(other, 7, true) {
		t.Fatal("seek should run only on the current window and session")
	}
	a.playback.Error = "failed"
	if playbackThumbButtons(a.playback).visible || a.canRunThumbAction(window, 7, false) {
		t.Fatal("a failed playback should not expose executable taskbar buttons")
	}
}
