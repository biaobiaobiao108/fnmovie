package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// A modest first page gets the library on screen quickly. More items are
// fetched as the virtualized grid approaches the end of the current page.
const catalogPageSize = 60

type CatalogPage struct {
	Items     []MediaItem `json:"items"`
	Total     int         `json:"total"`
	UpdatedAt time.Time   `json:"updatedAt"`
}

type CatalogState struct {
	Items             []MediaItem
	Total             int
	NextPage          int
	Loading           bool
	Exhausted         bool
	PageAutoRequested bool
	Err               string
	Cancel            func()
	UpdatedAt         time.Time
	LastUsed          time.Time
	Refreshed         bool
}

type HomeHeroesCache struct {
	Items     []MediaItem `json:"items"`
	UpdatedAt time.Time   `json:"updatedAt"`
}

type HomeContinueCache struct {
	Items     []ContinueWatchingItem `json:"items"`
	UpdatedAt time.Time              `json:"updatedAt"`
}

type catalogDisk struct {
	Version      int                          `json:"version"`
	Libraries    map[string][]MediaLibrary    `json:"libraries"`
	Pages        map[string]CatalogPage       `json:"pages"`
	Details      map[string]MediaItem         `json:"details"`
	HomeHeroes   map[string]HomeHeroesCache   `json:"homeHeroes,omitempty"`
	HomeContinue map[string]HomeContinueCache `json:"homeContinue,omitempty"`
	// Usage records the last write time for each cache entry. It is keyed by
	// cache kind and entry key so identical page/detail keys stay independent.
	Usage map[string]time.Time `json:"usage,omitempty"`
}

const catalogCacheVersion = 3

// These limits bound the persistent catalog file across all servers and
// accounts. Details are the largest entries, while pages contain many items.
const (
	catalogMaxLibrarySets  = 32
	catalogMaxPages        = 256
	catalogMaxDetails      = 512
	catalogMaxHomeScopes   = 16
	homeContinueCacheLimit = 200
	catalogCacheMaxBytes   = int64(64 << 20)
)

type CatalogCache struct {
	mu     sync.Mutex
	saveMu sync.Mutex
	path   string
	data   catalogDisk
}

func catalogPageExhausted(pageCount, loadedCount, total, pageSize int) bool {
	if pageCount == 0 {
		return true
	}
	if total > 0 {
		return loadedCount >= total
	}
	return pageCount < pageSize
}

func catalogNeedsMoreVisibleItems(visibleCount int, state *CatalogState) bool {
	return visibleCount == 0 && state != nil && !state.Loading && !state.Exhausted &&
		state.Err == "" && !state.PageAutoRequested
}

func NewCatalogCache() *CatalogCache {
	dir, err := os.UserConfigDir()
	if err != nil {
		data := newCatalogDisk()
		return &CatalogCache{data: data}
	}
	dir = filepath.Join(dir, "FnMovie")
	_ = os.MkdirAll(dir, 0700)
	c := &CatalogCache{path: filepath.Join(dir, "catalog.json"), data: newCatalogDisk()}
	removeStaleCacheTemps(dir, "catalog-", time.Hour, time.Now())
	if info, err := os.Stat(c.path); err == nil && info.Size() > catalogCacheMaxBytes {
		log.Printf("fnmovie: discard oversized catalog cache (%d bytes)", info.Size())
		_ = os.Remove(c.path)
	}
	if raw, err := os.ReadFile(c.path); err == nil && int64(len(raw)) <= catalogCacheMaxBytes {
		_ = json.Unmarshal(raw, &c.data)
	}
	migrateCatalogDisk(&c.data)
	return c
}

func newCatalogDisk() catalogDisk {
	return catalogDisk{
		Version: catalogCacheVersion,
		Pages:   map[string]CatalogPage{}, Libraries: map[string][]MediaLibrary{},
		Details: map[string]MediaItem{}, HomeHeroes: map[string]HomeHeroesCache{},
		HomeContinue: map[string]HomeContinueCache{}, Usage: map[string]time.Time{},
	}
}

func migrateCatalogDisk(data *catalogDisk) {
	if data.Version < catalogCacheVersion {
		// Earlier caches were not isolated by account. None of their entries
		// can safely be assigned to the next account that logs in.
		data.Libraries = map[string][]MediaLibrary{}
		data.Pages = map[string]CatalogPage{}
		data.Details = map[string]MediaItem{}
		data.HomeHeroes = map[string]HomeHeroesCache{}
		data.HomeContinue = map[string]HomeContinueCache{}
		data.Usage = map[string]time.Time{}
		data.Version = catalogCacheVersion
	}
	if data.Pages == nil {
		data.Pages = map[string]CatalogPage{}
	}
	if data.Libraries == nil {
		data.Libraries = map[string][]MediaLibrary{}
	}
	if data.Details == nil {
		data.Details = map[string]MediaItem{}
	}
	if data.HomeHeroes == nil {
		data.HomeHeroes = map[string]HomeHeroesCache{}
	}
	if data.HomeContinue == nil {
		data.HomeContinue = map[string]HomeContinueCache{}
	}
	if data.Usage == nil {
		data.Usage = map[string]time.Time{}
	}
	trimCatalogEntries(data.Libraries, data.Usage, "libraries", catalogMaxLibrarySets)
	trimCatalogEntries(data.Pages, data.Usage, "pages", catalogMaxPages)
	trimCatalogEntries(data.Details, data.Usage, "details", catalogMaxDetails)
	trimCatalogEntries(data.HomeHeroes, data.Usage, "home-heroes", catalogMaxHomeScopes)
	trimCatalogEntries(data.HomeContinue, data.Usage, "home-continue", catalogMaxHomeScopes)
}

func catalogUsageKey(kind, key string) string { return kind + "\x00" + key }

func recordCatalogWrite(usage map[string]time.Time, kind, key string) {
	latest := time.Time{}
	for usageKey, at := range usage {
		if strings.HasPrefix(usageKey, kind+"\x00") && at.After(latest) {
			latest = at
		}
	}
	now := time.Now()
	if !now.After(latest) {
		now = latest.Add(time.Nanosecond)
	}
	usage[catalogUsageKey(kind, key)] = now
}

func (c *CatalogCache) ensureUsageLocked() {
	if c.data.Usage == nil {
		c.data.Usage = map[string]time.Time{}
	}
}

// trimCatalogEntries removes the oldest written entries. Entries from older
// cache files have no usage timestamp, so they are evicted first; key order is
// the deterministic tie breaker for equally old entries.
func trimCatalogEntries[T any](entries map[string]T, usage map[string]time.Time, kind string, limit int) {
	if len(entries) <= limit {
		return
	}
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		ti := usage[catalogUsageKey(kind, keys[i])]
		tj := usage[catalogUsageKey(kind, keys[j])]
		if ti.Equal(tj) {
			return keys[i] < keys[j]
		}
		return ti.Before(tj)
	})
	for _, key := range keys[:len(keys)-limit] {
		delete(entries, key)
		delete(usage, catalogUsageKey(kind, key))
	}
}

func catalogServerKey(serverURL string, username ...string) string {
	account := ""
	if len(username) > 0 {
		account = strings.TrimSpace(username[0])
	}
	sum := sha256.Sum256([]byte(normalizeServerURL(serverURL) + "\x00" + account))
	return hex.EncodeToString(sum[:12])
}

func catalogPageKey(serverURL, libraryID string, username ...string) string {
	return catalogServerKey(serverURL, username...) + ":" + libraryID
}

func catalogCacheScope(libraryID, mediaType string) string {
	if mediaType == "" {
		return libraryID
	}
	if libraryID == "" {
		return "@system:" + mediaType
	}
	return libraryID + "@type:" + mediaType
}

func homeHeroesCacheKey(serverURL string, libraries []MediaLibrary, username ...string) string {
	ids := make([]string, 0, len(libraries))
	seen := make(map[string]bool, len(libraries))
	for _, library := range libraries {
		if library.ID != "" && !seen[library.ID] {
			seen[library.ID] = true
			ids = append(ids, library.ID)
		}
	}
	sort.Strings(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, "\x00")))
	return catalogServerKey(serverURL, username...) + ":" + hex.EncodeToString(sum[:12])
}

func homeCacheMedia(item MediaItem) MediaItem {
	item.Genres = append([]string(nil), item.Genres...)
	item.Countries = append([]string(nil), item.Countries...)
	item.Raw = nil
	item.Sources = nil
	item.Cast = nil
	item.Episodes = nil
	item.Seasons = nil
	return item
}

func cloneHomeHeroes(items []MediaItem) []MediaItem {
	if len(items) > homeHighlightLimit {
		items = items[:homeHighlightLimit]
	}
	out := make([]MediaItem, len(items))
	for i, item := range items {
		out[i] = homeCacheMedia(item)
	}
	return out
}

func cloneHomeContinue(items []ContinueWatchingItem) []ContinueWatchingItem {
	if len(items) > homeContinueCacheLimit {
		items = items[:homeContinueCacheLimit]
	}
	out := make([]ContinueWatchingItem, len(items))
	for i, item := range items {
		item.Media = homeCacheMedia(item.Media)
		out[i] = item
	}
	return out
}

func (c *CatalogCache) HomeHeroes(serverURL string, libraries []MediaLibrary, username ...string) ([]MediaItem, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.data.HomeHeroes[homeHeroesCacheKey(serverURL, libraries, username...)]
	return cloneHomeHeroes(entry.Items), ok
}

func (c *CatalogCache) SetHomeHeroes(serverURL string, libraries []MediaLibrary, items []MediaItem, username ...string) {
	c.mu.Lock()
	c.ensureUsageLocked()
	key := homeHeroesCacheKey(serverURL, libraries, username...)
	c.data.HomeHeroes[key] = HomeHeroesCache{Items: cloneHomeHeroes(items), UpdatedAt: time.Now()}
	recordCatalogWrite(c.data.Usage, "home-heroes", key)
	trimCatalogEntries(c.data.HomeHeroes, c.data.Usage, "home-heroes", catalogMaxHomeScopes)
	snapshot := c.snapshotLocked()
	c.mu.Unlock()
	c.saveAndLogSnapshot(snapshot)
}

func (c *CatalogCache) HomeContinue(serverURL string, username ...string) ([]ContinueWatchingItem, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.data.HomeContinue[catalogServerKey(serverURL, username...)]
	return cloneHomeContinue(entry.Items), ok
}

func (c *CatalogCache) SetHomeContinue(serverURL string, items []ContinueWatchingItem, username ...string) {
	c.mu.Lock()
	c.ensureUsageLocked()
	key := catalogServerKey(serverURL, username...)
	c.data.HomeContinue[key] = HomeContinueCache{Items: cloneHomeContinue(items), UpdatedAt: time.Now()}
	recordCatalogWrite(c.data.Usage, "home-continue", key)
	trimCatalogEntries(c.data.HomeContinue, c.data.Usage, "home-continue", catalogMaxHomeScopes)
	snapshot := c.snapshotLocked()
	c.mu.Unlock()
	c.saveAndLogSnapshot(snapshot)
}

func (c *CatalogCache) Libraries(serverURL string, username ...string) []MediaLibrary {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]MediaLibrary(nil), c.data.Libraries[catalogServerKey(serverURL, username...)]...)
}

func (c *CatalogCache) SetLibraries(serverURL string, libraries []MediaLibrary, username ...string) {
	c.mu.Lock()
	c.ensureUsageLocked()
	key := catalogServerKey(serverURL, username...)
	c.data.Libraries[key] = append([]MediaLibrary(nil), libraries...)
	recordCatalogWrite(c.data.Usage, "libraries", key)
	trimCatalogEntries(c.data.Libraries, c.data.Usage, "libraries", catalogMaxLibrarySets)
	snapshot := c.snapshotLocked()
	c.mu.Unlock()
	c.saveAndLogSnapshot(snapshot)
}

func (c *CatalogCache) Page(serverURL, libraryID string, username ...string) (CatalogPage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	page, ok := c.data.Pages[catalogPageKey(serverURL, libraryID, username...)]
	page.Items = cloneHomeProgress(page.Items)
	return page, ok
}

func (c *CatalogCache) SetPage(serverURL, libraryID string, page CatalogPage, username ...string) {
	c.mu.Lock()
	c.ensureUsageLocked()
	page.Items = cloneHomeProgress(page.Items)
	page.UpdatedAt = time.Now()
	key := catalogPageKey(serverURL, libraryID, username...)
	c.data.Pages[key] = page
	recordCatalogWrite(c.data.Usage, "pages", key)
	trimCatalogEntries(c.data.Pages, c.data.Usage, "pages", catalogMaxPages)
	snapshot := c.snapshotLocked()
	c.mu.Unlock()
	c.saveAndLogSnapshot(snapshot)
}

func (c *CatalogCache) Detail(serverURL, itemID string, username ...string) (MediaItem, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.data.Details[catalogServerKey(serverURL, username...)+":"+itemID]
	if !ok {
		return MediaItem{}, false
	}
	return cloneHomeProgress([]MediaItem{item})[0], true
}

func (c *CatalogCache) SetDetail(serverURL string, item MediaItem, username ...string) {
	if item.ID == "" {
		return
	}
	c.mu.Lock()
	c.setDetailLocked(serverURL, item, username...)
	snapshot := c.snapshotLocked()
	c.mu.Unlock()
	c.saveAndLogSnapshot(snapshot)
}

// SetDetailAsync updates the in-memory cache immediately and persists it in a
// background goroutine. The returned channel receives one save error (or nil)
// and then closes, so UI callbacks can leave disk I/O to the caller thread.
func (c *CatalogCache) SetDetailAsync(serverURL string, item MediaItem, username ...string) <-chan error {
	done := make(chan error, 1)
	if item.ID == "" {
		done <- nil
		close(done)
		return done
	}
	c.mu.Lock()
	c.setDetailLocked(serverURL, item, username...)
	snapshot := c.snapshotLocked()
	c.mu.Unlock()
	go func() {
		err := c.saveSnapshot(snapshot)
		if err != nil {
			log.Printf("fnmovie: save catalog cache after detail update: %v", err)
		}
		done <- err
		close(done)
	}()
	return done
}

func (c *CatalogCache) setDetailLocked(serverURL string, item MediaItem, username ...string) {
	if item.ID == "" {
		return
	}
	c.ensureUsageLocked()
	if c.data.Details == nil {
		c.data.Details = map[string]MediaItem{}
	}
	key := catalogServerKey(serverURL, username...) + ":" + item.ID
	c.data.Details[key] = cloneHomeProgress([]MediaItem{item})[0]
	recordCatalogWrite(c.data.Usage, "details", key)
	trimCatalogEntries(c.data.Details, c.data.Usage, "details", catalogMaxDetails)
}

func (c *CatalogCache) snapshotLocked() catalogDisk {
	// Entries are replaced rather than mutated after insertion, so copying the
	// maps is enough. Deep-cloning every page here made each save allocate a
	// second copy of the entire cache before JSON encoding.
	snapshot := newCatalogDisk()
	snapshot.Version = catalogCacheVersion
	for k, libs := range c.data.Libraries {
		snapshot.Libraries[k] = libs
	}
	for k, page := range c.data.Pages {
		snapshot.Pages[k] = page
	}
	for k, item := range c.data.Details {
		snapshot.Details[k] = item
	}
	for k, heroes := range c.data.HomeHeroes {
		snapshot.HomeHeroes[k] = heroes
	}
	for k, cont := range c.data.HomeContinue {
		snapshot.HomeContinue[k] = cont
	}
	for k, at := range c.data.Usage {
		snapshot.Usage[k] = at
	}
	return snapshot
}

func (c *CatalogCache) save() error {
	c.mu.Lock()
	snapshot := c.snapshotLocked()
	c.mu.Unlock()
	return c.saveSnapshot(snapshot)
}

func (c *CatalogCache) saveAndLogSnapshot(snapshot catalogDisk) {
	if err := c.saveSnapshot(snapshot); err != nil {
		log.Printf("fnmovie: save catalog cache: %v", err)
	}
}

func (c *CatalogCache) saveSnapshot(snapshot catalogDisk) error {
	if c.path == "" {
		return nil
	}
	c.saveMu.Lock()
	defer c.saveMu.Unlock()
	snapshot.Version = catalogCacheVersion
	data, err := catalogDiskWithinByteBudget(&snapshot, catalogCacheMaxBytes)
	if err != nil {
		return fmt.Errorf("encode catalog cache: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0700); err != nil {
		return fmt.Errorf("create catalog cache directory: %w", err)
	}
	if err := writeAtomicFile(c.path, "catalog-*.tmp", data); err != nil {
		return fmt.Errorf("save catalog cache: %w", err)
	}
	return nil
}

type catalogCacheEntryRef struct {
	kind string
	key  string
	at   time.Time
	size int64
}

func catalogDiskWithinByteBudget(disk *catalogDisk, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("catalog cache byte budget must be positive")
	}
	encoded, err := json.Marshal(disk)
	if err != nil {
		return nil, err
	}
	if int64(len(encoded)) <= maxBytes {
		return encoded, nil
	}
	entries := catalogCacheEntries(disk)
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].at.Equal(entries[j].at) {
			if entries[i].kind == entries[j].kind {
				return entries[i].key < entries[j].key
			}
			return entries[i].kind < entries[j].kind
		}
		return entries[i].at.Before(entries[j].at)
	})

	// Leave room for map separators and differences between estimated and final
	// JSON sizes. The exact serialized file is checked again after pruning.
	target := maxBytes - min(int64(64<<10), maxBytes/100)
	base := catalogDisk{
		Version: disk.Version, Libraries: map[string][]MediaLibrary{}, Pages: map[string]CatalogPage{},
		Details: map[string]MediaItem{}, HomeHeroes: map[string]HomeHeroesCache{},
		HomeContinue: map[string]HomeContinueCache{}, Usage: map[string]time.Time{},
	}
	baseJSON, err := json.Marshal(base)
	if err != nil {
		return nil, err
	}
	estimated := int64(len(baseJSON))
	for _, entry := range entries {
		estimated += entry.size
	}
	removed := 0
	for i, entry := range entries {
		if estimated <= target {
			break
		}
		removeCatalogCacheEntry(disk, entry)
		estimated -= entry.size
		if estimated < 0 {
			estimated = 0
		}
		removed = i + 1
	}
	encoded, err = json.Marshal(disk)
	if err != nil {
		return nil, err
	}
	for i := removed; int64(len(encoded)) > maxBytes && i < len(entries); i++ {
		removeCatalogCacheEntry(disk, entries[i])
		encoded, err = json.Marshal(disk)
		if err != nil {
			return nil, err
		}
	}
	if int64(len(encoded)) > maxBytes {
		return nil, fmt.Errorf("catalog metadata exceeds the %d byte cache budget", maxBytes)
	}
	return encoded, nil
}

func catalogCacheEntries(disk *catalogDisk) []catalogCacheEntryRef {
	entries := make([]catalogCacheEntryRef, 0, len(disk.Libraries)+len(disk.Pages)+len(disk.Details)+len(disk.HomeHeroes)+len(disk.HomeContinue))
	add := func(kind, key string, value any) {
		keyJSON, keyErr := json.Marshal(key)
		valueJSON, valueErr := json.Marshal(value)
		if keyErr != nil || valueErr != nil {
			return
		}
		// Include a separator byte for each containing map and the matching
		// usage record so the estimate is conservative when entries are pruned.
		size := int64(len(keyJSON) + 1 + len(valueJSON) + 1)
		usageKey := catalogUsageKey(kind, key)
		at := disk.Usage[usageKey]
		if at, ok := disk.Usage[usageKey]; ok {
			usageKeyJSON, _ := json.Marshal(usageKey)
			usageValueJSON, _ := json.Marshal(at)
			size += int64(len(usageKeyJSON) + 1 + len(usageValueJSON) + 1)
		}
		entries = append(entries, catalogCacheEntryRef{kind: kind, key: key, at: at, size: size})
	}
	for key, value := range disk.Libraries {
		add("libraries", key, value)
	}
	for key, value := range disk.Pages {
		add("pages", key, value)
	}
	for key, value := range disk.Details {
		add("details", key, value)
	}
	for key, value := range disk.HomeHeroes {
		add("home-heroes", key, value)
	}
	for key, value := range disk.HomeContinue {
		add("home-continue", key, value)
	}
	return entries
}

func removeCatalogCacheEntry(disk *catalogDisk, entry catalogCacheEntryRef) {
	switch entry.kind {
	case "libraries":
		delete(disk.Libraries, entry.key)
	case "pages":
		delete(disk.Pages, entry.key)
	case "details":
		delete(disk.Details, entry.key)
	case "home-heroes":
		delete(disk.HomeHeroes, entry.key)
	case "home-continue":
		delete(disk.HomeContinue, entry.key)
	}
	delete(disk.Usage, catalogUsageKey(entry.kind, entry.key))
}
