package app

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	clientSignSeed = "NDzZTVxnRKP8Z0jXg1VAMonaG8akvh"
	clientAPIKey   = "16CCEB3D-AB42-077D-36A1-F355324E4237"
)

type Server struct {
	mu       sync.RWMutex
	baseURL  string
	token    string
	client   *http.Client
	homeGate chan struct{}
}

type MediaItem struct {
	ID             string
	MediaID        string
	Title          string
	Kind           string
	SeriesTitle    string
	SeriesID       string
	SeriesParentID string
	SeasonNumber   int
	EpisodeNumber  int
	IsSeries       bool
	Episodes       []MediaItem
	Seasons        []MediaSeason
	Year           string
	Rating         string
	Overview       string
	Poster         string
	Backdrop       string
	Logo           string
	Genres         []string
	Countries      []string
	Favorite       bool
	Watched        bool
	AddedAt        string
	Raw            map[string]any
	Sources        []StreamSource
	Cast           []CastMember
}

type CastMember struct {
	ID         string
	Favorite   bool
	Name       string
	Role       string
	Job        string
	Department string
	Profile    string
	Order      int
}

type MediaSeason struct {
	ID       string
	Title    string
	Number   int
	Episodes []MediaItem
}

type MediaLibrary struct {
	ID     string
	Name   string
	Kind   string
	Poster string
	Raw    map[string]any
}

type StreamSource struct {
	Name    string
	Quality string
	URL     string
}

type LoginResult struct {
	Token string
}

type PlaybackResult struct {
	URL      string
	Quality  string
	MediaID  string
	Duration float64
	ResumeAt float64
}

type PlaybackProxy struct {
	server   *http.Server
	listener net.Listener
}

func (p *PlaybackProxy) Close() {
	if p == nil || p.server == nil {
		return
	}
	_ = p.server.Close()
	if p.listener != nil {
		_ = p.listener.Close()
	}
}

type HTTPError struct {
	StatusCode int
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("服务器 HTTP %d", e.StatusCode)
}

type APIError struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func (e *APIError) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	return fmt.Sprintf("飞牛影视返回错误码 %d", e.Code)
}

// IsAuthenticationError reports a structured API response that requires the
// caller to refresh or re-establish the authenticated session.
func (e *APIError) IsAuthenticationError() bool {
	return e != nil && e.Code == http.StatusUnauthorized
}

func NewServer(base, token string) *Server {
	return &Server{
		baseURL: normalizeServerURL(base), token: token,
		client: &http.Client{Timeout: 25 * time.Second},
	}
}

func (s *Server) SetToken(token string) {
	s.mu.Lock()
	s.token = token
	s.mu.Unlock()
}

func (s *Server) tokenValue() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.token
}

func (s *Server) baseURLValue() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.baseURL
}

func normalizeServerURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	return strings.TrimRight(raw, "/")
}

func (s *Server) endpoint(apiVersion, route string) string {
	return s.baseURLValue() + "/api/" + apiVersion + "/" + strings.TrimLeft(route, "/")
}

func (s *Server) Login(username, password string) (LoginResult, error) {
	return s.LoginContext(context.Background(), username, password)
}

func (s *Server) LoginContext(ctx context.Context, username, password string) (LoginResult, error) {
	var response any
	body := struct {
		Username string `json:"username"`
		Password string `json:"password"`
		AppName  string `json:"app_name"`
	}{username, password, "fnmovie"}
	if err := s.requestContext(ctx, "POST", "v1", "login", body, &response, ""); err != nil {
		return LoginResult{}, err
	}
	data := firstObject(unwrapData(response))
	token := firstString(data, "token", "access_token", "accessToken", "auth_token", "authToken")
	if token == "" {
		return LoginResult{}, errors.New("登录成功响应中没有会话令牌")
	}
	if err := ctx.Err(); err != nil {
		return LoginResult{}, err
	}
	s.SetToken(token)
	return LoginResult{Token: token}, nil
}

func (s *Server) Libraries() ([]MediaLibrary, error) {
	return s.LibrariesContext(context.Background())
}

func (s *Server) LibrariesContext(ctx context.Context) ([]MediaLibrary, error) {
	var response any
	if err := s.requestContext(ctx, "GET", "v1", "mdb/list", nil, &response, s.tokenValue()); err != nil {
		return nil, err
	}
	objects := findObjects(unwrapData(response))
	// Library records may not have the same fields as media items, so walk
	// arrays and maps directly rather than relying on media title detection.
	data := unwrapData(response)
	if array, ok := data.([]any); ok {
		objects = objects[:0]
		for _, value := range array {
			if object, ok := value.(map[string]any); ok {
				objects = append(objects, object)
			}
		}
	}
	libraries := make([]MediaLibrary, 0, len(objects))
	for _, object := range objects {
		library := MediaLibrary{
			ID:     firstString(object, "guid", "id", "mdb_guid"),
			Name:   firstString(object, "name", "title"),
			Kind:   firstString(object, "category", "type", "view_type"),
			Poster: firstImagePath(object, "poster", "posters", "poster_url", "cover", "cover_url", "image", "image_url", "thumb"),
			Raw:    object,
		}
		if library.ID != "" {
			libraries = append(libraries, library)
		}
	}
	return libraries, nil
}

func (s *Server) Library(query string) ([]MediaItem, error) {
	return s.LibraryItems("", query)
}

func (s *Server) LibraryItems(libraryID, query string) ([]MediaItem, error) {
	if strings.TrimSpace(query) != "" {
		return s.searchItemsContext(context.Background(), libraryID, query)
	}
	const pageSize = 500
	items := make([]MediaItem, 0, pageSize)
	for page := 1; ; page++ {
		body := struct {
			Page     int `json:"page"`
			PageSize int `json:"page_size"`
		}{page, pageSize}
		requestBody := map[string]any{"page": body.Page, "page_size": body.PageSize}
		if libraryID != "" {
			requestBody["ancestor_guid"] = libraryID
		}
		var response any
		if err := s.request("POST", "v1", "item/list", requestBody, &response, s.tokenValue()); err != nil {
			return nil, err
		}
		data := unwrapData(response)
		batch := normalizeItems(findItemsList(data))
		items = append(items, batch...)
		total, _ := asInt(valueAt(data, "total"))
		if len(batch) == 0 || total > 0 && int64(len(items)) >= total || len(batch) < pageSize {
			break
		}
	}
	return filterLibraryItems(items, libraryID), nil
}

// LibraryPageContext returns one bounded page so opening a library never
// waits for the server to enumerate every item in it. Search responses on
// current fnOS versions are not consistently paginated, so search is sliced
// client-side after the authenticated server-side query.
func (s *Server) LibraryPageContext(ctx context.Context, libraryID, query string, page, pageSize int) ([]MediaItem, int, error) {
	return s.MediaPageContext(ctx, libraryID, "", query, page, pageSize)
}

// GlobalSearchContext returns the server's full search response once. The
// virtualized results grid only constructs the visible cards.
func (s *Server) GlobalSearchContext(ctx context.Context, query string) ([]MediaItem, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("搜索关键词不能为空")
	}
	return s.searchItemsContext(ctx, "", query)
}

func (s *Server) searchItemsContext(ctx context.Context, libraryID, query string) ([]MediaItem, error) {
	var response any
	if err := s.requestContext(ctx, "GET", "v1", searchRoute(libraryID, query), nil, &response, s.tokenValue()); err != nil {
		return nil, err
	}
	return filterSearchLibraryItems(normalizeItems(unwrapData(response)), libraryID)
}

// MediaPageContext reads a page from either a personal media library or one
// of fnOS's system-wide categories. The web client scopes category pages with
// item/list's type field (movie / tv), while personal libraries use
// ancestor_guid. Both filters may be combined for a category inside a library.
func (s *Server) MediaPageContext(ctx context.Context, libraryID, mediaType, query string, page, pageSize int) ([]MediaItem, int, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 100
	}
	if strings.TrimSpace(query) != "" {
		items, err := s.searchItemsContext(ctx, libraryID, query)
		if err != nil {
			return nil, 0, err
		}
		items = filterMediaItems(items, mediaType)
		if mediaType == "favorite" || mediaType == "watched" {
			filtered := items[:0]
			for _, item := range items {
				if mediaType == "favorite" && item.Favorite || mediaType == "watched" && item.Watched {
					filtered = append(filtered, item)
				}
			}
			items = filtered
		}
		total := len(items)
		start := (page - 1) * pageSize
		if start >= total {
			return []MediaItem{}, total, nil
		}
		end := start + pageSize
		if end > total {
			end = total
		}
		return items[start:end], total, nil
	}
	requestBody := map[string]any{"page": page, "page_size": pageSize}
	if libraryID != "" {
		requestBody["ancestor_guid"] = libraryID
	}
	route := "item/list"
	tags := map[string]any{}
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "movie":
		// fnOS's web client sends resource type filters inside tags.type.
		// A top-level `type` is ignored by item/list and can yield pages that
		// are filtered to empty on the client.
		tags["type"] = []string{"Movie"}
	case "tv":
		tags["type"] = []string{"TV"}
	case "favorite":
		route = "favorite/list"
	case "watched":
		tags["watched"] = "1"
	}
	if len(tags) > 0 {
		requestBody["tags"] = tags
	}
	var response any
	if err := s.requestContext(ctx, "POST", "v1", route, requestBody, &response, s.tokenValue()); err != nil {
		return nil, 0, err
	}
	data := unwrapData(response)
	items := normalizeItems(findItemsList(data))
	items = filterLibraryItems(items, libraryID)
	items = filterMediaItems(items, mediaType)
	if mediaType == "favorite" {
		for i := range items {
			items[i].Favorite = true
		}
	}
	if mediaType == "watched" {
		for i := range items {
			items[i].Watched = true
		}
	}
	total, _ := asInt(valueAt(data, "total"))
	if total <= 0 {
		total = int64((page-1)*pageSize + len(items))
		if len(items) == pageSize {
			total++ // indicate that another page may exist when the server omits total
		}
	}
	return items, int(total), nil
}

func filterMediaItems(items []MediaItem, mediaType string) []MediaItem {
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if mediaType == "" || mediaType == "favorite" || mediaType == "watched" {
		return items
	}
	want := normalizeMediaKind(map[string]any{"type": mediaType})
	out := make([]MediaItem, 0, len(items))
	for _, item := range items {
		if item.Kind == want {
			out = append(out, item)
		}
	}
	return out
}

func filterLibraryItems(items []MediaItem, libraryID string) []MediaItem {
	if libraryID == "" {
		return items
	}
	out := make([]MediaItem, 0, len(items))
	hasLibraryField := false
	for _, item := range items {
		itemLibraryID, hasID := itemLibrary(item.Raw)
		hasLibraryField = hasLibraryField || hasID
		if itemLibraryID == libraryID {
			out = append(out, item)
		}
	}
	// Some fnOS versions scope item/list by ancestor_guid but omit that field
	// from returned records. In that case trust the server-side selection.
	if !hasLibraryField {
		return items
	}
	return out
}

func searchRoute(libraryID, query string) string {
	values := url.Values{"q": {strings.TrimSpace(query)}}
	if libraryID != "" {
		values.Set("ancestor_guid", libraryID)
	}
	return "search/list?" + values.Encode()
}

// Unlike item/list, search/list may ignore the requested library scope. Never
// trust an unlabelled global search response as belonging to the selected library.
func filterSearchLibraryItems(items []MediaItem, libraryID string) ([]MediaItem, error) {
	if libraryID == "" {
		return items, nil
	}
	for _, item := range items {
		id, _ := itemLibrary(item.Raw)
		if id == "" {
			return nil, errors.New("搜索结果缺少影视库标识，无法确认所选影视库范围")
		}
	}
	return filterLibraryItems(items, libraryID), nil
}

func itemLibrary(raw map[string]any) (string, bool) {
	keys := []string{"mdb_guid", "mdbGuid", "mdb_id", "mdbId", "mediadb_guid", "mediadbGuid", "mediadb_id", "mediadbId", "library_guid", "libraryGuid", "library_id", "libraryId", "ancestor_guid", "ancestorGuid"}
	hasDirectField := false
	for _, key := range keys {
		if value, exists := raw[key]; exists {
			hasDirectField = true
			if id := anyString(value); id != "" {
				return id, true
			}
		}
	}
	for _, key := range []string{"mdb", "mediadb", "library", "ancestor"} {
		if nested, ok := raw[key].(map[string]any); ok {
			if id := firstString(nested, "guid", "id"); id != "" {
				return id, true
			}
		}
	}
	return "", hasDirectField
}

func (s *Server) Detail(item MediaItem) (MediaItem, error) {
	return s.DetailContext(context.Background(), item)
}

func (s *Server) DetailContext(ctx context.Context, item MediaItem) (MediaItem, error) {
	resource := "movie"
	if item.Kind == "tv" || item.IsSeries {
		resource = "tv"
	}
	apiRoute := resource + "/" + url.PathEscape(item.ID)
	var response any
	if err := s.requestContext(ctx, "GET", "v1", apiRoute, nil, &response, s.tokenValue()); err != nil {
		var httpErr *HTTPError
		if errors.As(err, &httpErr) && (httpErr.StatusCode == http.StatusNotFound || httpErr.StatusCode == http.StatusNotImplemented) {
			return item, nil
		}
		return item, err
	}
	detail := normalizeItem(detailObject(unwrapData(response)))
	return mergeMediaDetail(item, detail), nil
}

// ItemDetailContext reads the current unified item endpoint without changing
// the legacy detail flow used by existing pages.
func (s *Server) ItemDetailContext(ctx context.Context, item MediaItem) (MediaItem, error) {
	if strings.TrimSpace(item.ID) == "" {
		return item, errors.New("媒体缺少标识")
	}
	release, err := s.acquireHomeRequest(ctx)
	if err != nil {
		return item, err
	}
	defer release()
	var response any
	if err := s.requestContext(ctx, "GET", "v1", "item/"+url.PathEscape(item.ID), nil, &response, s.tokenValue()); err != nil {
		return item, err
	}
	return mergeMediaDetail(item, normalizeItem(detailObject(unwrapData(response)))), nil
}

type ContinueWatchingItem struct {
	Media      MediaItem
	RecordGUID string
	ParentGUID string
	Position   float64
	Duration   float64
}

func (s *Server) ContinueWatchingContext(ctx context.Context) ([]ContinueWatchingItem, error) {
	return s.ContinueWatchingProgressContext(ctx, nil)
}

// ContinueWatchingProgressContext publishes only confirmed positions, in server order.
func (s *Server) ContinueWatchingProgressContext(ctx context.Context, onProgress func([]ContinueWatchingItem)) ([]ContinueWatchingItem, error) {
	release, err := s.acquireHomeRequest(ctx)
	if err != nil {
		return nil, err
	}
	var response any
	err = s.requestContext(ctx, "GET", "v1", "play/list", nil, &response, s.tokenValue())
	release()
	if err != nil {
		return nil, err
	}
	records := make([]ContinueWatchingItem, 0)
	for _, object := range mapsFromList(unwrapData(response)) {
		mediaObject := object
		if nested, ok := object["item"].(map[string]any); ok {
			mediaObject = nested
		}
		media := normalizeItem(mediaObject)
		guid := firstString(object, "item_guid", "guid")
		if guid == "" {
			guid = media.ID
		}
		if media.ID == "" {
			media.ID = guid
		}
		if guid == "" || media.Title == "" {
			continue
		}
		parent := firstString(object, "parent_guid")
		if parent == "" {
			parent = media.SeriesParentID
		}
		duration := nonnegativeNumber(object, "duration", "total_duration")
		if duration == 0 {
			duration = nonnegativeNumber(mediaObject, "duration")
		}
		if video, ok := object["video_stream"].(map[string]any); ok && duration == 0 {
			duration = nonnegativeNumber(video, "duration")
		}
		records = append(records, ContinueWatchingItem{Media: media, RecordGUID: guid, ParentGUID: parent, Duration: duration})
	}
	resolved := make([]bool, len(records))
	snapshot := func() []ContinueWatchingItem {
		out := make([]ContinueWatchingItem, 0, len(records))
		for i, record := range records {
			if resolved[i] {
				record.Media = homeCacheMedia(record.Media)
				out = append(out, record)
			}
		}
		return out
	}
	var infoErrors []error
	// Complete the visible ten before fetching the full-history tail.
	for first := 0; first < len(records); {
		last := len(records)
		if first == 0 && last > 10 {
			last = 10
		}
		type result struct {
			index    int
			position float64
			err      error
		}
		jobs := make(chan int, last-first)
		results := make(chan result, 2)
		for i := first; i < last; i++ {
			jobs <- i
		}
		close(jobs)
		var workers sync.WaitGroup
		for worker := 0; worker < 2; worker++ {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for index := range jobs {
					if ctx.Err() != nil {
						return
					}
					release, err := s.acquireHomeRequest(ctx)
					var infoResponse any
					if err == nil {
						body := struct {
							ItemGuid string `json:"item_guid"`
						}{records[index].RecordGUID}
						err = s.requestContext(ctx, "POST", "v1", "play/info", body, &infoResponse, s.tokenValue())
						release()
					}
					position := nonnegativeNumber(firstObject(unwrapData(infoResponse)), "ts", "position", "playback_position")
					select {
					case results <- result{index, position, err}:
					case <-ctx.Done():
						return
					}
				}
			}()
		}
		go func() { workers.Wait(); close(results) }()
		completed := 0
		for result := range results {
			completed++
			if ctx.Err() != nil {
				continue
			}
			if result.err != nil {
				infoErrors = append(infoErrors, fmt.Errorf("读取续播位置失败（%s）：%w", records[result.index].RecordGUID, result.err))
				continue
			}
			record := &records[result.index]
			record.Position = result.position
			if record.Duration > 0 && record.Position > record.Duration {
				record.Position = record.Duration
			}
			resolved[result.index] = true
			// Publish every visible record, but batch the full-history tail to
			// avoid rebuilding a large virtualized grid for every response.
			if onProgress != nil && ctx.Err() == nil && (first == 0 || completed%10 == 0 || completed == last-first) {
				onProgress(snapshot())
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		first = last
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return snapshot(), errors.Join(infoErrors...)
}

func nonnegativeNumber(object map[string]any, keys ...string) float64 {
	value, err := strconv.ParseFloat(firstString(object, keys...), 64)
	if err != nil || value < 0 || value != value || value > 1e12 {
		return 0
	}
	return value
}

func metadataNames(value any) []string {
	var out []string
	if list, ok := value.([]any); ok {
		for _, entry := range list {
			name := anyString(entry)
			if object, ok := entry.(map[string]any); ok {
				name = firstString(object, "name", "title", "iso_3166_1")
			}
			if isNamedMetadata(name) {
				out = append(out, name)
			}
		}
	} else if name := anyString(value); isNamedMetadata(name) {
		out = []string{name}
	}
	return out
}

func isNamedMetadata(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	// Some NAS item responses expose genre IDs instead of localized names.
	// These identifiers are not useful presentation metadata.
	_, err := strconv.ParseFloat(name, 64)
	return err != nil
}

// ContinueWatchingDetailContext follows only actual parent identifiers, up to
// Episode -> Season -> TV. It never groups records by a title string.
func (s *Server) ContinueWatchingDetailContext(ctx context.Context, record ContinueWatchingItem) (MediaItem, error) {
	item, err := s.ItemDetailContext(ctx, record.Media)
	if err != nil {
		return item, err
	}
	if item.SeriesParentID == "" {
		item.SeriesParentID = record.ParentGUID
	}
	seen := map[string]bool{item.ID: true}
	for depth := 0; depth < 2 && (item.Kind == "episode" || item.Kind == "season"); depth++ {
		parent := item.SeriesParentID
		if item.SeriesID != "" {
			parent = item.SeriesID
		}
		if parent == "" || seen[parent] {
			break
		}
		seen[parent] = true
		item, err = s.ItemDetailContext(ctx, MediaItem{ID: parent})
		if err != nil {
			return record.Media, err
		}
	}
	return item, nil
}

func (s *Server) HomeCandidatesPageContext(ctx context.Context, libraryID string, page, pageSize int) ([]MediaItem, int, error) {
	candidates, total, err := s.homeCandidatesPageContext(ctx, libraryID, page, pageSize)
	if err != nil {
		return nil, 0, err
	}
	items := make([]MediaItem, 0, len(candidates))
	for _, candidate := range candidates {
		items = append(items, candidate.item)
	}
	return items, total, nil
}

func (s *Server) homeCandidatesPageContext(ctx context.Context, libraryID string, page, pageSize int) ([]homeSampleCandidate, int, error) {
	if strings.TrimSpace(libraryID) == "" {
		return nil, 0, errors.New("首页候选必须指定影视库")
	}
	release, err := s.acquireHomeRequest(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer release()
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 60
	}
	// fnOS personal libraries expose playable files as Video, rather than Movie.
	// Query leaf videos directly; Directory is a navigation node, not a highlight.
	body := map[string]any{"ancestor_guid": libraryID, "page": page, "page_size": pageSize, "tags": map[string]any{"type": []string{"Movie", "TV", "Video"}}}
	var response any
	if err := s.requestContext(ctx, "POST", "v1", "item/list", body, &response, s.tokenValue()); err != nil {
		return nil, 0, err
	}
	data := unwrapData(response)
	objects := findObjects(findItemsList(data))
	out := make([]homeSampleCandidate, 0, len(objects))
	seen := make(map[string]bool, len(objects))
	hasLibraryField := false
	for _, object := range objects {
		_, hasID := itemLibrary(object)
		hasLibraryField = hasLibraryField || hasID
	}
	for row, object := range objects {
		item := normalizeItem(object)
		itemLibraryID, hasID := itemLibrary(object)
		if item.ID == "" || item.Title == "" || seen[item.ID] || hasLibraryField && (!hasID || itemLibraryID != libraryID) {
			continue
		}
		switch strings.ToLower(firstString(item.Raw, "type")) {
		case "directory", "livechannel":
			continue
		}
		if item.Kind == "movie" || item.Kind == "tv" {
			seen[item.ID] = true
			out = append(out, homeSampleCandidate{item: item, row: row})
		}
	}
	// total is the server's raw paginated row count. The returned page above is
	// filtered to playable roots, so callers must use total only to choose a
	// page and must not treat it as an index into that filtered slice.
	total, _ := asInt(valueAt(data, "total"))
	if total < int64(len(objects)) {
		total = int64(len(objects))
	}
	return out, int(total), nil
}

func (s *Server) acquireHomeRequest(ctx context.Context) (func(), error) {
	s.mu.Lock()
	if s.homeGate == nil {
		s.homeGate = make(chan struct{}, 2)
	}
	gate := s.homeGate
	s.mu.Unlock()
	select {
	case gate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-gate
			return nil, err
		}
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func detailObject(value any) map[string]any {
	object := firstObject(value)
	for _, key := range []string{"item", "info", "detail", "movie", "tv"} {
		if nested, ok := object[key].(map[string]any); ok {
			return nested
		}
	}
	return object
}

func mergeMediaDetail(base, detail MediaItem) MediaItem {
	if detail.ID != "" {
		base.ID = detail.ID
	}
	if detail.MediaID != "" {
		base.MediaID = detail.MediaID
	}
	if detail.Title != "" {
		base.Title = detail.Title
	}
	if detail.Kind != "" {
		base.Kind = detail.Kind
		base.IsSeries = detail.IsSeries
	}
	if detail.Year != "" {
		base.Year = detail.Year
	}
	if detail.Rating != "" {
		base.Rating = detail.Rating
	}
	if detail.Overview != "" {
		base.Overview = detail.Overview
	}
	if detail.Poster != "" {
		base.Poster = detail.Poster
	}
	if detail.Backdrop != "" {
		base.Backdrop = detail.Backdrop
	}
	if detail.Logo != "" {
		base.Logo = detail.Logo
	}
	if len(detail.Genres) > 0 {
		base.Genres = detail.Genres
	}
	if len(detail.Countries) > 0 {
		base.Countries = detail.Countries
	}
	if detail.SeriesParentID != "" {
		base.SeriesParentID = detail.SeriesParentID
	}
	if detail.SeasonNumber > 0 {
		base.SeasonNumber = detail.SeasonNumber
	}
	if detail.EpisodeNumber > 0 {
		base.EpisodeNumber = detail.EpisodeNumber
	}
	if detail.SeriesTitle != "" {
		base.SeriesTitle = detail.SeriesTitle
	}
	if detail.SeriesID != "" {
		base.SeriesID = detail.SeriesID
	}
	if detail.Favorite {
		base.Favorite = true
	}
	if detail.Watched {
		base.Watched = true
	}
	if len(detail.Sources) > 0 {
		base.Sources = detail.Sources
	}
	if len(detail.Cast) > 0 {
		base.Cast = detail.Cast
	}
	if len(detail.Raw) > 0 {
		merged := make(map[string]any, len(base.Raw)+len(detail.Raw))
		for key, value := range base.Raw {
			merged[key] = value
		}
		for key, value := range detail.Raw {
			merged[key] = value
		}
		base.Raw = merged
	}
	return base
}

// People returns the people credited on a movie or series. fnOS exposes the
// list separately from item detail; an empty response is a normal case.
func (s *Server) People(itemID string) ([]CastMember, error) {
	return s.PeopleContext(context.Background(), itemID)
}

func (s *Server) PeopleContext(ctx context.Context, itemID string) ([]CastMember, error) {
	if strings.TrimSpace(itemID) == "" {
		return nil, fmt.Errorf("媒体缺少标识，无法读取演职员")
	}
	body := map[string]any{"guid": itemID, "page": 1, "page_size": 200}
	var response any
	if err := s.requestContext(ctx, "POST", "v1", "person/list/"+url.PathEscape(itemID), body, &response, s.tokenValue()); err != nil {
		return nil, err
	}
	data := unwrapData(response)
	objects := mapsFromList(data)
	people := make([]CastMember, 0, len(objects))
	for _, object := range objects {
		person := CastMember{
			Favorite:   anyBool(object["favorite"]) || anyBool(object["is_favorite"]) || anyBool(object["isFavorite"]),
			ID:         firstString(object, "person_guid", "guid", "item_guid"),
			Name:       firstString(object, "name", "person_name", "original_name"),
			Role:       firstString(object, "role", "character", "character_name", "characterName"),
			Job:        firstString(object, "job", "known_for_department"),
			Department: firstString(object, "department"),
			Profile:    firstImagePath(object, "profile_path", "profilePath", "profile", "image", "image_url", "person_image"),
			Order:      parseMediaNumber(firstString(object, "order", "sort")),
		}
		if person.Name != "" {
			people = append(people, person)
		}
	}
	sort.SliceStable(people, func(i, j int) bool { return people[i].Order < people[j].Order })
	return people, nil
}

// PersonItems returns the media items credited to a specific person/actor.
func (s *Server) PersonItems(personGUID string) ([]MediaItem, error) {
	return s.PersonItemsContext(context.Background(), personGUID)
}

func (s *Server) PersonItemsContext(ctx context.Context, personGUID string) ([]MediaItem, error) {
	if strings.TrimSpace(personGUID) == "" {
		return nil, fmt.Errorf("缺少人物标识，无法读取作品列表")
	}
	const pageSize = 200
	items := make([]MediaItem, 0, pageSize)
	seen := make(map[string]bool)
	for page := 1; ; page++ {
		body := map[string]any{"person_guid": personGUID, "page": page, "page_size": pageSize, "sort_column": "update_time", "sort_type": "desc"}
		var response any
		if err := s.requestContext(ctx, "POST", "v1", "person/item/list", body, &response, s.tokenValue()); err != nil {
			return nil, err
		}
		data := unwrapData(response)
		batch := normalizeItems(findItemsList(data))
		added := 0
		for _, item := range batch {
			if item.ID != "" && seen[item.ID] {
				continue
			}
			if item.ID != "" {
				seen[item.ID] = true
			}
			items = append(items, item)
			added++
		}
		total, _ := asInt(valueAt(data, "total"))
		if len(batch) == 0 || len(batch) < pageSize || added == 0 || total > 0 && int64(len(items)) >= total {
			break
		}
	}
	return items, nil
}

func mapsFromList(value any) []map[string]any {
	switch current := value.(type) {
	case []any:
		out := make([]map[string]any, 0, len(current))
		for _, entry := range current {
			if object, ok := entry.(map[string]any); ok {
				out = append(out, object)
			}
		}
		return out
	case map[string]any:
		for _, key := range []string{"list", "items", "results", "data"} {
			if nested, ok := current[key]; ok {
				if out := mapsFromList(nested); len(out) > 0 {
					return out
				}
			}
		}
	}
	return nil
}

// SeriesSeasons requests the season nodes under a TV root. Episode data is
// requested separately when the user selects a season.
func (s *Server) SeriesSeasons(series MediaItem) ([]MediaSeason, error) {
	return s.SeriesSeasonsContext(context.Background(), series)
}

func (s *Server) SeriesSeasonsContext(ctx context.Context, series MediaItem) ([]MediaSeason, error) {
	if strings.TrimSpace(series.ID) == "" {
		return nil, fmt.Errorf("剧集缺少服务器标识")
	}
	var response any
	if err := s.requestContext(ctx, "GET", "v1", "season/list/"+url.PathEscape(series.ID), nil, &response, s.tokenValue()); err != nil {
		return nil, err
	}
	seasonItems := normalizeItems(unwrapData(response))
	seasons := make([]MediaSeason, 0, len(seasonItems))
	for _, item := range seasonItems {
		season := MediaSeason{
			ID: item.ID, Title: item.Title,
			Number: parseMediaNumber(firstString(item.Raw, "season_number", "number")),
		}
		seasons = append(seasons, season)
	}
	if len(seasons) == 0 {
		return nil, fmt.Errorf("服务器没有返回该剧集的季列表")
	}
	sort.SliceStable(seasons, func(i, j int) bool { return seasons[i].Number < seasons[j].Number })
	return seasons, nil
}

func (s *Server) SeasonEpisodes(seasonID string) ([]MediaItem, error) {
	return s.SeasonEpisodesContext(context.Background(), seasonID)
}

func (s *Server) SeasonEpisodesContext(ctx context.Context, seasonID string) ([]MediaItem, error) {
	if strings.TrimSpace(seasonID) == "" {
		return nil, fmt.Errorf("季度缺少服务器标识")
	}
	var response any
	if err := s.requestContext(ctx, "GET", "v1", "episode/list/"+url.PathEscape(seasonID), nil, &response, s.tokenValue()); err != nil {
		return nil, err
	}
	items := normalizeItems(findItemsList(unwrapData(response)))
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].EpisodeNumber != items[j].EpisodeNumber {
			return items[i].EpisodeNumber < items[j].EpisodeNumber
		}
		return items[i].Title < items[j].Title
	})
	return items, nil
}

func (s *Server) Playback(item MediaItem) (PlaybackResult, error) {
	return s.PlaybackContext(context.Background(), item)
}

func (s *Server) PlaybackContext(ctx context.Context, item MediaItem) (PlaybackResult, error) {
	var infoResponse any
	infoBody := struct {
		ItemGuid string `json:"item_guid"`
	}{item.ID}
	if err := s.requestContext(ctx, "POST", "v1", "play/info", infoBody, &infoResponse, s.tokenValue()); err != nil {
		return PlaybackResult{}, err
	}
	info := firstObject(unwrapData(infoResponse))
	mediaGuid := firstString(info, "media_guid")
	if mediaGuid == "" {
		return PlaybackResult{}, errors.New("服务器没有返回媒体播放标识")
	}
	requestBody := struct {
		MediaGuid string              `json:"media_guid"`
		IP        string              `json:"ip"`
		Header    map[string][]string `json:"header"`
	}{mediaGuid, "fnmovie-windows", map[string][]string{"User-Agent": {"FnMovie/0.1"}}}
	var playResponse any
	if err := s.requestContext(ctx, "POST", "v1", "stream", requestBody, &playResponse, s.tokenValue()); err != nil {
		return PlaybackResult{}, err
	}
	playData := firstObject(unwrapData(playResponse))
	qualities, _ := playData["direct_link_qualities"].([]any)
	if len(qualities) == 0 {
		qualities, _ = playData["qualities"].([]any)
	}
	var selected map[string]any
	for _, value := range qualities {
		quality, _ := value.(map[string]any)
		if quality == nil || firstString(quality, "url") == "" {
			continue
		}
		if selected == nil || qualityBitrate(quality) > qualityBitrate(selected) {
			selected = quality
		}
	}
	video, _ := playData["video_stream"].(map[string]any)
	duration, _ := video["duration"].(float64)
	resumeAt, _ := info["ts"].(float64)
	if resumeAt < 0 || duration > 0 && resumeAt > duration {
		resumeAt = 0
	} else {
		resumeAt = normalizeResumePosition(resumeAt, duration)
	}
	if selected != nil {
		candidate, err := s.absoluteURL(firstString(selected, "url"))
		if err != nil {
			return PlaybackResult{}, fmt.Errorf("服务器返回了无效的播放地址：%w", err)
		}
		candidateURL, _ := url.Parse(candidate)
		baseURL, _ := url.Parse(s.baseURLValue())
		// Flymoo's direct links can point at an external cloud host and may
		// require browser-only cookies. Prefer a NAS-hosted direct URL; for
		// external links use the authenticated range endpoint, which supports
		// seeks and was verified against the server's Range response.
		if candidateURL != nil && baseURL != nil && strings.EqualFold(candidateURL.Host, baseURL.Host) {
			return PlaybackResult{URL: candidate, Quality: firstString(selected, "resolution"), MediaID: mediaGuid, Duration: duration, ResumeAt: resumeAt}, nil
		}
	}
	return PlaybackResult{URL: s.endpoint("v1", "media/range/"+url.PathEscape(mediaGuid)), Quality: "NAS 原画", MediaID: mediaGuid, Duration: duration, ResumeAt: resumeAt}, nil
}

// A resume point at the very end leaves no time to interact with playback
// controls and immediately completes the media. Restart near-complete items
// so the user can replay or seek to a different position.
func normalizeResumePosition(position, duration float64) float64 {
	if position <= 0 || duration <= 0 || position >= duration {
		if duration > 0 && position >= duration {
			return 0
		}
		return position
	}
	threshold := duration * 0.02
	if threshold < 15 {
		threshold = 15
	}
	if threshold > 120 {
		threshold = 120
	}
	if duration-position <= threshold {
		return 0
	}
	return position
}

// ProxyPlayback streams media through a random loopback URL so mpv never needs
// the server token in its command line. Range headers and response bodies pass
// through unchanged, allowing mpv to seek in the original NAS file.
func (s *Server) ProxyPlayback(upstream string) (string, *PlaybackProxy, error) {
	absolute, err := s.absoluteURL(upstream)
	if err != nil {
		return "", nil, errors.New("服务器返回了无效的播放地址")
	}
	target, err := url.Parse(absolute)
	if err != nil || target.Host == "" || (target.Scheme != "http" && target.Scheme != "https") {
		return "", nil, errors.New("服务器返回了无效的播放地址")
	}
	var randomPath [24]byte
	if _, err := rand.Read(randomPath[:]); err != nil {
		return "", nil, fmt.Errorf("无法生成本地播放会话：%w", err)
	}
	key := hex.EncodeToString(randomPath[:])
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, fmt.Errorf("无法启动本地播放代理：%w", err)
	}
	base, _ := url.Parse(s.baseURLValue())
	token := s.tokenValue()
	attachToken := sameOrigin(base, target)
	proxy := &httputil.ReverseProxy{
		Director: func(request *http.Request) {
			request.URL.Scheme = target.Scheme
			request.URL.Host = target.Host
			request.URL.Path = target.Path
			request.URL.RawPath = target.RawPath
			request.URL.RawQuery = target.RawQuery
			request.Host = target.Host
			if attachToken && token != "" {
				request.Header.Set("Authorization", token)
				request.Header.Set("authx", signature(request.URL, request.Method, nil))
			} else {
				request.Header.Del("Authorization")
				request.Header.Del("authx")
			}
		},
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+key {
			http.NotFound(w, r)
			return
		}
		proxy.ServeHTTP(w, r)
	})
	localServer := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = localServer.Serve(listener) }()
	return fmt.Sprintf("http://127.0.0.1:%d/%s", listener.Addr().(*net.TCPAddr).Port, key), &PlaybackProxy{server: localServer, listener: listener}, nil
}

func qualityBitrate(quality map[string]any) float64 {
	value, ok := quality["bitrate"].(float64)
	if !ok {
		return 0
	}
	return value
}

func (s *Server) ToggleFavorite(item MediaItem) error {
	return s.ToggleFavoriteContext(context.Background(), item)
}

func (s *Server) ToggleFavoriteContext(ctx context.Context, item MediaItem) error {
	body := struct {
		ItemGuid string `json:"item_guid"`
	}{item.ID}
	var response any
	if item.Favorite {
		return s.requestContext(ctx, "DELETE", "v1", "item/favorite", body, &response, s.tokenValue())
	}
	return s.requestContext(ctx, "PUT", "v1", "item/favorite", body, &response, s.tokenValue())
}

func (s *Server) UpdateProgress(itemGuid, mediaGuid string, position, duration float64) error {
	return s.UpdateProgressContext(context.Background(), itemGuid, mediaGuid, position, duration)
}

func (s *Server) UpdateProgressContext(ctx context.Context, itemGuid, mediaGuid string, position, _ float64) error {
	body := struct {
		MediaGuid string `json:"media_guid"`
		ItemGuid  string `json:"item_guid"`
		TS        int64  `json:"ts"`
	}{mediaGuid, itemGuid, int64(position)}
	var response any
	return s.requestContext(ctx, "POST", "v1", "play/record", body, &response, s.tokenValue())
}

func (s *Server) absoluteURL(value string) (string, error) {
	base, err := url.Parse(s.baseURLValue())
	if err != nil {
		return "", err
	}
	ref, err := url.Parse(value)
	if err != nil {
		return "", err
	}
	resolved := base.ResolveReference(ref)
	if resolved.Host == "" || (resolved.Scheme != "http" && resolved.Scheme != "https") {
		return "", errors.New("无效的服务器地址")
	}
	return resolved.String(), nil
}

func (s *Server) FetchImage(value string) ([]byte, error) {
	return s.FetchImageContext(context.Background(), value)
}

func (s *Server) FetchImageContext(ctx context.Context, value string) ([]byte, error) {
	imageURL, err := s.absoluteURL(value)
	if err != nil {
		return nil, err
	}
	parsed, err := url.Parse(imageURL)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Trim-Client", "web")
	req.Header.Set("X-Trim-Client-Version", "631")
	base, _ := url.Parse(s.baseURLValue())
	token := s.tokenValue()
	if token != "" && sameOrigin(parsed, base) {
		req.Header.Set("authx", signature(parsed, http.MethodGet, nil))
		req.Header.Set("Authorization", token)
	}
	response, err := s.doRequest(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("图片请求失败：HTTP %d", response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, 8<<20))
}

func sameOrigin(a, b *url.URL) bool {
	return a != nil && b != nil && strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// net/http forwards Authorization to the same hostname even when its port or
// scheme changes. Apply the stricter NAS origin boundary on every redirect.
func (s *Server) doRequest(req *http.Request) (*http.Response, error) {
	client := *s.client
	previousCheck := client.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if previousCheck != nil {
			if err := previousCheck(next, via); err != nil {
				return err
			}
		} else if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if !sameOrigin(req.URL, next.URL) {
			next.Header.Del("Authorization")
			next.Header.Del("authx")
		} else if req.Header.Get("authx") != "" {
			var payload []byte
			if next.GetBody != nil {
				body, err := next.GetBody()
				if err != nil {
					return err
				}
				payload, err = io.ReadAll(body)
				_ = body.Close()
				if err != nil {
					return err
				}
			}
			next.Header.Set("authx", signature(next.URL, next.Method, payload))
		}
		return nil
	}
	return client.Do(req)
}

func (s *Server) request(method, version, route string, body any, dest any, token string) error {
	return s.requestContext(context.Background(), method, version, route, body, dest, token)
}

func (s *Server) requestContext(ctx context.Context, method, version, route string, body any, dest any, token string) error {
	fullURL := s.endpoint(version, route)
	var payload []byte
	var err error
	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Trim-Client", "web")
	req.Header.Set("X-Trim-Client-Version", "631")
	req.Header.Set("authx", signature(req.URL, method, payload))
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	resp, err := s.doRequest(req)
	if err != nil {
		return fmt.Errorf("连接服务器失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.Request != nil && resp.Request.URL != nil &&
		(sameOrigin(req.URL, resp.Request.URL) || (token == "" && strings.EqualFold(req.URL.Hostname(), resp.Request.URL.Hostname()))) {
		if apiIndex := strings.Index(resp.Request.URL.Path, "/api/"); apiIndex >= 0 {
			resolvedBase := *resp.Request.URL
			resolvedBase.Path = strings.TrimRight(resp.Request.URL.Path[:apiIndex], "/")
			resolvedBase.RawPath = ""
			resolvedBase.RawQuery = ""
			resolvedBase.Fragment = ""
			s.mu.Lock()
			s.baseURL = strings.TrimRight(resolvedBase.String(), "/")
			s.mu.Unlock()
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &HTTPError{StatusCode: resp.StatusCode}
	}
	if err := json.Unmarshal(data, dest); err != nil {
		return fmt.Errorf("服务器返回了无法识别的数据: %w", err)
	}
	var apiError APIError
	if err := json.Unmarshal(data, &apiError); err == nil && apiError.Code != 0 && apiError.Code != 200 && apiError.Code != 2000 {
		return &apiError
	}
	return nil
}

func signature(endpoint *url.URL, method string, body []byte) string {
	nonce := strconv.Itoa(100000 + time.Now().Nanosecond()%900000)
	timestamp := strconv.FormatInt(time.Now().UnixMilli(), 10)
	var digest string
	if strings.EqualFold(method, http.MethodGet) {
		values := endpoint.Query()
		keys := make([]string, 0, len(values))
		for key := range values {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		pairs := make(url.Values)
		for _, key := range keys {
			for _, value := range values[key] {
				pairs.Add(key, value)
			}
		}
		canonical := strings.ReplaceAll(pairs.Encode(), "+", "%20")
		if decoded, err := url.QueryUnescape(canonical); err == nil {
			canonical = decoded
		}
		digest = md5Hex([]byte(canonical))
	} else if len(body) > 0 {
		digest = md5Hex(body)
	} else {
		digest = md5Hex(nil)
	}
	message := strings.Join([]string{clientSignSeed, endpoint.EscapedPath(), nonce, timestamp, digest, clientAPIKey}, "_")
	return "nonce=" + nonce + "&timestamp=" + timestamp + "&sign=" + md5Hex([]byte(message))
}

func md5Hex(value []byte) string {
	sum := md5.Sum(value)
	return hex.EncodeToString(sum[:])
}

func unwrapData(value any) any {
	if m, ok := value.(map[string]any); ok {
		if data, exists := m["data"]; exists {
			return data
		}
	}
	return value
}

func normalizeItems(value any) []MediaItem {
	objects := findObjects(value)
	items := make([]MediaItem, 0, len(objects))
	seen := make(map[string]bool)
	for _, object := range objects {
		item := normalizeItem(object)
		if item.ID == "" || item.Title == "" || seen[item.ID] {
			continue
		}
		seen[item.ID] = true
		items = append(items, item)
	}
	return items
}

func normalizeItem(object map[string]any) MediaItem {
	item := MediaItem{Raw: object}
	item.ID = firstString(object, "guid", "id", "media_id", "mediaId")
	item.MediaID = firstString(object, "media_guid", "mediaGuid")
	item.Title = firstString(object, "title", "name", "original_title", "display_name", "file_name")
	item.Kind = normalizeMediaKind(object)
	item.SeriesTitle = firstString(object, "tv_title", "tvTitle", "series_title", "seriesTitle", "tv_name", "show_title", "showTitle")
	item.SeriesID = firstString(object, "tv_guid", "tvGuid", "series_guid", "seriesGuid", "tv_id", "tvId", "series_id", "seriesId")
	item.SeriesParentID = firstString(object, "parent_guid", "parentGuid")
	item.SeasonNumber = parseMediaNumber(firstString(object, "season_number", "seasonNumber"))
	item.EpisodeNumber = parseMediaNumber(firstString(object, "episode_number", "episodeNumber"))
	item.IsSeries = item.Kind == "tv"
	item.Year = firstString(object, "year", "release_date", "air_date", "first_air_date", "last_air_date")
	if len(item.Year) >= 4 {
		item.Year = item.Year[:4]
	}
	item.Rating = formatRating(firstString(object, "rating", "score", "vote_average"))
	item.Overview = firstString(object, "overview", "description", "summary", "plot")
	item.Poster = firstImagePath(object, "poster", "posters", "poster_list", "poster_url", "posterUrl", "image", "image_url", "cover", "poster_path", "posterPath", "avatar", "photo", "profile_path", "head_path", "thumb")
	item.Backdrop = firstImagePath(object, "backdrops", "backdrop", "backdrop_path", "backdrop_url")
	item.Logo = firstImagePath(object, "logos", "logo", "logo_path", "logo_url")
	item.Genres = metadataNames(object["genres"])
	item.Countries = metadataNames(object["production_countries"])
	item.Favorite = anyBool(object["favorite"]) || anyBool(object["is_favorite"]) || anyBool(object["isFavorite"])
	item.Watched = anyBool(object["is_watched"]) || anyBool(object["watched"])
	item.AddedAt = firstString(object, "create_time", "created_at", "ts", "release_date")
	return item
}

// normalizeMediaKind handles fnOS versions that expose the same hierarchy
// classification in different fields. Prefer a recognized hierarchy type
// over generic values such as "folder" or "video".
func normalizeMediaKind(object map[string]any) string {
	types := []string{
		firstString(object, "type"), firstString(object, "media_type", "mediaType"),
		firstString(object, "category"), firstString(object, "item_type", "itemType"),
	}
	for _, value := range types {
		kind := strings.ToLower(strings.TrimSpace(value))
		switch {
		case strings.Contains(kind, "directory"):
			return "directory"
		case strings.Contains(kind, "livechannel") || strings.Contains(kind, "live channel"):
			return "livechannel"
		case strings.Contains(kind, "person") || strings.Contains(kind, "actor") || strings.Contains(kind, "cast"):
			return "person"
		case strings.Contains(kind, "episode"):
			return "episode"
		case strings.Contains(kind, "season"):
			return "season"
		case strings.Contains(kind, "tv") || strings.Contains(kind, "series") || strings.Contains(kind, "show"):
			return "tv"
		case strings.Contains(kind, "movie") || kind == "film":
			return "movie"
		case kind == "video":
			// Video is a generic file type; later fields may identify a TV root.
		}
	}
	seasonNum := parseMediaNumber(firstString(object, "season_number", "seasonNumber"))
	episodeNum := parseMediaNumber(firstString(object, "episode_number", "episodeNumber"))
	if firstString(object, "season_guid", "seasonGuid", "season_id", "seasonId") != "" ||
		(seasonNum > 0 && episodeNum == 0) {
		return "season"
	}
	if firstString(object, "tv_guid", "tvGuid", "series_guid", "seriesGuid", "tv_id", "tvId", "series_id", "seriesId",
		"tv_title", "series_title", "show_title") != "" || episodeNum > 0 {
		return "episode"
	}
	return "movie"
}

func firstImagePath(object map[string]any, keys ...string) string {
	for _, key := range keys {
		value, exists := object[key]
		if !exists || value == nil {
			continue
		}
		if imagePath := anyString(value); imagePath != "" {
			return imagePath
		}
		switch current := value.(type) {
		case []any:
			for _, entry := range current {
				if imagePath := imagePathFromValue(entry); imagePath != "" {
					return imagePath
				}
			}
		case map[string]any:
			if imagePath := imagePathFromValue(current); imagePath != "" {
				return imagePath
			}
		}
	}
	return ""
}

func imagePathFromValue(value any) string {
	if text := anyString(value); text != "" {
		return text
	}
	object, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	return firstString(object, "url", "path", "src", "image", "poster_path", "profile_path", "file")
}

func parseMediaNumber(value string) int {
	number, _ := strconv.Atoi(strings.TrimSpace(value))
	return number
}

func formatRating(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	rating, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return value
	}
	return strconv.FormatFloat(rating, 'f', 1, 64)
}

func findObjects(value any) []map[string]any {
	switch current := value.(type) {
	case []any:
		out := make([]map[string]any, 0, len(current))
		for _, child := range current {
			out = append(out, findObjects(child)...)
		}
		return out
	case map[string]any:
		if _, hasTitle := current["title"]; hasTitle {
			return []map[string]any{current}
		}
		if _, hasID := current["guid"]; hasID {
			return []map[string]any{current}
		}
		keys := []string{"list", "items", "data", "results", "medias", "movies", "tv", "records", "rows"}
		for _, key := range keys {
			if nested, ok := current[key]; ok {
				if found := findObjects(nested); len(found) > 0 {
					return found
				}
			}
		}
	}
	return nil
}

func firstObject(value any) map[string]any {
	objects := findObjects(value)
	if len(objects) > 0 {
		return objects[0]
	}
	if object, ok := value.(map[string]any); ok {
		return object
	}
	return nil
}

func firstString(object map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := object[key]; ok {
			if text := anyString(value); text != "" {
				return text
			}
		}
	}
	return ""
}

func anyString(value any) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', 1, 64)
	case json.Number:
		return v.String()
	}
	return ""
}

func anyBool(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case string:
		return strings.EqualFold(v, "true") || v == "1"
	}
	return false
}

func findItemsList(value any) any {
	if object, ok := value.(map[string]any); ok {
		if list, exists := object["list"]; exists {
			return list
		}
	}
	return value
}

func valueAt(value any, key string) any {
	if object, ok := value.(map[string]any); ok {
		return object[key]
	}
	return nil
}

func asInt(value any) (int64, bool) {
	switch n := value.(type) {
	case float64:
		return int64(n), true
	case json.Number:
		value, err := n.Int64()
		return value, err == nil
	case int:
		return int64(n), true
	}
	return 0, false
}

func (m MediaItem) Subtitle() string {
	parts := make([]string, 0, 2)
	if m.Year != "" {
		parts = append(parts, m.Year)
	}
	if m.Rating != "" {
		parts = append(parts, "★ "+m.Rating)
	}
	return strings.Join(parts, " · ")
}

func (s *Server) imageURL(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://") {
		return value
	}
	base, err := url.Parse(s.baseURLValue())
	if err != nil {
		return value
	}
	if strings.HasPrefix(value, "//") {
		return base.Scheme + ":" + value
	}
	basePath := strings.TrimRight(base.Path, "/")
	pathValue := value
	if strings.HasPrefix(pathValue, basePath+"/") {
		base.Path = pathValue
	} else {
		pathValue = strings.TrimLeft(pathValue, "/")
		if strings.HasPrefix(pathValue, "api/") {
			base.Path = basePath + "/" + pathValue
		} else if strings.HasPrefix(pathValue, "sys/img/") {
			base.Path = basePath + "/api/v1/" + pathValue
		} else {
			cleaned := strings.TrimPrefix(path.Clean("/"+pathValue), "/")
			base.Path = basePath + "/api/v1/sys/img/" + cleaned
		}
	}
	return base.String()
}
