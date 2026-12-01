package app

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

type homeState struct {
	ViewportHandle, HeroHandle                                  ui.Handle
	Heroes                                                      []MediaItem
	HeroIndex, HeroPrevious                                     int
	HeroChangedAt                                               time.Time
	HeroHover, HeroLoading, HeroAttempted                       bool
	HeroFromCache                                               bool
	HeroErr                                                     string
	Continue                                                    []ContinueWatchingItem
	ContinueLoading                                             bool
	ContinueErr                                                 string
	ContinueUpdatedAt                                           time.Time
	ContinueDetailLoading                                       bool
	ContinueDetailErr                                           string
	ContinueDetailRecord                                        ContinueWatchingItem
	AllContinue                                                 bool
	Scroll, GridScroll, RowScroll                               ui.ScrollState
	Grid                                                        ui.GridState
	Generation, ContinueRequest, DetailRequest, TimerGeneration uint64
	HeroCancel, ContinueCancel, DetailCancel                    context.CancelFunc
	Timer                                                       *time.Timer
	LibrariesReady, Visible, Closed                             bool
}

func (a *appState) resetHome() {
	a.personCache.Clear()
	a.pauseHomeCarousel()
	for _, cancel := range []context.CancelFunc{a.home.HeroCancel, a.home.ContinueCancel, a.home.DetailCancel} {
		if cancel != nil {
			cancel()
		}
	}
	a.home = homeState{Generation: a.home.Generation + 1}
}

func sameHomeLibraryScope(left, right []MediaLibrary) bool {
	ids := func(libraries []MediaLibrary) map[string]bool {
		set := make(map[string]bool, len(libraries))
		for _, library := range libraries {
			if library.ID != "" {
				set[library.ID] = true
			}
		}
		return set
	}
	a, b := ids(left), ids(right)
	if len(a) != len(b) {
		return false
	}
	for id := range a {
		if !b[id] {
			return false
		}
	}
	return true
}

func (a *appState) loadHomeHeroes(retry bool) {
	if a.server == nil || a.window == nil || !a.loggedIn || !a.home.LibrariesReady || a.home.Closed || a.home.HeroLoading || a.home.HeroAttempted && !retry {
		return
	}
	if !retry && len(a.home.Heroes) == 0 && a.catalogCache != nil {
		if cached, ok := a.catalogCache.HomeHeroes(a.settings.ServerURL, a.libraries, a.settings.Username); ok {
			a.home.Heroes = cached
			a.home.HeroFromCache = len(cached) > 0
			a.home.HeroIndex, a.home.HeroPrevious = 0, 0
		}
	}
	if a.home.HeroCancel != nil {
		a.home.HeroCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.home.HeroCancel = cancel
	a.home.HeroLoading, a.home.HeroAttempted, a.home.HeroErr = true, true, ""
	server, generation := a.server, a.home.Generation
	libraries := append([]MediaLibrary(nil), a.libraries...)
	seed := time.Now().UnixNano()
	window := a.window
	go func() {
		items, err := server.HomeHighlightsProgressContext(ctx, libraries, seed, func(partial []MediaItem) {
			window.Update(func() {
				if ctx.Err() != nil || a.server != server || a.home.Generation != generation || a.home.Closed {
					return
				}
				// A warm start keeps its complete cached carousel while refreshing.
				// Cold starts can display and fetch the first selected image without
				// waiting for all sample pages and eight metadata requests.
				if !a.home.HeroFromCache {
					a.home.Heroes = mergeHomeHeroesStable(a.home.Heroes, partial)
					a.syncHomeCarousel()
				}
			})
		})
		window.Update(func() {
			defer cancel()
			if ctx.Err() != nil || a.server != server || a.home.Generation != generation || a.home.Closed {
				return
			}
			a.home.HeroLoading, a.home.HeroCancel = false, nil
			if err != nil {
				a.home.HeroErr = err.Error()
				// Keep a cached carousel if the server only returned partial data.
				a.home.Heroes = mergeHomeHeroesStable(a.home.Heroes, items)
			} else {
				if a.home.HeroFromCache {
					a.home.Heroes = mergeHomeHeroesStable(nil, items)
					a.home.HeroIndex, a.home.HeroPrevious = 0, 0
					a.home.HeroChangedAt = time.Time{}
					a.home.HeroFromCache = false
				} else {
					a.home.Heroes = mergeHomeHeroesStable(a.home.Heroes, items)
				}
				if a.catalogCache != nil {
					cache, serverURL, username := a.catalogCache, a.settings.ServerURL, a.settings.Username
					librariesCopy := append([]MediaLibrary(nil), a.libraries...)
					heroesCopy := cloneHomeHeroes(items)
					go cache.SetHomeHeroes(serverURL, librariesCopy, heroesCopy, username)
				}
			}
			a.syncHomeCarousel()
		})
	}()
}

func (a *appState) loadContinueWatching(force bool) {
	if a.server == nil || a.window == nil || !a.loggedIn || a.home.Closed {
		return
	}
	if !force && (a.home.ContinueLoading || !a.home.ContinueUpdatedAt.IsZero() && time.Since(a.home.ContinueUpdatedAt) < 30*time.Second) {
		return
	}
	if !force && len(a.home.Continue) == 0 && a.catalogCache != nil {
		if cached, ok := a.catalogCache.HomeContinue(a.settings.ServerURL, a.settings.Username); ok {
			a.home.Continue = cached
		}
	}
	if a.home.ContinueCancel != nil {
		a.home.ContinueCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.home.ContinueCancel = cancel
	a.home.ContinueRequest++
	a.home.ContinueLoading, a.home.ContinueErr = true, ""
	a.home.ContinueUpdatedAt = time.Time{}
	warm := len(a.home.Continue) > 0
	server, generation, request := a.server, a.home.Generation, a.home.ContinueRequest
	window := a.window
	if window == nil {
		cancel()
		a.home.ContinueCancel = nil
		a.home.ContinueLoading = false
		return
	}
	go func() {
		items, err := server.ContinueWatchingProgressContext(ctx, func(partial []ContinueWatchingItem) {
			window.Update(func() {
				if ctx.Err() != nil || a.server != server || a.home.Generation != generation || a.home.ContinueRequest != request || a.home.Closed {
					return
				}
				if warm {
					// Refresh confirmed positions without shrinking a warm carousel.
					updates := make(map[string]ContinueWatchingItem, len(partial))
					for _, updated := range partial {
						updates[updated.RecordGUID] = updated
					}
					for i := range a.home.Continue {
						if updated, ok := updates[a.home.Continue[i].RecordGUID]; ok {
							a.home.Continue[i] = updated
						}
					}
				} else {
					a.home.Continue = partial
				}
			})
		})
		window.Update(func() {
			defer cancel()
			if ctx.Err() != nil || a.server != server || a.home.Generation != generation || a.home.ContinueRequest != request || a.home.Closed {
				return
			}
			a.home.ContinueLoading, a.home.ContinueCancel = false, nil
			if err != nil {
				a.home.ContinueErr = err.Error()
				if len(a.home.Continue) == 0 && len(items) > 0 {
					a.home.Continue = items
				}
				return
			}
			a.home.Continue, a.home.ContinueUpdatedAt = items, time.Now()
			if a.catalogCache != nil {
				cache, serverURL, username := a.catalogCache, a.settings.ServerURL, a.settings.Username
				itemsCopy := cloneHomeContinue(items)
				go cache.SetHomeContinue(serverURL, itemsCopy, username)
			}
		})
	}()
}

func (a *appState) syncHomeLifecycle() {
	visible := a.window != nil && a.section == "home" && strings.TrimSpace(a.query) == "" && a.selected == nil && a.selectedPerson == nil && !a.home.Closed && a.loggedIn
	if !visible && a.home.DetailCancel != nil {
		a.home.DetailCancel()
		a.home.DetailCancel = nil
		a.home.ContinueDetailLoading = false
	}
	if a.home.Visible && !visible && a.home.HeroCancel != nil {
		a.home.HeroCancel()
		a.home.HeroCancel = nil
		a.home.HeroLoading = false
		a.home.HeroAttempted = false
	}
	if a.home.Visible && !visible && a.home.ContinueCancel != nil {
		a.home.ContinueCancel()
		a.home.ContinueCancel = nil
		a.home.ContinueLoading = false
	}
	if visible && !a.home.Visible {
		a.loadHomeHeroes(false)
		a.loadContinueWatching(false)
	}
	a.home.Visible = visible
	a.syncHomeCarousel()
}

func (a *appState) pauseHomeCarousel() {
	a.home.TimerGeneration++
	if a.home.Timer != nil {
		a.home.Timer.Stop()
		a.home.Timer = nil
	}
}

func (a *appState) homeCarouselEligible() bool {
	return a.section == "home" && strings.TrimSpace(a.query) == "" && a.selected == nil && a.selectedPerson == nil && !a.playback.Active && !a.playbackLoading && !a.home.AllContinue && !a.home.HeroHover && len(a.home.Heroes) > 1 && a.loggedIn && !a.home.Closed && a.window != nil && !a.window.IsMinimized()
}

func (a *appState) syncHomeCarousel() {
	if !a.homeCarouselEligible() {
		a.pauseHomeCarousel()
		return
	}
	if a.home.Timer != nil {
		return
	}
	generation, timerGeneration := a.home.Generation, a.home.TimerGeneration
	window := a.window
	a.home.Timer = time.AfterFunc(8*time.Second, func() {
		window.Update(func() {
			if generation != a.home.Generation || timerGeneration != a.home.TimerGeneration {
				return
			}
			a.home.Timer = nil
			if a.homeCarouselEligible() {
				a.selectHomeHero((a.home.HeroIndex+1)%len(a.home.Heroes), time.Now())
			}
		})
	})
}

func (a *appState) selectHomeHero(index int, now time.Time) {
	if index < 0 || index >= len(a.home.Heroes) || index == a.home.HeroIndex {
		return
	}
	a.home.HeroPrevious, a.home.HeroIndex, a.home.HeroChangedAt = a.home.HeroIndex, index, now
	a.pauseHomeCarousel()
	if a.window != nil {
		a.window.Invalidate()
	}
}

func (a *appState) playContinue(record ContinueWatchingItem) {
	item := record.Media
	item.ID = record.RecordGUID
	if item.ID == "" {
		return
	}
	a.startPlayback(item)
}

func (a *appState) openContinueDetail(record ContinueWatchingItem) {
	if a.server == nil || a.window == nil || a.home.Closed {
		return
	}
	if a.home.DetailCancel != nil {
		a.home.DetailCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.home.DetailCancel = cancel
	a.home.DetailRequest++
	a.home.ContinueDetailLoading = true
	a.home.ContinueDetailErr = ""
	a.home.ContinueDetailRecord = record
	server, generation, request := a.server, a.home.Generation, a.home.DetailRequest
	window := a.window
	go func() {
		item, err := server.ContinueWatchingDetailContext(ctx, record)
		window.Update(func() {
			defer cancel()
			if ctx.Err() != nil || a.server != server || a.home.Generation != generation || a.home.DetailRequest != request || a.home.Closed || a.section != "home" || a.selected != nil || a.selectedPerson != nil {
				return
			}
			a.home.DetailCancel = nil
			a.home.ContinueDetailLoading = false
			if err != nil {
				a.home.ContinueDetailErr = "详情读取失败：" + err.Error()
				return
			}
			a.home.ContinueDetailErr = ""
			a.home.ContinueDetailRecord = ContinueWatchingItem{}
			a.openDetail(item)
		})
	}()
}

func homeHeroPixelSize(width int, scale float64) (int, int) {
	if scale <= 0 {
		scale = 1
	}
	// Cover scales the artwork to the full width even if the window crops its
	// top and bottom. Decode for that width so height-only resizes reuse it.
	w := min(1600, float64(max(1, width))*scale)
	return max(1, int(math.Ceil(w))), max(1, int(math.Ceil(w/homeArtworkAspect)))
}

func (a *appState) homeHeroImage(item MediaItem, width int) *ui.Bitmap {
	if a.server == nil || a.posters == nil {
		return nil
	}
	w, h := homeHeroPixelSize(width, a.displayScale)
	onLoaded := func() {
		if a.window != nil {
			a.window.Update(func() { a.window.Invalidate() })
		}
	}
	if item.Backdrop != "" {
		remote := a.server.imageURL(item.Backdrop)
		if bitmap := a.posters.GetOrRequest(a.server, remote, w, h, onLoaded); bitmap != nil {
			return bitmap
		}
		if !a.posters.HasFailed(remote, w, h) {
			// Keep a decoded preview until the higher quality backdrop arrives;
			// do not schedule another download just for the preview.
			return a.posters.Cached(a.server.imageURL(item.Poster), w, h)
		}
	}
	if item.Poster == "" {
		return nil
	}
	return a.posters.GetOrRequest(a.server, a.server.imageURL(item.Poster), w, h, onLoaded)
}

func mergeHomeHeroesStable(existing, incoming []MediaItem) []MediaItem {
	seen := make(map[string]int)
	result := make([]MediaItem, 0, homeHighlightLimit)
	for _, group := range [][]MediaItem{existing, incoming} {
		for _, item := range group {
			if item.ID == "" {
				continue
			}
			if index, ok := seen[item.ID]; ok {
				result[index] = mergeMediaDetail(result[index], item)
			} else if len(result) < homeHighlightLimit {
				seen[item.ID] = len(result)
				result = append(result, item)
			}
		}
	}
	return result
}
