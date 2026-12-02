package app

import (
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

const libraryCommandPrefix = "library:"

type mediaCommand struct {
	command.Item
	run func()
}

func (a *appState) renderCommandPalette(c *ui.Context, secondary bool) {
	state := &a.commandPalette
	if a.loggedIn && !a.loginOpen && !a.detailSynopsisOpen {
		mods := ui.Alt
		if runtime.GOOS == "darwin" {
			mods = ui.Super
		}
		if !state.Open {
			c.OnWindowShortcut(mods, ui.KeySlash, func() { state.Open = true })
		}
	} else {
		state.Open = false
		state.Query = ""
	}

	if !state.Open {
		a.commandPaletteRows = 0
		command.Palette(c, state, nil)
		return
	}

	media := a.mediaCommands(c.Preferences().ReduceMotion)
	items := a.navigationCommands()
	mediaItems := make([]command.Item, 0, len(media))
	for _, entry := range media {
		mediaItems = append(mediaItems, entry.Item)
	}
	if secondary {
		items = slices.Insert(items, 0, mediaItems...)
	} else {
		items = slices.Insert(items, 2, mediaItems...)
	}
	theme := movieTheme()
	if secondary {
		detailTheme := immersiveDetailTheme(ui.Color{})
		detailTheme.Accent, detailTheme.AccentText = theme.Accent, theme.AccentText
		theme = detailTheme
	}
	if a.commandPaletteRows == 0 {
		a.commandPaletteRows = min(6, len(items))
	}
	state.Label = "命令面板"
	state.Placeholder = "搜索命令"
	state.EmptyText = "没有匹配的命令"
	// MyGo scrolls the selection into view using this same row height.
	rowHeight := max(float32(48), theme.FontSize*1.5+28)
	state.Width, state.Height = 560, float32(a.commandPaletteRows)*rowHeight
	ui.Themed(c.Key("navigation-command-palette"), theme).Absolute().Size(0, 0).Background(ui.Transparent).Children(func() {
		if id, chosen := command.Palette(c, state, items); chosen {
			a.commandPaletteRows = 0
			for _, entry := range media {
				if id == entry.ID {
					if !entry.Disabled {
						entry.run()
					}
					return
				}
			}
			a.runNavigationCommand(id)
		}
	})
}

func (a *appState) mediaCommands(reduceMotion bool) []mediaCommand {
	var entries []mediaCommand
	add := func(id, title, detail, keywords string, disabled bool, run func()) {
		entries = append(entries, mediaCommand{
			Item: command.Item{ID: id, Title: title, Detail: detail, Keywords: keywords, Disabled: disabled}, run: run,
		})
	}
	var favorite MediaItem
	switch {
	case a.selectedPerson != nil:
		person := a.selectedPerson
		favorite = MediaItem{ID: person.ID, Title: person.Name, Kind: "person", Favorite: person.Favorite}
	case a.selected != nil:
		item := *a.selected
		favorite = item
		playItem, available := a.detailPlaybackItem(item)
		if available && !a.playbackLoading && (a.playingItem == nil || a.playingItem.ID != playItem.ID || a.playback.Error != "") {
			title := "播放当前影片"
			if item.IsSeries {
				title = "播放本季首集"
			}
			add("media:play", title, playItem.Title, "立即播放 play", false, func() { a.startPlayback(playItem) })
		}
	case !a.playbackLoading:
		for _, record := range a.home.Continue {
			if record.RecordGUID != "" && (a.playingItem == nil || a.playingItem.ID != record.RecordGUID || a.playback.Error != "") {
				add("media:resume-recent", "继续播放最近观看", record.Media.Title, "续播 resume", false, func() { a.playContinue(record) })
				break
			}
		}
	}
	if favorite.ID != "" {
		title := "加入收藏"
		if favorite.Favorite {
			title = "取消收藏"
		}
		add("media:favorite", title, favorite.Title, "喜欢 favorite", a.favoriteUnavailable(favorite.ID), func() { a.toggleFavorite(favorite) })
	}
	if a.playbackLoading {
		add("media:cancel-prepare", "取消准备播放", a.playbackLoadingTitle, "停止 cancel", false, a.cancelPlaybackLoading)
	}
	if a.playback.Active && a.playback.Error == "" && a.player != nil {
		title := "暂停播放"
		if a.playback.Paused {
			title = "恢复播放"
		}
		action := func(id playerAction, title, keywords string, disabled bool) {
			add("player:"+string(id), title, "", keywords, disabled, func() {
				a.performPlayerAction(id, reduceMotion)
				if a.playerOverlayWindow != nil {
					a.playerOverlayWindow.Invalidate()
				}
			})
		}
		action(playerTogglePause, title, "播放 play pause resume", false)
		canSeek := playbackThumbButtons(a.playback).canSeek
		action(playerSeekBack, "快退 10 秒", "后退 rewind", !canSeek)
		action(playerSeekForward, "快进 10 秒", "前进 forward", !canSeek)
		title = "静音"
		if a.playback.Muted {
			title = "取消静音"
		}
		action(playerToggleMute, title, "音量 mute", false)
	}
	return entries
}

func (a *appState) navigationCommands() []command.Item {
	items := []command.Item{
		{ID: "favorites", Title: "我的收藏", Keywords: "喜欢 favorites"},
		{ID: "continue", Title: "继续观看", Keywords: "续播 历史 continue resume"},
	}
	seen := make(map[string]bool, len(a.libraries))
	names := make(map[string]int, len(a.libraries))
	for _, library := range a.libraries {
		if strings.TrimSpace(library.ID) != "" && !seen[library.ID] {
			seen[library.ID] = true
			names[library.Name]++
			item := command.Item{ID: libraryCommandPrefix + library.ID, Title: library.Name, Keywords: "影视库 切换 打开 " + library.Kind}
			if item.Title == "" {
				item.Title = "影视库"
				item.Detail = library.ID
			}
			items = append(items, item)
		}
	}
	for i := 2; i < len(items); i++ {
		if names[items[i].Title] > 1 {
			items[i].Detail = strings.TrimPrefix(items[i].ID, libraryCommandPrefix)
		}
	}
	return items
}

func (a *appState) runNavigationCommand(id string) {
	if !a.loggedIn || a.loginOpen || a.detailSynopsisOpen {
		return
	}
	switch id {
	case "favorites":
		a.navigateCatalog("favorites", "", false)
	case "continue":
		a.navigateCatalog("home", "", true)
	default:
		if libraryID, ok := strings.CutPrefix(id, libraryCommandPrefix); ok && strings.TrimSpace(libraryID) != "" {
			for _, library := range a.libraries {
				if library.ID == libraryID {
					a.navigateCatalog("library", libraryID, false)
					return
				}
			}
		}
	}
}
