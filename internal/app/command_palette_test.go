package app

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestCommandPaletteScrollsOnlyAfterLastWholeRow(t *testing.T) {
	a := &appState{loggedIn: true}
	for i := range 12 {
		a.libraries = append(a.libraries, MediaLibrary{ID: fmt.Sprint(i), Name: fmt.Sprintf("测试库 %02d", i)})
	}
	a.commandPalette.Open = true
	tester := ui.NewTester(func(c *ui.Context) { a.renderCommandPalette(c, false) }, 960, 640)
	tester.Frame()
	first, _ := tester.Find("我的收藏")
	field, _ := tester.Find("命令面板")
	for range 5 {
		tester.Key(0, ui.KeyDown)
	}
	if after, ok := tester.Find("我的收藏"); !ok || after != first {
		t.Fatalf("selection inside the six visible rows scrolled the results: before=%+v after=%+v", first, after)
	}
	tester.Key(0, ui.KeyDown)
	if after, _ := tester.Find("命令面板"); after != field || field.H <= 0 {
		t.Fatalf("scrolling moved the command field: before=%+v after=%+v", field, after)
	}
	if after, ok := tester.Find("我的收藏"); ok && after.H > 0 {
		t.Fatalf("the first row should leave the viewport when the seventh row is selected: %+v", after)
	}
	tester.Key(0, ui.KeyPageDown)
	tester.Key(0, ui.KeyPageUp)
	if after, _ := tester.Find("命令面板"); after != field {
		t.Fatalf("page navigation moved the panel: before=%+v after=%+v", field, after)
	}
}

func TestCommandPaletteShowsActionsForCurrentMedia(t *testing.T) {
	a := &appState{loggedIn: true, player: NewPlayer()}
	commands := func() map[string]mediaCommand {
		result := map[string]mediaCommand{}
		for _, entry := range a.mediaCommands(true) {
			result[entry.ID] = entry
		}
		return result
	}
	a.selected = &MediaItem{ID: "movie", Title: "影片"}
	if got := commands(); got["media:play"].Detail != "影片" || got["media:favorite"].Title != "加入收藏" {
		t.Fatalf("movie actions are missing: %v", got)
	}
	a.selected = &MediaItem{ID: "series", IsSeries: true, Favorite: true}
	a.seriesEpisodes = []MediaItem{{ID: "episode", Title: "第一集"}}
	if got := commands(); got["media:play"].Title != "播放本季首集" || got["media:play"].Detail != "第一集" || got["media:favorite"].Title != "取消收藏" {
		t.Fatalf("series actions do not use the current season: %v", got)
	}
	a.selectedPerson = &CastMember{ID: "person", Name: "演员"}
	a.personFavoriteLoading = true
	if got := commands(); len(got) != 1 || got["media:favorite"].Detail != "演员" || !got["media:favorite"].Disabled {
		t.Fatalf("person actions exposed the previous series or ignored pending status: %v", got)
	}
	a.selected, a.selectedPerson = nil, nil
	a.playbackLoading = true
	a.commandPalette.Open, a.commandPalette.Query = true, "取消准备播放"
	tester := ui.NewTester(func(c *ui.Context) { a.renderCommandPalette(c, false) }, 960, 640)
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	if a.playbackLoading || a.commandPalette.Open {
		t.Fatal("enter did not dispatch cancel playback preparation")
	}
	a.playback = PlaybackState{Active: true, Paused: true}
	got := commands()
	if got["player:pause"].Title != "恢复播放" || !got["player:seek-forward"].Disabled {
		t.Fatalf("player commands do not reflect its state: %v", got)
	}
	got["player:pause"].run()
	if a.playback.Paused {
		t.Fatal("resume command did not use the player's transport action")
	}
}

func TestCommandPaletteKeepsSearchSeparateAndRestoresFocus(t *testing.T) {
	a := &appState{section: "home", loggedIn: true}
	a.libraries = []MediaLibrary{
		{ID: "movies-a", Name: "我的影片", Kind: "movie"},
		{ID: "movies-b", Name: "我的影片", Kind: "movie"},
		{ID: "series", Name: strings.Repeat("很长的剧集库名", 25), Kind: "tv"},
	}
	mods := ui.Alt
	if runtime.GOOS == "darwin" {
		mods = ui.Super
	}
	for _, width := range []int{960, 1440} {
		tester := ui.NewTester(a.view, width, 640)
		tester.SetPreferences(ui.Preferences{ReduceMotion: true})
		if err := tester.Click("全局搜索"); err != nil {
			t.Fatal(err)
		}
		tester.Key(mods, ui.KeySlash)
		tester.Frame()
		if !a.commandPalette.Open || !tester.Focused("命令面板") {
			t.Fatalf("command palette did not open and focus its search: %v", tester.Texts())
		}
		tester.Type("我的影片")
		if a.query != "" || a.commandPalette.Query != "我的影片" || !tester.HasText("movies-b") {
			t.Fatalf("command filtering changed catalog search or hid a duplicate: %v", tester.Texts())
		}
		tester.Key(0, ui.KeyEscape)
		tester.Frame()
		if a.commandPalette.Open || !tester.Focused("全局搜索") {
			t.Fatal("Escape did not close the palette and restore focus")
		}
		tester.Key(mods, ui.KeySlash)
		tester.Frame()
		tester.Key(0, ui.KeyDown)
		tester.Key(0, ui.KeyEnter)
		tester.Frame()
		if a.commandPalette.Open || !a.home.AllContinue {
			t.Fatal("selecting the second command did not open the continue list")
		}
		a.home.AllContinue = false
	}
	a.loginOpen = true
	tester := ui.NewTester(a.view, 960, 640)
	tester.Frame()
	tester.Key(mods, ui.KeySlash)
	if a.commandPalette.Open {
		t.Fatal("command palette opened over the login dialog")
	}
}

func TestNavigationCommandUsesCurrentLibraryAndCancelsSearch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &appState{section: "favorites", loggedIn: true, query: "旧搜索", searchPending: true}
	a.libraries = []MediaLibrary{{ID: "a", Name: "同名库"}, {ID: "b", Name: "同名库", Kind: "tv"}}
	a.selected = &MediaItem{ID: "old"}
	oldSearch := &CatalogState{Cancel: cancel, Loading: true}
	a.catalogs = map[string]*CatalogState{a.currentCatalogKey(): oldSearch}
	a.runNavigationCommand("library:b")
	libraryID, mediaType, query := a.catalogRequestScope()
	if libraryID != "b" || mediaType != "tv" || query != "" || a.searchPending || a.selected != nil {
		t.Fatalf("wrong library scope or stale search: library=%q type=%q query=%q", libraryID, mediaType, query)
	}
	if ctx.Err() != context.Canceled || oldSearch.Loading || oldSearch.Cancel != nil {
		t.Fatal("in-flight search could still publish after navigation")
	}
	a.runNavigationCommand("library:removed")
	if a.libraryID != "b" {
		t.Fatal("a removed library command changed the current selection")
	}
	a.runNavigationCommand("continue")
	if a.section != "home" || !a.home.AllContinue || a.libraryID != "" {
		t.Fatalf("continue command did not open the existing list: %s", a.navigationKey())
	}
	a.runNavigationCommand("favorites")
	if a.section != "favorites" || a.home.AllContinue {
		t.Fatalf("favorites command did not leave the continue list: %s", a.navigationKey())
	}
}
