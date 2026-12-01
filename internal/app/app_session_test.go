package app

import (
	"net/http"
	"testing"
	"time"
)

type blockingPlaybackTransport struct {
	entered chan struct{}
}

func (t blockingPlaybackTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	close(t.entered)
	<-req.Context().Done()
	return nil, req.Context().Err()
}

func TestLoadHomeCancelsOtherCatalogRequests(t *testing.T) {
	cancelled := 0
	searchKey := catalogStateKey("", "", "演员")
	movieKey := catalogStateKey("", "movie", "")
	homeKey := catalogStateKey("", "", "")
	search := &CatalogState{Loading: true, PageAutoRequested: true, Cancel: func() { cancelled++ }}
	movies := &CatalogState{Loading: true, PageAutoRequested: true, Cancel: func() { cancelled++ }}
	staleHome := &CatalogState{Loading: true, PageAutoRequested: true, Cancel: func() { cancelled++ }}
	a := &appState{
		server:  NewServer("http://synthetic.invalid", ""),
		section: "home",
		catalogs: map[string]*CatalogState{
			searchKey: search,
			movieKey:  movies,
			homeKey:   staleHome,
		},
	}

	a.loadLibrary()

	if cancelled != 3 {
		t.Fatalf("cancelled %d stale catalog requests, want 3", cancelled)
	}
	for name, state := range map[string]*CatalogState{"search": search, "movies": movies, "stale home scope": staleHome} {
		if state.Loading || state.PageAutoRequested || state.Cancel != nil {
			t.Errorf("%s request remains active after returning home: %+v", name, state)
		}
	}
}

func TestOpenDetailCancelsCatalogPagination(t *testing.T) {
	canceled := false
	state := &CatalogState{Loading: true, PageAutoRequested: true, Cancel: func() { canceled = true }}
	a := &appState{catalogs: map[string]*CatalogState{"movies": state}}

	a.openDetail(MediaItem{ID: "movie-1", Title: "测试影片"})

	if !canceled || state.Loading || state.PageAutoRequested || state.Cancel != nil {
		t.Fatalf("catalog pagination remained active: canceled=%v loading=%v auto=%v cancel=%v", canceled, state.Loading, state.PageAutoRequested, state.Cancel != nil)
	}
}

func TestStartPlaybackCancelsCatalogPagination(t *testing.T) {
	entered := make(chan struct{})
	server := NewServer("http://synthetic.invalid", "")
	server.client = &http.Client{Transport: blockingPlaybackTransport{entered: entered}}

	canceled := false
	state := &CatalogState{Loading: true, PageAutoRequested: true, Cancel: func() { canceled = true }}
	a := &appState{
		server:   server,
		catalogs: map[string]*CatalogState{"movies": state},
	}
	a.startPlayback(MediaItem{ID: "movie-1", Title: "测试影片"})
	defer a.cancelPlaybackLoading()

	if !canceled || state.Loading || state.PageAutoRequested || state.Cancel != nil {
		t.Fatalf("catalog pagination remained active: canceled=%v loading=%v auto=%v cancel=%v", canceled, state.Loading, state.PageAutoRequested, state.Cancel != nil)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("playback request did not start")
	}
	a.cancelPlaybackLoading()
}
