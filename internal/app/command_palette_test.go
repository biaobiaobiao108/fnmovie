package app

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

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
