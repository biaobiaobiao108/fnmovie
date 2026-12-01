package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStructuredRequestErrors(t *testing.T) {
	for _, tc := range []struct {
		status         int
		body           string
		auth, fallback bool
	}{
		{401, `{}`, true, false}, {403, `{}`, false, false},
		{404, `{}`, false, true}, {501, `{}`, false, true}, {500, `{}`, false, false},
		{200, `{"code":401,"msg":"expired"}`, true, false},
		{200, `{"code":403,"msg":"sign unavailable 401"}`, false, false},
		{200, `invalid`, false, false},
	} {
		t.Run(fmt.Sprintf("%d-%s", tc.status, tc.body), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			client := NewServer(srv.URL, "")
			item := MediaItem{ID: "x"}
			_, err := client.DetailContext(context.Background(), item)
			if tc.fallback {
				if err != nil {
					t.Fatalf("expected fallback: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected error")
			}
			if isAuthError(err) != tc.auth {
				t.Fatalf("auth = %v, error = %v", isAuthError(err), err)
			}
			if tc.status != 200 {
				var httpErr *HTTPError
				if !errors.As(err, &httpErr) || httpErr.StatusCode != tc.status {
					t.Fatalf("unexpected error: %v", err)
				}
			}
		})
	}
	if isAuthError(errors.New("signature failed: 401")) {
		t.Fatal("text must not classify authentication")
	}
}

func TestCancelSessionRequests(t *testing.T) {
	login, cancelLogin := context.WithCancel(context.Background())
	library, cancelLibrary := context.WithCancel(context.Background())
	catalog, cancelCatalog := context.WithCancel(context.Background())
	a := &appState{loginCancel: cancelLogin, catalogUIState: catalogUIState{libraryCancel: cancelLibrary, catalogs: map[string]*CatalogState{"a": {Cancel: cancelCatalog, Loading: true}}}}
	a.cancelSessionRequests()
	a.cancelSessionRequests()
	if login.Err() == nil || library.Err() == nil || catalog.Err() == nil || a.catalogs["a"].Loading {
		t.Fatal("requests not cancelled")
	}
}

func TestUsesPlainHTTP(t *testing.T) {
	for _, tc := range []struct {
		address string
		want    bool
	}{
		{"", false}, {"   ", false}, {"nas.local:5666", true},
		{" http://nas.local ", true}, {"HTTP://nas.local", true},
		{"https://nas.local", false}, {"HTTPS://nas.local", false},
	} {
		if got := usesPlainHTTP(tc.address); got != tc.want {
			t.Errorf("usesPlainHTTP(%q) = %v, want %v", tc.address, got, tc.want)
		}
	}
}
