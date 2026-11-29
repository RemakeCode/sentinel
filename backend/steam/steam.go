package steam

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sentinel/backend"
	"sentinel/backend/ach"
	"sentinel/backend/config"
	"sentinel/backend/steam/types"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
)

type achievement struct {
	Name             string
	DisplayName      string
	Description      string
	Icon             string
	IconGray         string
	DefaultValue     int
	Hidden           int
	GlobalPercentage *float64 `json:",omitempty"`
	IsRare           bool
	CurrentAch       ach.Achievement // or map[string]ach.Achievement if you strictly wanted a map, but since a single achievement has only one progress object, ach.Achievement is better.
}

type GameBasics struct {
	AppID         string
	Name          string
	HeaderImage   string
	PortraitImage string
	Achievement   struct {
		Total int
		List  []achievement
	}
}

type LibrarySyncStatus struct {
	State   string
	Current uint32
	Total   uint32
	Failed  uint32
}

type LatestUnlock struct {
	AppID        string `json:"appId"`
	LatestUnlock int64  `json:"latestUnlock"`
}

type LibraryData struct {
	Games        []*GameBasics `json:"games"`
	LatestUnlock *LatestUnlock `json:"latestUnlock"`
}

type gameBasicsResponse struct {
	Success bool `json:"success"`
	Data    struct {
		SteamAppID    int    `json:"steam_appid"`
		Name          string `json:"name"`
		HeaderImage   string `json:"header_image"`
		PortraitImage string
	} `json:"data"`
}

type communityData struct {
	Icon     string
	IconGray string
	Hidden   int
}

type steamHuntersAchievement struct {
	ApiName         string          `json:"apiName"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	SteamPercentage json.RawMessage `json:"steamPercentage"`
}

// GlobalAchievementPercentage represents a single achievement's global unlock rate
type GlobalAchievementPercentage struct {
	Name    string `json:"name"`
	Percent string `json:"percent"`
	IsRare  bool   `json:"isRare"`
}

// AppSearchResult is a Steam app returned by the community search endpoint.
type AppSearchResult struct {
	AppID string `json:"appId"`
	Name  string `json:"name"`
	Icon  string `json:"icon"`
}

var ErrInvalidSearchQuery = errors.New("game search query is required")

type Config interface {
	GetSteamDataSource() config.SteamSource
	GetLanguage() types.Language
}

type Service struct {
	Config Config
	Ach    *ach.Service

	syncStatusMu sync.RWMutex
	syncStatus   LibrarySyncStatus

	clientOnce       sync.Once
	client           *http.Client
	assetLimiterOnce sync.Once
	assetLimiter     chan struct{}
}

type LibrarySort string

const (
	LibrarySortNone           LibrarySort = ""
	LibrarySortNameAsc        LibrarySort = "name-asc"
	LibrarySortNameDesc       LibrarySort = "name-desc"
	LibrarySortLatestUnlock   LibrarySort = "latest-unlock"
	LibrarySortCompletionDesc LibrarySort = "completion-desc"
)

type assetCacheTask struct {
	Kind    string
	AppID   string
	URL     string
	CacheFn func() error
}

// Response struct for ISteamUserStats/GetSchemaForGame
// NOTE: This API returns empty descriptions for hidden achievements
// Kept for reference; use fetchAchievementsWithKeyLegacy as fallback if needed
type schemaResponse struct {
	Game struct {
		GameName           string `json:"gameName"`
		AvailableGameStats struct {
			Achievements []struct {
				Name         string `json:"name"`
				DefaultValue int    `json:"defaultvalue"`
				DisplayName  string `json:"displayName"`
				Hidden       int    `json:"hidden"`
				Description  string `json:"description"`
				Icon         string `json:"icon"`
				IconGray     string `json:"icongray"`
			} `json:"achievements"`
		} `json:"availableGameStats"`
	} `json:"game"`
}

// Response struct for IPlayerService/GetGameAchievements
// Returns full descriptions including for hidden achievements
type gameAchievementsResponse struct {
	Response struct {
		Achievements []struct {
			Apiname     string          `json:"internal_name"`
			DisplayName string          `json:"localized_name"`
			Description string          `json:"localized_desc"`
			Icon        string          `json:"icon"`
			IconGray    string          `json:"icon_gray"`
			Hidden      bool            `json:"hidden"`
			Percentage  json.RawMessage `json:"player_percent_unlocked"`
		} `json:"achievements"`
	} `json:"response"`
}

type communityPageData struct {
	RenderContext struct {
		QueryData string `json:"queryData"`
	} `json:"renderContext"`
}

type communityQueryData struct {
	Queries []struct {
		QueryKey []any `json:"queryKey"`
		State    struct {
			Data json.RawMessage `json:"data"`
		} `json:"state"`
	} `json:"queries"`
}

type communityAchievementSchema struct {
	AppID  int `json:"appid"`
	Groups []struct {
		Achievements []struct {
			APIName  string `json:"api_name"`
			Hidden   *bool  `json:"hidden"`
			Icon     string `json:"icon_achieved"`
			IconGray string `json:"icon_unachieved"`
		} `json:"achievements"`
	} `json:"groups"`
}

func (s *Service) Start(ctx context.Context) error {
	if s.Config == nil {
		c, err := config.Get()
		if err != nil {
			return err
		}
		s.Config = c
	}
	slog.Info("Steam service startup complete")
	return nil
}

func (s *Service) RefetchGameData(appID string) (*GameBasics, error) {
	appID = strings.TrimSpace(appID)
	if appID == "" {
		return nil, errors.New("appID is required")
	}
	for _, r := range appID {
		if r < '0' || r > '9' {
			return nil, fmt.Errorf("invalid appID: %s", appID)
		}
	}

	language := s.Config.GetLanguage().API
	game, err := s.fetchGameDataFresh(appID, language)
	if err != nil {
		return nil, err
	}

	return game, nil
}

// SearchApps searches Steam's public app index by game name.
func (s *Service) SearchApps(query string) ([]AppSearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, ErrInvalidSearchQuery
	}

	requestURL := "https://steamcommunity.com/actions/SearchApps/" + url.PathEscape(query)
	response, err := s.httpClient().Get(requestURL)
	if err != nil {
		return nil, fmt.Errorf("search Steam apps: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search Steam apps: unexpected status %s", response.Status)
	}

	var results []AppSearchResult
	if err := json.NewDecoder(response.Body).Decode(&results); err != nil {
		return nil, fmt.Errorf("decode Steam app search: %w", err)
	}

	return results[:min(10, len(results))], nil
}

func (s *Service) GetLibrarySyncStatus() LibrarySyncStatus {
	s.syncStatusMu.RLock()
	defer s.syncStatusMu.RUnlock()

	if s.syncStatus.State == "" {
		return LibrarySyncStatus{State: "idle"}
	}

	return s.syncStatus
}

func (s *Service) startLibrarySync(total uint32) {
	s.syncStatusMu.Lock()
	defer s.syncStatusMu.Unlock()

	s.syncStatus = LibrarySyncStatus{
		State:   "running",
		Current: 0,
		Total:   total,
		Failed:  0,
	}
}

func (s *Service) advanceLibrarySync(failed bool) LibrarySyncStatus {
	s.syncStatusMu.Lock()
	defer s.syncStatusMu.Unlock()

	if s.syncStatus.State == "" || s.syncStatus.State == "idle" {
		s.syncStatus.State = "running"
	}
	if s.syncStatus.Current < s.syncStatus.Total {
		s.syncStatus.Current++
	}
	if failed {
		s.syncStatus.Failed++
	}

	return s.syncStatus
}

func (s *Service) completeLibrarySync() {
	s.syncStatusMu.Lock()
	defer s.syncStatusMu.Unlock()

	if s.syncStatus.Failed > 0 {
		s.syncStatus.State = "error"
	} else {
		s.syncStatus.State = "done"
	}
	s.syncStatus.Current = s.syncStatus.Total
}

func (s *Service) failLibrarySync() {
	s.syncStatusMu.Lock()
	defer s.syncStatusMu.Unlock()

	s.syncStatus.State = "error"
}

//wails:internal
func (s *Service) FetchAppDetailsBulk(appIDs []string, language types.Language) ([]*GameBasics, error) {
	total := len(appIDs)
	s.startLibrarySync(uint32(total))

	// Emit 0% immediately to signal fetch is starting (even if no appIDs)
	s.emitFetchStatus(0, uint32(total))

	if len(appIDs) == 0 {
		// Emit 100% for "no games" case so frontend knows to load from cache
		s.completeLibrarySync()
		s.emitFetchStatus(100, 100)
		return []*GameBasics{}, nil
	}

	var results []*GameBasics
	var wg sync.WaitGroup
	var mu sync.Mutex

	s.emitFetchStatus(0, uint32(total))

	sem := make(chan struct{}, 5)

	for _, id := range appIDs {
		wg.Add(1)

		go func(id string) {

			defer wg.Done()

			sem <- struct{}{}
			defer func() { <-sem }()

			if cached, err := s.loadCachedGameData(id, language.API); err == nil {
				mu.Lock()
				results = append(results, cached)
				mu.Unlock()

				status := s.advanceLibrarySync(false)
				s.emitFetchStatus(status.Current, uint32(total))
				return
			}

			details, err := s.fetchGameDataFresh(id, language.API)
			if err != nil {
				slog.Error("Failed to fetch game data during library sync", "appID", id, "error", err)

				status := s.advanceLibrarySync(true)
				s.emitFetchStatus(status.Current, uint32(total))
				return
			}

			mu.Lock()
			results = append(results, details)
			mu.Unlock()

			status := s.advanceLibrarySync(false)
			s.emitFetchStatus(status.Current, uint32(total))
		}(id)
	}

	wg.Wait()
	s.completeLibrarySync()

	status := s.GetLibrarySyncStatus()
	if status.Failed > 0 {
		return results, fmt.Errorf("failed to fetch metadata for %d of %d games", status.Failed, status.Total)
	}

	return results, nil
}

// Used in FE
func (s *Service) LoadAllCachedGameData(order LibrarySort) (*LibraryData, error) {
	result := &LibraryData{Games: make([]*GameBasics, 0)}
	data, err := os.ReadFile(filepath.Join(backend.DataDir, "latest-unlock.json"))
	if err == nil && len(data) > 0 {
		var latest LatestUnlock
		if json.Unmarshal(data, &latest) == nil {
			result.LatestUnlock = &latest
		}
	}
	language := s.Config.GetLanguage().API

	slog.Info("Loading cached game data for FE", "language", language)
	schemaPath := filepath.Join(backend.GameCacheDir, language)
	dirs, err := os.ReadDir(schemaPath)

	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			slog.Info("Game cache directory does not exist", "language", language)
			return result, nil
		}

		slog.Error("Unable to load cached game data for FE", "error", err)
		return nil, errors.New("unable to load cached game data for FE")
	}

	if len(dirs) == 0 {
		slog.Info("Game cache directory is empty", "language", language)
		return result, nil
	}

	allAch, err := s.Ach.LoadAllCachedAch()
	if err != nil {
		slog.Warn("Couldn't load all cached current ach")
	}

	for _, dir := range dirs {
		appID := strings.TrimSuffix(dir.Name(), ".json")
		gb, err := s.loadCachedGameData(appID, language)

		if err != nil {
			slog.Error("Unable to load cached game data for FE", "appID", appID, "error", err)
			continue
		}

		s.applyAchievementProgress(gb, allAch[gb.AppID])
		result.Games = append(result.Games, gb)
	}

	if order != LibrarySortNone {
		sortLibraryGames(result.Games, order)
	}
	return result, nil
}

func sortLibraryGames(games []*GameBasics, order LibrarySort) {
	compareByTitle := func(left, right *GameBasics) int {
		if strings.EqualFold(left.Name, right.Name) {
			return cmp.Compare(left.AppID, right.AppID)
		}
		comparison := strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name))
		if order == LibrarySortNameDesc {
			return -comparison
		}
		return comparison
	}

	switch order {
	case LibrarySortLatestUnlock:
		latestUnlocksPerGame := make(map[*GameBasics]int64, len(games))
		for _, game := range games {
			var latestUnlock int64
			for _, achievement := range game.Achievement.List {
				if achievement.CurrentAch.Earned {
					latestUnlock = max(latestUnlock, achievement.CurrentAch.EarnedTime)
				}
			}
			latestUnlocksPerGame[game] = latestUnlock
		}

		slices.SortFunc(games, func(left, right *GameBasics) int {
			if comparison := cmp.Compare(latestUnlocksPerGame[right], latestUnlocksPerGame[left]); comparison != 0 {
				return comparison
			}
			return compareByTitle(left, right)
		})
	case LibrarySortCompletionDesc:
		completionPercentages := make(map[*GameBasics]float64, len(games))
		for _, game := range games {
			earned := 0
			for _, achievement := range game.Achievement.List {
				if achievement.CurrentAch.Earned {
					earned++
				}
			}
			if total := len(game.Achievement.List); total > 0 {
				completionPercentages[game] = float64(earned) * 100 / float64(total)
			}
		}

		slices.SortFunc(games, func(left, right *GameBasics) int {
			if comparison := cmp.Compare(completionPercentages[right], completionPercentages[left]); comparison != 0 {
				return comparison
			}
			return compareByTitle(left, right)
		})
	default:
		slices.SortFunc(games, compareByTitle)
	}
}

func (s *Service) applyCachedAchievementProgress(game *GameBasics) {
	if game == nil || s.Ach == nil {
		return
	}

	achData, err := s.Ach.LoadCachedAch(game.AppID)
	if err != nil {
		slog.Warn("Couldn't load cached current ach", "appID", game.AppID, "error", err)
		return
	}

	s.applyAchievementProgress(game, achData)
}

func (s *Service) applyAchievementProgress(game *GameBasics, achData *ach.AchievementData) {
	if game == nil || achData == nil {
		return
	}

	for i, a := range game.Achievement.List {
		if progress, exists := achData.Achievements[a.Name]; exists {
			a.CurrentAch = progress
			game.Achievement.List[i] = a
		}
	}
}

func (s *Service) httpClient() *http.Client {
	s.clientOnce.Do(func() {
		s.client = &http.Client{Timeout: 15 * time.Second}
	})

	return s.client
}

func (s *Service) assetDownloadLimiter() chan struct{} {
	s.assetLimiterOnce.Do(func() {
		s.assetLimiter = make(chan struct{}, 8)
	})

	return s.assetLimiter
}

func (s *Service) runAssetCacheTasks(tasks []assetCacheTask) {
	seen := make(map[string]struct{}, len(tasks))
	var wg sync.WaitGroup

	for _, task := range tasks {
		if task.URL == "" {
			continue
		}

		key := task.Kind + "|" + task.AppID + "|" + task.URL
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}

		wg.Add(1)

		go func(task assetCacheTask) {
			defer wg.Done()

			limiter := s.assetDownloadLimiter()
			limiter <- struct{}{}
			defer func() { <-limiter }()

			if err := task.CacheFn(); err != nil {
				slog.Warn("Failed to cache asset", "kind", task.Kind, "appID", task.AppID, "url", task.URL, "error", err)
			}
		}(task)
	}

	wg.Wait()
}

func (s *Service) fetchAchievementsFromOfficialAPI(appID string, language string) ([]achievement, error) {
	url := fmt.Sprintf(
		"https://api.steampowered.com/IPlayerService/GetGameAchievements/v1/?appid=%s&language=%s",
		appID, language,
	)

	resp, err := s.httpClient().Get(url)

	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("steam api returned " + resp.Status)
	}

	var schema gameAchievementsResponse
	if err := json.NewDecoder(resp.Body).Decode(&schema); err != nil {
		return nil, err
	}

	var achievements []achievement

	for _, a := range schema.Response.Achievements {
		hiddenVal := 0
		if a.Hidden {
			hiddenVal = 1
		}

		iconPath := s.localizeKeySourceAchievementIcon(appID, a.Icon, "icon")
		iconGrayPath := s.localizeKeySourceAchievementIcon(appID, a.IconGray, "iconGray")

		achievement := achievement{
			Name:        a.Apiname,
			DisplayName: a.DisplayName,
			Description: a.Description,
			Icon:        iconPath,
			IconGray:    iconGrayPath,
			Hidden:      hiddenVal,
		}
		achievement.GlobalPercentage = parseSourcePercentage(a.Percentage)
		achievement.IsRare = isRarePercentage(achievement.GlobalPercentage)
		achievements = append(achievements, achievement)
	}

	s.runAssetCacheTasks(s.achievementIconTasks(appID, achievements))
	s.localizeAchievementIcons(appID, achievements)

	return achievements, nil
}

func (s *Service) resolveAchievementIconURL(appID string, icon string) string {
	if icon == "" {
		return ""
	}
	if strings.HasPrefix(icon, "http://") || strings.HasPrefix(icon, "https://") {
		return icon
	}
	steamCDN := fmt.Sprintf("https://shared.fastly.steamstatic.com/community_assets/images/apps/%s/", appID)
	return steamCDN + strings.TrimLeft(icon, "/")
}

func (s *Service) localizeKeySourceAchievementIcon(appID string, icon string, _ string) string {
	iconURL := s.resolveAchievementIconURL(appID, icon)
	if iconURL == "" {
		return ""
	}
	return iconURL
}

func (s *Service) achievementIconTasks(appID string, achievements []achievement) []assetCacheTask {
	tasks := make([]assetCacheTask, 0, len(achievements)*2)

	for _, item := range achievements {
		if item.Icon != "" {
			iconURL := item.Icon
			tasks = append(tasks, assetCacheTask{
				Kind:  "icon",
				AppID: appID,
				URL:   iconURL,
				CacheFn: func() error {
					return s.cacheAchievementIcon(appID, iconURL)
				},
			})
		}

		if item.IconGray != "" {
			iconGrayURL := item.IconGray
			tasks = append(tasks, assetCacheTask{
				Kind:  "iconGray",
				AppID: appID,
				URL:   iconGrayURL,
				CacheFn: func() error {
					return s.cacheAchievementIcon(appID, iconGrayURL)
				},
			})
		}
	}

	return tasks
}

func (s *Service) localizeAchievementIcons(appID string, achievements []achievement) {
	for i, item := range achievements {
		if item.Icon != "" {
			if path, err := s.loadCachedAchievementIcon(appID, item.Icon); err == nil {
				item.Icon = path
			} else {
				item.Icon = ""
			}
		}

		if item.IconGray != "" {
			if path, err := s.loadCachedAchievementIcon(appID, item.IconGray); err == nil {
				item.IconGray = path
			} else {
				item.IconGray = ""
			}
		}

		achievements[i] = item
	}
}

// fetchAchievementsWithKeyLegacy is a fallback using GetSchemaForGame API
// NOTE: This API returns empty descriptions for hidden achievements
// Use only as fallback if GetGameAchievements fails
// func (s *Service) fetchAchievementsWithKeyLegacy(appID string, language string) ([]achievement, error) {
// 	apiKey, _ := s.Config.GetSteamAPIKey()
//
// 	url := fmt.Sprintf(
// 		"https://api.steampowered.com/ISteamUserStats/GetSchemaForGame/v2/?key=%s&appid=%s&l=%s",
// 		apiKey, appID, language,
// 	)
//
// 	resp, err := http.Get(url)
//
// 	if err != nil {
// 		return nil, err
// 	}
// 	defer resp.Body.Close()
//
// 	if resp.StatusCode != http.StatusOK {
// 		return nil, errors.New("steam api returned " + resp.Status)
// 	}
//
// 	var schema schemaResponse
// 	if err := json.NewDecoder(resp.Body).Decode(&schema); err != nil {
// 		return nil, nil
// 	}
//
// 	var achievements []achievement
//
// 	for _, a := range schema.Game.AvailableGameStats.Achievements {
// 		// Cache the achievement icon
// 		_ = s.cacheAchievementIcon(appID, a.Icon)
//
// 		achievement := achievement{
// 			Name:         a.Name,
// 			DisplayName:  a.DisplayName,
// 			Description:  a.Description,
// 			Icon:         a.Icon,
// 			IconGray:     a.IconGray,
// 			DefaultValue: a.DefaultValue,
// 			Hidden:       a.Hidden,
// 		}
// 		achievements = append(achievements, achievement)
// 	}
//
// 	return achievements, nil
// }

func (s *Service) fetchAchievementsFromThirdParty(appID string, language string) ([]achievement, error) {
	// 1. Fetch JSON data from SteamHunters
	shURL := fmt.Sprintf("https://steamhunters.com/api/apps/%s/achievements", appID)
	shReq, err := http.NewRequest("GET", shURL, nil)
	if err != nil {
		return nil, err
	}
	shReq.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36")

	shResp, err := s.httpClient().Do(shReq)
	if err != nil {
		return nil, err
	}
	defer shResp.Body.Close()

	if shResp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("steamhunters API returned status: %d", shResp.StatusCode)
	}

	var shItems []steamHuntersAchievement
	if err := json.NewDecoder(shResp.Body).Decode(&shItems); err != nil {
		return nil, fmt.Errorf("failed to parse steamhunters api JSON: %v", err)
	}

	// 2. Fetch HTML from Steam Community to get Icons and Hidden status
	communityURL := fmt.Sprintf("https://steamcommunity.com/stats/%s/achievements?l=%s", appID, language)
	cReq, err := http.NewRequest("GET", communityURL, nil)
	if err != nil {
		return nil, err
	}
	cReq.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36")

	cResp, err := s.httpClient().Do(cReq)
	if err != nil {
		return nil, err
	}
	defer cResp.Body.Close()

	if cResp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("steam community returned status: %d", cResp.StatusCode)
	}

	communityMap, err := parseCommunityAchievements(cResp.Body, appID)
	if err != nil {
		return nil, err
	}

	// Reject incomplete enrichment before replacing the game's cached metadata.
	for _, item := range shItems {
		if _, ok := communityMap[item.ApiName]; !ok {
			return nil, fmt.Errorf("steam community schema is missing achievement %q for app %s", item.ApiName, appID)
		}
	}

	// 3. Merge data
	achievements := s.mergeAchievements(shItems, communityMap, appID)
	s.applyCommunityIcons(appID, achievements, communityMap)
	s.runAssetCacheTasks(s.achievementIconTasks(appID, achievements))
	s.localizeAchievementIcons(appID, achievements)

	return achievements, nil
}

func (s *Service) mergeAchievements(shItems []steamHuntersAchievement, communityMap map[string]communityData, appID string) []achievement {
	var achievements []achievement
	for _, item := range shItems {
		a := achievement{
			Name:        item.ApiName,
			DisplayName: strings.TrimSpace(item.Name),
			Description: item.Description,
		}
		a.GlobalPercentage = parseSourcePercentage(item.SteamPercentage)
		a.IsRare = isRarePercentage(a.GlobalPercentage)

		if data, ok := communityMap[a.Name]; ok {
			a.Hidden = data.Hidden
		}

		achievements = append(achievements, a)
	}

	return achievements
}

func (s *Service) applyCommunityIcons(appID string, achievements []achievement, communityMap map[string]communityData) {
	for i, item := range achievements {
		if data, ok := communityMap[item.Name]; ok {
			item.Icon = s.resolveAchievementIconURL(appID, data.Icon)
			item.IconGray = s.resolveAchievementIconURL(appID, data.IconGray)
			achievements[i] = item
		}
	}
}

// fetchAchievements fetches achievements using the configured data source
// It reads the configuration to determine whether to use Steam Key or External Source
func (s *Service) fetchAchievements(appID string, language string) ([]achievement, error) {
	dataSource := s.Config.GetSteamDataSource()

	switch dataSource {
	case "key":
		// Use official Steam API (key is optional)
		return s.fetchAchievementsFromOfficialAPI(appID, language)

	case "external":
		// Use third-party external source
		return s.fetchAchievementsFromThirdParty(appID, language)
	default:
		// Unknown data source, default to external
		slog.Warn("Unknown data source, defaulting to external", "dataSource", dataSource)
		return s.fetchAchievementsFromThirdParty(appID, language)
	}
}

func (s *Service) fetchGameDataFresh(appID string, language string) (*GameBasics, error) {
	details, err := s.fetchGameDetailsFresh(appID, language)
	if err != nil {
		return nil, err
	}

	achievementsList, err := s.fetchAchievements(appID, language)
	if err != nil {
		return nil, err
	}

	details.Achievement.Total = len(achievementsList)
	details.Achievement.List = achievementsList

	if err := s.cacheGameData(appID, language, details); err != nil {
		return nil, err
	}

	s.applyCachedAchievementProgress(details)
	return details, nil
}

func (s *Service) fetchGameDetailsFresh(appID string, language string) (*GameBasics, error) {
	url := fmt.Sprintf("https://store.steampowered.com/api/appdetails?appids=%s&l=%s", appID, language)

	resp, err := s.httpClient().Get(url)

	if err != nil {
		return nil, err
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("steam api returned status: %d", resp.StatusCode)
	}

	var data map[string]gameBasicsResponse

	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}

	requestedAppID, err := strconv.Atoi(appID)
	if err != nil {
		return nil, fmt.Errorf("invalid appid %q: %w", appID, err)
	}

	var appData *gameBasicsResponse
	for _, candidate := range data {
		if candidate.Data.SteamAppID != requestedAppID {
			continue
		}
		if !candidate.Success || strings.TrimSpace(candidate.Data.Name) == "" {
			return nil, fmt.Errorf("steam appdetails returned invalid metadata for appid: %s", appID)
		}
		if appData != nil {
			return nil, fmt.Errorf("steam appdetails returned multiple entries for appid: %s", appID)
		}
		appData = &candidate
	}
	if appData == nil {
		return nil, fmt.Errorf("steam appdetails response did not contain appid: %s", appID)
	}

	portraitImageURL := s.primaryPortraitImageURL(appID)
	headerImage := ""
	portraitImage := ""

	s.runAssetCacheTasks([]assetCacheTask{
		{
			Kind:  "headerImage",
			AppID: appID,
			URL:   appData.Data.HeaderImage,
			CacheFn: func() error {
				return s.cacheGameImage(appID, appData.Data.HeaderImage, "headerImage")
			},
		},
		{
			Kind:  "portraitImage",
			AppID: appID,
			URL:   portraitImageURL,
			CacheFn: func() error {
				return s.cacheGameImage(appID, portraitImageURL, "portraitImage")
			},
		},
	})

	if headerImagePath, err := s.loadCachedGameImage(appID, "headerImage"); err == nil {
		headerImage = headerImagePath
	}

	if portraitImagePath, err := s.loadCachedGameImage(appID, "portraitImage"); err == nil {
		portraitImage = portraitImagePath
	}

	return &GameBasics{
		AppID:         appID,
		Name:          appData.Data.Name,
		HeaderImage:   s.toVirtualPath(headerImage),
		PortraitImage: s.toVirtualPath(portraitImage),
	}, nil
}

func (s *Service) getGameCachePath(appID string, language string) string {
	return filepath.Join(backend.GameCacheDir, language, appID+".json")
}

func (s *Service) getIconCachePath(appID string, filename string) string {
	return filepath.Join(backend.ACHCacheIconDir, appID, filename)
}

func (s *Service) getGameImageCachePath(appID string, imageType string) string {
	return filepath.Join(backend.ACHCacheIconDir, appID, imageType)
}

// Game cache persistence
func (s *Service) cacheGameData(appID string, language string, game *GameBasics) error {
	cachePath := s.getGameCachePath(appID, language)

	if err := os.MkdirAll(filepath.Dir(cachePath), 0755); err != nil {
		return fmt.Errorf("failed to create cache directory: %w", err)
	}

	data, err := json.MarshalIndent(game, "", "  ")

	if err != nil {
		return fmt.Errorf("failed to marshal game data: %w", err)
	}

	if err := os.WriteFile(cachePath, data, 0644); err != nil {
		return fmt.Errorf("failed to write game cache: %w", err)
	}

	return nil
}

func (s *Service) loadCachedGameData(appID string, language string) (*GameBasics, error) {
	cachePath := s.getGameCachePath(appID, language)

	data, err := os.ReadFile(cachePath)
	if err != nil {
		return nil, err
	}

	var game GameBasics
	if err := json.Unmarshal(data, &game); err != nil {
		return nil, fmt.Errorf("failed to unmarshal game data: %w", err)
	}

	if game.PortraitImage != "" {
		if localPath, err := s.loadCachedGameImage(appID, "portraitImage"); err == nil {
			game.PortraitImage = localPath
		}
	}

	if strings.HasPrefix(game.HeaderImage, "http") {
		if localPath, err := s.loadCachedGameImage(appID, "headerImage"); err == nil {
			game.HeaderImage = localPath
		}
	}

	for i, a := range game.Achievement.List {
		if strings.HasPrefix(a.Icon, "http") {
			if path, err := s.loadCachedAchievementIcon(appID, a.Icon); err == nil {
				a.Icon = path
			}
		}
		if strings.HasPrefix(a.IconGray, "http") {
			if path, err := s.loadCachedAchievementIcon(appID, a.IconGray); err == nil {
				a.IconGray = path
			}
		}
		game.Achievement.List[i] = a
	}

	game.HeaderImage = s.toVirtualPath(game.HeaderImage)
	game.PortraitImage = s.toVirtualPath(game.PortraitImage)

	for i, a := range game.Achievement.List {
		a.Icon = s.toVirtualPath(a.Icon)
		a.IconGray = s.toVirtualPath(a.IconGray)
		game.Achievement.List[i] = a
	}

	return &game, nil
}

// achievement icon caching
func (s *Service) cacheAchievementIcon(appID string, iconURL string) error {
	if iconURL == "" {
		return nil
	}

	// Extract filename from URL
	filename := filepath.Base(iconURL)

	cachePath := s.getIconCachePath(appID, filename)

	// Check if already cached
	if _, err := os.Stat(cachePath); err == nil {
		return nil // Already cached
	}

	// Ensure directory exists
	if err := os.MkdirAll(filepath.Dir(cachePath), 0755); err != nil {
		return fmt.Errorf("failed to create cache directory: %w", err)
	}

	// Download the image
	resp, err := s.httpClient().Get(iconURL)
	if err != nil {
		return fmt.Errorf("failed to download icon: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to download icon: status %d", resp.StatusCode)
	}

	// Save to cache
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read icon data: %w", err)
	}

	if err := os.WriteFile(cachePath, data, 0644); err != nil {
		return fmt.Errorf("failed to write icon cache: %w", err)
	}

	return nil
}

// Game image caching with fallback support
func (s *Service) cacheGameImage(appID string, imageURL string, imageType string) error {
	if imageURL == "" {
		return nil
	}

	// Strip query parameters from URL to get clean extension
	cleanURL := strings.Split(imageURL, "?")[0]
	ext := filepath.Ext(cleanURL)
	if ext == "" {
		ext = ".jpg" // Default to .jpg if no extension found
	}

	cachePath := s.getGameImageCachePath(appID, imageType+ext)

	// Check if already cached
	if _, err := os.Stat(cachePath); err == nil {
		return nil // Already cached
	}

	// Ensure directory exists
	if err := os.MkdirAll(filepath.Dir(cachePath), 0755); err != nil {
		return fmt.Errorf("failed to create cache directory: %w", err)
	}

	// Try to download the image
	err := s.downloadImageToCache(appID, imageURL, cachePath)
	if err != nil {
		// Check if it's a 404 and we should try fallback
		if imageType == "portraitImage" && is404Error(err) {
			slog.Warn("Primary portrait image returned 404, trying fallback", "appID", appID)
			if fallbackURL := s.fallbackPortraitURL(appID); fallbackURL != "" {
				if err := s.downloadImageToCache(appID, fallbackURL, cachePath); err != nil {
					slog.Warn("Failed to cache fallback portrait image", "appID", appID, "error", err)
					return nil // Return nil to avoid blocking; placeholder will be used
				}
				slog.Info("Successfully cached fallback portrait image", "appID", appID)
				return nil
			}
			slog.Warn("No fallback portrait URL available", "appID", appID)
		}
		return err
	}

	return nil
}

func is404Error(err error) bool {
	return err != nil && strings.Contains(err.Error(), "status 404")
}

func (s *Service) primaryPortraitImageURL(appID string) string {
	return fmt.Sprintf("https://cdn.akamai.steamstatic.com/steam/apps/%s/library_600x900.jpg", appID)
}

func (s *Service) downloadImageToCache(appID string, imageURL string, cachePath string) error {
	// Download the image
	resp, err := s.httpClient().Get(imageURL)
	if err != nil {
		return fmt.Errorf("failed to download image: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to download image: status %d", resp.StatusCode)
	}

	// Save to cache
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read image data: %w", err)
	}

	if err := os.WriteFile(cachePath, data, 0644); err != nil {
		return fmt.Errorf("failed to write image cache: %w", err)
	}

	return nil
}

func (s *Service) fallbackPortraitURL(appID string) string {
	fallbackAPIURL := fmt.Sprintf("https://steam-asset-proxy.steampoacher.workers.dev/?appid=%s", appID)

	resp, err := s.httpClient().Get(fallbackAPIURL)
	if err != nil {
		slog.Warn("Failed to call fallback API", "appID", appID, "error", err)
		return ""
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		slog.Warn("Fallback API returned non-200 status", "appID", appID, "status", resp.StatusCode)
		return ""
	}

	var response struct {
		Assets struct {
			LibraryCapsule string `json:"library_capsule"`
		} `json:"assets"`
		Response struct {
			StoreItems []struct {
				Assets struct {
					LibraryCapsule string `json:"library_capsule"`
				} `json:"assets"`
			} `json:"store_items"`
		} `json:"response"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
		slog.Warn("Failed to decode fallback API response", "appID", appID, "error", err)
		return ""
	}

	libraryCapsule := response.Assets.LibraryCapsule
	if libraryCapsule == "" && len(response.Response.StoreItems) > 0 {
		libraryCapsule = response.Response.StoreItems[0].Assets.LibraryCapsule
	}

	if libraryCapsule == "" {
		slog.Warn("Fallback API response missing library_capsule asset", "appID", appID)
		return ""
	}

	return fmt.Sprintf("https://shared.steamstatic.com/store_item_assets/steam/apps/%s/%s", appID, libraryCapsule)
}

func (s *Service) loadCachedGameImage(appID string, imageType string) (string, error) {
	cacheDir := s.getGameImageCachePath(appID, "")

	// Search for file with matching prefix and any extension
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return "", err
	}

	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), imageType) {
			return filepath.Join(cacheDir, entry.Name()), nil
		}
	}

	return "", errors.New("cached image not found")
}

// GetGlobalAchievementPercentages returns source percentages from the current-language game cache.
// It remains exposed for compatibility with existing Wails and Decky callers.
func (s *Service) GetGlobalAchievementPercentages(appID string) ([]GlobalAchievementPercentage, error) {
	appID = strings.TrimSpace(appID)
	if appID == "" || s.Config == nil {
		return nil, errors.New("cached game data is unavailable")
	}
	for _, r := range appID {
		if r < '0' || r > '9' {
			return nil, fmt.Errorf("invalid appID: %s", appID)
		}
	}

	data, err := os.ReadFile(s.getGameCachePath(appID, s.Config.GetLanguage().API))
	if err != nil {
		return nil, fmt.Errorf("failed to read cached game data: %w", err)
	}

	var game GameBasics
	if err := json.Unmarshal(data, &game); err != nil {
		return nil, fmt.Errorf("failed to decode cached game data: %w", err)
	}

	percentages := make([]GlobalAchievementPercentage, 0, len(game.Achievement.List))
	for _, item := range game.Achievement.List {
		if item.GlobalPercentage == nil {
			continue
		}
		percentages = append(percentages, GlobalAchievementPercentage{
			Name:    item.Name,
			Percent: strconv.FormatFloat(*item.GlobalPercentage, 'f', -1, 64),
			IsRare:  item.IsRare,
		})
	}
	return percentages, nil
}

func parseSourcePercentage(raw json.RawMessage) *float64 {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}

	value := strings.TrimSpace(string(raw))
	if strings.HasPrefix(value, `"`) {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil
		}
		value = strings.TrimSpace(text)
	}

	percentage, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(percentage) || math.IsInf(percentage, 0) || percentage < 0 || percentage > 100 {
		return nil
	}
	return &percentage
}

func isRarePercentage(percentage *float64) bool {
	return percentage != nil && *percentage < 10
}

func (s *Service) toVirtualPath(absPath string) string {
	if absPath == "" || !filepath.IsAbs(absPath) || strings.HasPrefix(absPath, "/api/media/") {
		return absPath
	}
	rel, err := filepath.Rel(backend.DataDir, absPath)
	if err != nil {
		return absPath
	}
	if rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." || filepath.IsAbs(rel) {
		return absPath
	}
	return "/api/media/" + filepath.ToSlash(rel)
}

func (s *Service) loadCachedAchievementIcon(appID string, iconURL string) (string, error) {
	if iconURL == "" {
		return "", errors.New("empty icon URL")
	}

	filename := filepath.Base(iconURL)
	cachePath := s.getIconCachePath(appID, filename)

	if _, err := os.Stat(cachePath); err == nil {
		return s.toVirtualPath(cachePath), nil
	}

	return "", errors.New("icon not found")
}

// Steam's embedded schema is undocumented. Validate the fields we consume so a
// page format change fails the refresh instead of caching empty icons or flags.
func parseCommunityAchievements(body io.Reader, appID string) (map[string]communityData, error) {
	doc, err := goquery.NewDocumentFromReader(body)
	if err != nil {
		return nil, fmt.Errorf("parse steam community HTML: %w", err)
	}

	embedded := doc.Find("script#valve-ssr-data")
	if embedded.Length() != 1 {
		return nil, fmt.Errorf("steam community page data not found for app %s", appID)
	}

	var page communityPageData
	if err := json.Unmarshal([]byte(embedded.Text()), &page); err != nil {
		return nil, fmt.Errorf("parse steam community page data: %w", err)
	}

	var cache communityQueryData
	if err := json.Unmarshal([]byte(page.RenderContext.QueryData), &cache); err != nil {
		return nil, fmt.Errorf("parse steam community query data: %w", err)
	}

	for _, query := range cache.Queries {
		if len(query.QueryKey) != 3 || query.QueryKey[0] != "achievements" || query.QueryKey[2] != "schema_v2" {
			continue
		}

		var schema communityAchievementSchema
		if err := json.Unmarshal(query.State.Data, &schema); err != nil {
			return nil, fmt.Errorf("parse steam community achievement schema: %w", err)
		}

		if strconv.Itoa(schema.AppID) != appID {
			continue
		}

		if schema.Groups == nil {
			return nil, fmt.Errorf("steam community achievement groups not found for app %s", appID)
		}

		items := make(map[string]communityData)
		for _, group := range schema.Groups {
			if group.Achievements == nil {
				return nil, fmt.Errorf("steam community group achievements not found for app %s", appID)
			}

			for _, item := range group.Achievements {
				if item.APIName == "" || item.Icon == "" || item.IconGray == "" || item.Hidden == nil {
					return nil, fmt.Errorf("steam community achievement %q has incomplete metadata for app %s", item.APIName, appID)
				}

				hidden := 0
				if *item.Hidden {
					hidden = 1
				}

				items[item.APIName] = communityData{Icon: item.Icon, IconGray: item.IconGray, Hidden: hidden}
			}
		}

		return items, nil
	}

	return nil, fmt.Errorf("steam community achievement schema not found for app %s", appID)
}
