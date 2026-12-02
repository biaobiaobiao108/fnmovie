package app

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

const libraryCommandPrefix = "library:"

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

	var items []command.Item
	if state.Open {
		items = a.navigationCommands()
	}
	state.Label = "命令面板"
	state.Placeholder = "搜索命令"
	state.EmptyText = "没有匹配的命令"
	state.Width, state.Height = 560, min(288, float32(len(items))*52)
	theme := movieTheme()
	if secondary && state.Open {
		detailTheme := immersiveDetailTheme(ui.Color{})
		detailTheme.Accent, detailTheme.AccentText = theme.Accent, theme.AccentText
		theme = detailTheme
	}
	ui.Themed(c.Key("navigation-command-palette"), theme).Absolute().Size(0, 0).Background(ui.Transparent).Children(func() {
		if id, chosen := command.Palette(c, state, items); chosen {
			a.runNavigationCommand(id)
		}
	})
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
