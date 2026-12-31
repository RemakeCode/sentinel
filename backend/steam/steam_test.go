package steam

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sentinel/backend"
	"sentinel/backend/ach"
	"sentinel/backend/config"
	"sentinel/backend/steam/types"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadAllCachedGameData_SortPreservesAchievementProgress(t *testing.T) {
	oldGames, oldAchievements := backend.GameCacheDir, backend.ACHCacheDataDir
	oldDataDir := backend.DataDir
	tmpDir := t.TempDir()
	backend.DataDir = tmpDir
	backend.GameCacheDir = filepath.Join(tmpDir, "games")
	backend.ACHCacheDataDir = filepath.Join(tmpDir, "progress")
	t.Cleanup(func() {
		backend.GameCacheDir, backend.ACHCacheDataDir = oldGames, oldAchievements
		backend.DataDir = oldDataDir
	})
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "latest-unlock.json"), []byte(`{"appId":"2","latestUnlock":200}`), 0600))

	service := &Service{
		Config: &config.File{Language: types.Language{API: "english"}},
		Ach:    &ach.Service{},
	}
	require.NoError(t, os.MkdirAll(backend.ACHCacheDataDir, 0755))
	for _, fixture := range []struct {
		id, name, progress string
		definitions        []achievement
	}{
		{"1", "Zebra", `{"A":{"earned":true,"earned_time":100}}`, []achievement{{Name: "A"}}},
		{"2", "Alpaca", `{"A":{"earned":true,"earned_time":200}}`, []achievement{{Name: "A"}, {Name: "B"}}},
		{"3", "Aardvark", `{}`, nil},
	} {
		game := &GameBasics{AppID: fixture.id, Name: fixture.name}
		game.Achievement.List = fixture.definitions
		require.NoError(t, service.cacheGameData(fixture.id, "english", game))
		require.NoError(t, os.WriteFile(filepath.Join(backend.ACHCacheDataDir, fixture.id+".json"), []byte(fixture.progress), 0600))
	}

	for _, tc := range []struct {
		order LibrarySort
		ids   []string
	}{
		{LibrarySortNameAsc, []string{"3", "2", "1"}},
		{LibrarySortNameDesc, []string{"1", "2", "3"}},
		{LibrarySortLatestUnlock, []string{"2", "1", "3"}},
		{LibrarySortCompletionDesc, []string{"1", "2", "3"}},
	} {
		t.Run(string(tc.order), func(t *testing.T) {
			library, err := service.LoadAllCachedGameData(tc.order)
			require.NoError(t, err)
			assert.Equal(t, &LatestUnlock{AppID: "2", LatestUnlock: 200}, library.LatestUnlock)
			require.Len(t, library.Games, len(tc.ids))
			for i, game := range library.Games {
				assert.Equal(t, tc.ids[i], game.AppID)
				if game.AppID == "2" {
					require.Len(t, game.Achievement.List, 2)
					assert.True(t, bool(game.Achievement.List[0].CurrentAch.Earned))
					assert.EqualValues(t, 200, game.Achievement.List[0].CurrentAch.EarnedTime)
				}
			}
		})
	}
}

func TestParseCommunityAchievements(t *testing.T) {
	svc := &Service{}
	appID := "12345"

	schemaData := json.RawMessage(`{
		"appid": 12345,
		"groups": [{"achievements": [
			{"internal_key": 1, "api_name": "ACH_1", "name": "INTENSE PRECISION ", "description": "Desc 1", "hidden": false, "icon_achieved": "icon1.jpg", "icon_unachieved": "icon1-gray.jpg"},
			{"internal_key": 2, "api_name": "ACH_2", "name": "Paranatural Agility ", "description": "Desc 2", "hidden": true, "icon_achieved": "http://example.com/icon2.png", "icon_unachieved": "icon2-gray.png"},
			{"internal_key": 3, "api_name": "ACH_3", "name": "No Percentage", "description": "Desc 3", "hidden": false, "icon_achieved": "icon3.jpg", "icon_unachieved": "icon3-gray.jpg"}
		]}]
	}`)
	percentageData := json.RawMessage(`{"percentages":{"1":9.99,"2":"10"}}`)
	queryData, err := json.Marshal(map[string]any{
		"queries": []map[string]any{
			{"queryKey": []any{"achievements", 12345, "schema_v2"}, "state": map[string]any{"data": schemaData}},
			{"queryKey": []any{"achievements", 12345, "globalpercentages"}, "state": map[string]any{"data": percentageData}},
			{"queryKey": []any{"achievements", 67890, "globalpercentages"}, "state": map[string]any{"data": json.RawMessage(`{"percentages":{"1":90,"3":1}}`)}},
		},
	})
	require.NoError(t, err)
	pageData, err := json.Marshal(map[string]any{
		"renderContext": map[string]any{"queryData": string(queryData)},
	})
	require.NoError(t, err)
	body := strings.NewReader(`<html><body><script id="valve-ssr-data" type="application/json">` + string(pageData) + `</script></body></html>`)

	achievements, err := svc.parseCommunityAchievements(body, appID)
	require.NoError(t, err)
	require.Len(t, achievements, 3)

	assert.Equal(t, "ACH_1", achievements[0].Name)
	assert.Equal(t, "INTENSE PRECISION", achievements[0].DisplayName)
	assert.Equal(t, "Desc 1", achievements[0].Description)
	require.NotNil(t, achievements[0].GlobalPercentage)
	assert.Equal(t, 9.99, *achievements[0].GlobalPercentage)
	assert.True(t, achievements[0].IsRare)
	assert.Equal(t, "https://shared.fastly.steamstatic.com/community_assets/images/apps/12345/icon1.jpg", achievements[0].Icon)
	assert.Equal(t, "https://shared.fastly.steamstatic.com/community_assets/images/apps/12345/icon1-gray.jpg", achievements[0].IconGray)
	assert.Equal(t, 0, achievements[0].Hidden)

	assert.Equal(t, "ACH_2", achievements[1].Name)
	assert.Equal(t, "Paranatural Agility", achievements[1].DisplayName)
	assert.Equal(t, "Desc 2", achievements[1].Description)
	require.NotNil(t, achievements[1].GlobalPercentage)
	assert.Equal(t, 10.0, *achievements[1].GlobalPercentage)
	assert.False(t, achievements[1].IsRare)
	assert.Equal(t, "http://example.com/icon2.png", achievements[1].Icon)
	assert.Equal(t, 1, achievements[1].Hidden)

	assert.Equal(t, "ACH_3", achievements[2].Name)
	assert.Nil(t, achievements[2].GlobalPercentage)
	assert.False(t, achievements[2].IsRare)
}

func TestParseCommunityAchievementsRejectsIncompleteMetadata(t *testing.T) {
	queryData := `{"queries":[{"queryKey":["achievements",12345,"schema_v2"],"state":{"data":{"appid":12345,"groups":[{"achievements":[{"internal_key":1,"api_name":"ACH_1","name":"Name","description":"Desc","hidden":false,"icon_achieved":"icon.jpg"}]}]}}}]}`
	pageData, err := json.Marshal(map[string]any{
		"renderContext": map[string]any{"queryData": queryData},
	})
	require.NoError(t, err)
	body := strings.NewReader(`<html><body><script id="valve-ssr-data" type="application/json">` + string(pageData) + `</script></body></html>`)

	_, err = (&Service{}).parseCommunityAchievements(body, "12345")
	assert.Error(t, err)
}

func TestCachePersistence(t *testing.T) {
	tmpDir := t.TempDir()
	originalGameCacheDir := backend.GameCacheDir
	backend.GameCacheDir = filepath.Join(tmpDir, "games")
	t.Cleanup(func() { backend.GameCacheDir = originalGameCacheDir })

	svc := &Service{}
	appID := "12345"
	lang := "english"
	game := &GameBasics{
		AppID: appID,
		Name:  "Test Game",
	}

	// Test caching
	err := svc.cacheGameData(appID, lang, game)
	assert.NoError(t, err)

	// Test loading
	loaded, err := svc.loadCachedGameData(appID, lang)
	assert.NoError(t, err)
	assert.Equal(t, "Test Game", loaded.Name)
	assert.Equal(t, appID, loaded.AppID)
}

func TestLoadAllCachedGameData_MissingCacheDirectoryReturnsEmptySlice(t *testing.T) {
	tmpDir := t.TempDir()
	originalGameCacheDir := backend.GameCacheDir
	backend.GameCacheDir = filepath.Join(tmpDir, "games")
	t.Cleanup(func() {
		backend.GameCacheDir = originalGameCacheDir
	})

	svc := &Service{Config: &config.File{Language: types.Language{API: "english"}}}

	library, err := svc.LoadAllCachedGameData(LibrarySortNone)

	require.NoError(t, err)
	assert.NotNil(t, library.Games)
	assert.Empty(t, library.Games)
}

func TestLoadAllCachedGameData_EmptyCacheDirectoryReturnsEmptySlice(t *testing.T) {
	tmpDir := t.TempDir()
	originalGameCacheDir := backend.GameCacheDir
	backend.GameCacheDir = filepath.Join(tmpDir, "games")
	t.Cleanup(func() {
		backend.GameCacheDir = originalGameCacheDir
	})

	lang := types.Language{API: "english"}
	assert.NoError(t, os.MkdirAll(filepath.Join(backend.GameCacheDir, lang.API), 0755))

	svc := &Service{Config: &config.File{Language: lang}}

	library, err := svc.LoadAllCachedGameData(LibrarySortNone)

	require.NoError(t, err)
	assert.NotNil(t, library.Games)
	assert.Empty(t, library.Games)
}

func TestFetchAppDetailsBulk_Cached(t *testing.T) {
	tmpDir := t.TempDir()
	originalGameCacheDir := backend.GameCacheDir
	backend.GameCacheDir = filepath.Join(tmpDir, "games")
	t.Cleanup(func() { backend.GameCacheDir = originalGameCacheDir })

	appID := "12345"
	lang := types.Language{API: "english"}
	svc := &Service{Config: &config.File{Language: lang}}
	gameData := `{"AppID": "12345", "Name": "Test Game"}`

	cachePath := filepath.Join(backend.GameCacheDir, lang.API)
	os.MkdirAll(cachePath, 0755)
	os.WriteFile(filepath.Join(cachePath, appID+".json"), []byte(gameData), 0644)

	results, err := svc.FetchAppDetailsBulk([]string{appID}, lang)

	assert.NoError(t, err)
	assert.Len(t, results, 1)
	assert.Equal(t, "Test Game", results[0].Name)
	assert.Equal(t, LibrarySyncStatus{State: "done", Current: 1, Total: 1}, svc.GetLibrarySyncStatus())
}

func TestLibrarySyncStatus_DefaultsToIdle(t *testing.T) {
	svc := &Service{}

	assert.Equal(t, LibrarySyncStatus{State: "idle", Current: 0, Total: 0}, svc.GetLibrarySyncStatus())
}

func TestLibrarySyncStatus_ProgressAndCompletion(t *testing.T) {
	svc := &Service{}

	svc.startLibrarySync(2)
	assert.Equal(t, LibrarySyncStatus{State: "running", Current: 0, Total: 2}, svc.GetLibrarySyncStatus())

	status := svc.advanceLibrarySync(false)
	assert.Equal(t, LibrarySyncStatus{State: "running", Current: 1, Total: 2}, status)
	assert.Equal(t, LibrarySyncStatus{State: "running", Current: 1, Total: 2}, svc.GetLibrarySyncStatus())

	svc.completeLibrarySync()
	assert.Equal(t, LibrarySyncStatus{State: "done", Current: 2, Total: 2}, svc.GetLibrarySyncStatus())
}

func TestLibrarySyncStatus_Error(t *testing.T) {
	svc := &Service{}

	svc.startLibrarySync(3)
	svc.advanceLibrarySync(false)
	svc.failLibrarySync()

	assert.Equal(t, LibrarySyncStatus{State: "error", Current: 1, Total: 3}, svc.GetLibrarySyncStatus())
}

func TestParseSourcePercentage(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		want       float64
		wantValid  bool
		wantIsRare bool
	}{
		{name: "valid zero", input: `0`, want: 0, wantValid: true, wantIsRare: true},
		{name: "quoted value", input: `"9.99"`, want: 9.99, wantValid: true, wantIsRare: true},
		{name: "threshold", input: `10`, want: 10, wantValid: true},
		{name: "upper bound", input: `100`, want: 100, wantValid: true},
		{name: "missing"},
		{name: "null", input: `null`},
		{name: "invalid", input: `"invalid"`},
		{name: "below range", input: `-0.1`},
		{name: "above range", input: `100.1`},
		{name: "non-finite", input: `"Inf"`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var raw json.RawMessage
			if tt.input != "" {
				raw = json.RawMessage(tt.input)
			}
			percentage := parseSourcePercentage(raw)
			if !tt.wantValid {
				assert.Nil(t, percentage)
				assert.False(t, isRarePercentage(percentage))
				return
			}
			require.NotNil(t, percentage)
			assert.Equal(t, tt.want, *percentage)
			assert.Equal(t, tt.wantIsRare, isRarePercentage(percentage))
		})
	}
}

func TestGetGlobalAchievementPercentagesReadsSavedCache(t *testing.T) {
	originalCacheDir := backend.GameCacheDir
	backend.GameCacheDir = t.TempDir()
	t.Cleanup(func() { backend.GameCacheDir = originalCacheDir })

	zero := 0.0
	rare := 9.99
	normal := 10.0
	svc := &Service{Config: &config.File{Language: types.Language{API: "english"}}}
	game := &GameBasics{
		AppID: "12345",
		Achievement: struct {
			Total int
			List  []achievement
		}{
			List: []achievement{
				{Name: "ZERO", GlobalPercentage: &zero, IsRare: true},
				{Name: "RARE", GlobalPercentage: &rare, IsRare: true},
				{Name: "NORMAL", GlobalPercentage: &normal},
				{Name: "MISSING"},
			},
		},
	}
	require.NoError(t, svc.cacheGameData(game.AppID, "english", game))

	percentages, err := svc.GetGlobalAchievementPercentages(game.AppID)
	require.NoError(t, err)
	require.Len(t, percentages, 3)
	assert.Equal(t, GlobalAchievementPercentage{Name: "ZERO", Percent: "0", IsRare: true}, percentages[0])
	assert.Equal(t, GlobalAchievementPercentage{Name: "RARE", Percent: "9.99", IsRare: true}, percentages[1])
	assert.Equal(t, GlobalAchievementPercentage{Name: "NORMAL", Percent: "10", IsRare: false}, percentages[2])

	legacyPath := svc.getGameCachePath("67890", "english")
	require.NoError(t, os.MkdirAll(filepath.Dir(legacyPath), 0755))
	require.NoError(t, os.WriteFile(legacyPath, []byte(`{"AppID":"67890","Achievement":{"List":[{"Name":"LEGACY"}]}}`), 0644))
	legacy, err := svc.GetGlobalAchievementPercentages("67890")
	require.NoError(t, err)
	assert.Empty(t, legacy)
}

func TestLoadCachedGameData_NormalizesLocalMediaPathsInMemoryOnly(t *testing.T) {
	tmpDir := t.TempDir()
	originalDataDir := backend.DataDir
	originalGameCacheDir := backend.GameCacheDir
	originalIconDir := backend.ACHCacheIconDir
	backend.DataDir = tmpDir
	backend.GameCacheDir = filepath.Join(tmpDir, "games")
	backend.ACHCacheIconDir = filepath.Join(tmpDir, "icon")
	t.Cleanup(func() {
		backend.DataDir = originalDataDir
		backend.GameCacheDir = originalGameCacheDir
		backend.ACHCacheIconDir = originalIconDir
	})

	svc := &Service{}
	appID := "12345"
	lang := "english"
	headerPath := filepath.Join(tmpDir, "icon", appID, "headerImage.jpg")
	portraitPath := filepath.Join(tmpDir, "icon", appID, "portraitImage.jpg")
	externalPath := filepath.Join(string(filepath.Separator), "outside", "icon.png")
	game := &GameBasics{
		AppID:         appID,
		Name:          "Test Game",
		HeaderImage:   headerPath,
		PortraitImage: portraitPath,
		Achievement: struct {
			Total int
			List  []achievement
		}{
			List: []achievement{
				{Icon: filepath.Join(tmpDir, "icon", appID, "icon.png"), IconGray: externalPath},
			},
		},
	}

	assert.NoError(t, svc.cacheGameData(appID, lang, game))
	cachePath := svc.getGameCachePath(appID, lang)
	before, err := os.ReadFile(cachePath)
	assert.NoError(t, err)

	loaded, err := svc.loadCachedGameData(appID, lang)

	assert.NoError(t, err)
	assert.Equal(t, "/api/media/icon/12345/headerImage.jpg", loaded.HeaderImage)
	assert.Equal(t, "/api/media/icon/12345/portraitImage.jpg", loaded.PortraitImage)
	assert.Equal(t, "/api/media/icon/12345/icon.png", loaded.Achievement.List[0].Icon)
	assert.Equal(t, externalPath, loaded.Achievement.List[0].IconGray)
	after, err := os.ReadFile(cachePath)
	assert.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}
