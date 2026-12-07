package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func BenchmarkPosterDiskCacheWrites(b *testing.B) {
	loader := &PosterLoader{diskDir: b.TempDir()}
	for i := range 2000 {
		path := filepath.Join(loader.diskDir, fmt.Sprintf("seed-%04d.img", i))
		if err := os.WriteFile(path, make([]byte, 1024), 0600); err != nil {
			b.Fatal(err)
		}
	}
	loader.prunePosterDisk()
	data := make([]byte, 1024)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		loader.cachePosterSource(filepath.Join(loader.diskDir, fmt.Sprintf("new-%d.img", i)), data)
	}
}

func BenchmarkCatalogCacheSetPage(b *testing.B) {
	cache := &CatalogCache{
		path: filepath.Join(b.TempDir(), "catalog.json"),
		data: newCatalogDisk(),
	}
	items := make([]MediaItem, catalogPageSize)
	for i := range items {
		items[i] = MediaItem{
			ID:      fmt.Sprintf("item-%d", i),
			Title:   fmt.Sprintf("影片 %d", i),
			Kind:    "movie",
			Raw:     map[string]any{"description": strings.Repeat("x", 512), "ancestor_guid": "library"},
			AddedAt: "2026-12-07",
		}
	}
	for i := range 64 {
		key := fmt.Sprintf("library-%d", i)
		cache.data.Pages[catalogPageKey("http://nas.example", key)] = CatalogPage{
			Items: items, Total: len(items), UpdatedAt: time.Now(),
		}
		cache.data.Usage[catalogUsageKey("pages", catalogPageKey("http://nas.example", key))] = time.Now()
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.SetPage("http://nas.example", fmt.Sprintf("library-%d", i%64), CatalogPage{Items: items, Total: len(items)})
	}
}

func BenchmarkDeriveVisibleItems10000(b *testing.B) {
	items := make([]MediaItem, 10000)
	for i := range items {
		items[i] = MediaItem{
			ID:      fmt.Sprintf("item-%d", i),
			Title:   fmt.Sprintf("影片 %d", i),
			Kind:    "movie",
			AddedAt: fmt.Sprintf("%010d", i),
			Raw:     map[string]any{"ancestor_guid": "library"},
		}
	}
	key := mediaViewKey{Revision: 1, Section: "library", LibraryID: "library", Tab: 3}
	b.ResetTimer()
	for range b.N {
		_ = deriveVisibleItems(items, key)
	}
}
