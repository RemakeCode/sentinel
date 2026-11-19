package watcher

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"sentinel/backend"
	"sentinel/backend/ach"
	"sentinel/backend/config"
	"sentinel/backend/steam"
	steamtypes "sentinel/backend/steam/types"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ─── Mocks ──────────────────────────────────────────────────────────────────

type mockConfig struct {
	paths []string
}

func (m *mockConfig) GetEmulatorPaths() ([]string, error) { return m.paths, nil }
func (m *mockConfig) GetLanguage() steamtypes.Language    { return steamtypes.Language{API: "english"} }
func (m *mockConfig) CheckShouldNotify(path string) bool  { return true }

type mockSteam struct {
	calledWithAppIDs []string
	done             chan struct{} // Signal for async completion
}

func (m *mockSteam) FetchAppDetailsBulk(appIDs []string, language steamtypes.Language) ([]*steam.GameBasics, error) {
	m.calledWithAppIDs = append(m.calledWithAppIDs, appIDs...)
	if m.done != nil {
		close(m.done)
	}
	return nil, nil
}

type mockNotifier struct {
	calls        int
	lastID       string
	isProgress   bool
	shouldNotify bool
	achievements map[string]ach.Achievement
	notified     chan struct{}
}

func (m *mockNotifier) SendNotification(appId string, achievements map[string]ach.Achievement, isProgress bool, shouldNotify bool) error {
	m.calls++
	m.lastID = appId
	m.isProgress = isProgress
	m.shouldNotify = shouldNotify
	m.achievements = achievements
	if m.notified != nil {
		select {
		case m.notified <- struct{}{}:
		default:
		}
	}
	return nil
}

type mockAchManager struct {
	parseResult *ach.AchievementData
	cacheResult *ach.AchievementData
	saveCalls   int
	savedAppIDs []string
}

func (m *mockAchManager) SaveAch(path, appID string) error {
	m.saveCalls++
	m.savedAppIDs = append(m.savedAppIDs, appID)
	return nil
}
func (m *mockAchManager) ParseAch(path string) (*ach.AchievementData, error) {
	if m.parseResult != nil {
		return m.parseResult, nil
	}
	return &ach.AchievementData{Achievements: map[string]ach.Achievement{}}, nil
}
func (m *mockAchManager) LoadCachedAch(appId string) (*ach.AchievementData, error) {
	// Return the cacheResult as-is (nil means no cached data exists)
	return m.cacheResult, nil
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

func createTestWatcher(t *testing.T) *fsnotify.Watcher {
	watcher, err := fsnotify.NewWatcher()
	require.NoError(t, err)
	t.Cleanup(func() {
		watcher.Close()
	})
	return watcher
}

func writeAchievementJSON(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "achievements.json"), []byte(`{}`), 0644))
}

func writeAchievementINI(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "achievements.ini"), []byte("[ACH1]\nAchieved=1\n"), 0644))
}

// ─── scan tests ──────────────────────────────────────────────────────────────

func TestScan_NumericDirectories(t *testing.T) {
	tempDir := t.TempDir()

	// Create test directories
	require.NoError(t, os.MkdirAll(filepath.Join(tempDir, "12345"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(tempDir, "67890"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(tempDir, "notanumber"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(tempDir, "12abc"), 0755))

	service := &Service{}
	result := service.scan([]string{tempDir})

	assert.Len(t, result.AppIDs, 2)
	assert.Contains(t, result.AppIDs, "12345")
	assert.Contains(t, result.AppIDs, "67890")
	assert.Len(t, result.AppIDPaths, 2)
}

func TestScan_EmptyPath(t *testing.T) {
	service := &Service{}
	result := service.scan([]string{"/nonexistent/path"})

	assert.Empty(t, result.AppIDs)
	assert.Empty(t, result.AppIDPaths)
}

func TestScan_MultiplePaths(t *testing.T) {
	tempDir1 := t.TempDir()
	tempDir2 := t.TempDir()

	require.NoError(t, os.MkdirAll(filepath.Join(tempDir1, "11111"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(tempDir2, "22222"), 0755))

	service := &Service{}
	result := service.scan([]string{tempDir1, tempDir2})

	assert.Len(t, result.AppIDs, 2)
	assert.Contains(t, result.AppIDs, "11111")
	assert.Contains(t, result.AppIDs, "22222")
}

// ─── numericRegex tests ───────────────────────────────────────────────────────

func TestNumericRegex(t *testing.T) {
	tests := []struct {
		input    string
		expected bool
	}{
		{"12345", true},
		{"0", true},
		{"99999999", true},
		{"abc", false},
		{"12abc", false},
		{"abc123", false},
		{"12.34", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			matched := numericRegex.MatchString(tt.input)
			assert.Equal(t, tt.expected, matched)
		})
	}
}

func TestUplaySteamMapping_ContainsNumericStringPairs(t *testing.T) {
	require.NotEmpty(t, uplaySteamMapping)
	for uplayID, steamAppID := range uplaySteamMapping {
		_, err := strconv.ParseUint(uplayID, 10, 64)
		require.NoError(t, err, "invalid Uplay ID %q", uplayID)
		_, err = strconv.ParseUint(steamAppID, 10, 64)
		require.NoError(t, err, "invalid Steam AppID %q", steamAppID)
		require.NotEmpty(t, uplayID)
		require.NotEmpty(t, steamAppID)
	}
}

func TestResolveAppID(t *testing.T) {
	service := &Service{}

	appID, ok := service.resolveAppID(config.EmulatorSource{ID: "uplay-r2"}, "273")
	require.True(t, ok)
	assert.Equal(t, "242050", appID)

	appID, ok = service.resolveAppID(config.EmulatorSource{ID: "uplay-r2"}, "999999999")
	assert.False(t, ok)
	assert.Empty(t, appID)

	appID, ok = service.resolveAppID(config.EmulatorSource{ID: "gse"}, "999999999")
	require.True(t, ok)
	assert.Equal(t, "999999999", appID)
}

// ─── watchPath tests ──────────────────────────────────────────────────────────

func TestWatchPath_NonexistentPath(t *testing.T) {
	service := &Service{}
	err := service.watchPath("/nonexistent/path")
	assert.Error(t, err)
}

func TestWatchPath_FileInsteadOfDirectory(t *testing.T) {
	tempDir := t.TempDir()
	testFile := filepath.Join(tempDir, "testfile.txt")
	require.NoError(t, os.WriteFile(testFile, []byte("test"), 0644))

	service := &Service{}
	err := service.watchPath(testFile)
	assert.Error(t, err)
}

func TestWatchPath_ValidDirectory(t *testing.T) {
	tempDir := t.TempDir()

	service := &Service{}
	service.watcher = createTestWatcher(t)

	err := service.watchPath(tempDir)
	assert.NoError(t, err)
}

// ─── Stop tests ───────────────────────────────────────────────────────────────

func TestStop_NilWatcher(t *testing.T) {
	// Should not panic when stopping with nil watcher
	service := &Service{}
	service.Stop()
}

func TestStop_AlreadyStopped(t *testing.T) {
	service := &Service{}
	service.watcher = createTestWatcher(t)
	service.done = make(chan struct{})

	require.NotPanics(t, func() {
		service.Stop()
		service.Stop()
	})
}

func TestStop_WithActiveWatcher(t *testing.T) {
	service := &Service{}
	service.watcher = createTestWatcher(t)
	service.done = make(chan struct{})
	service.retryTimer = time.NewTimer(time.Hour)

	service.Stop()

	assert.NotNil(t, service.watcher)
}

// ─── Start tests ──────────────────────────────────────────────────────────────

func TestStart_NoEmulatorPaths(t *testing.T) {
	service := &Service{
		Config: &config.File{Prefixes: []config.Prefix{}},
		Steam:  &mockSteam{},
		Ach:    &mockAchManager{},
	}

	err := service.Start()

	assert.NoError(t, err)
	// Watcher is created but with no paths to watch
	assert.NotNil(t, service.watcher)

	// Clean up
	service.Stop()
}

func TestStart_WithEmulatorPaths(t *testing.T) {
	tempDir := t.TempDir()
	emuPath := filepath.Join("AppData", "Roaming", "GSE Saves")
	appIDDir := filepath.Join(tempDir, "drive_c", "users", "steamuser", emuPath, "99999")
	require.NoError(t, os.MkdirAll(appIDDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(appIDDir, "achievements.json"), []byte(`{}`), 0644))

	steamMock := &mockSteam{done: make(chan struct{})}
	service := &Service{
		Config: &config.File{
			Prefixes:  []config.Prefix{{Path: tempDir}},
			Emulators: []config.Emulator{{ID: "gse"}},
		},
		Steam: steamMock,
		Ach:   &mockAchManager{},
	}

	err := service.Start()
	require.NoError(t, err)

	assert.NotNil(t, service.watcher)
	// Wait for async triggerMetadataFetch to complete via channel
	<-steamMock.done
	assert.Contains(t, steamMock.calledWithAppIDs, "99999")

	service.Stop()
}

// ─── retryFailedPaths tests ───────────────────────────────────────────────────

func TestRetryFailedPaths(t *testing.T) {
	tempDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(tempDir, "99999"), 0755))

	service := &Service{
		failedPaths: []string{filepath.Join(tempDir, "99999")},
		done:        make(chan struct{}),
	}
	service.watcher = createTestWatcher(t)

	service.retryFailedPaths()

	assert.Empty(t, service.failedPaths)
}

func TestRetryTimer_Creation(t *testing.T) {
	service := &Service{}
	service.done = make(chan struct{})

	// Verify timer can be created
	service.startRetryTimer()
	assert.NotNil(t, service.retryTimer)

	// Cleanup
	service.Stop()
}

// ─── triggerMetadataFetch tests ───────────────────────────────────────────────

func TestTriggerMetadataFetch_CallsSteam(t *testing.T) {
	steamMock := &mockSteam{done: make(chan struct{})}
	service := &Service{
		Config: &config.File{},
		Steam:  steamMock,
	}

	service.triggerMetadataFetch([]string{"111", "222"}, false)

	// Wait for async goroutine to complete via channel
	<-steamMock.done

	assert.Contains(t, steamMock.calledWithAppIDs, "111")
	assert.Contains(t, steamMock.calledWithAppIDs, "222")
}

func TestTriggerMetadataFetch_Empty_DoesNotCallSteam(t *testing.T) {
	steamMock := &mockSteam{}
	service := &Service{
		Config: &config.File{},
		Steam:  steamMock,
	}

	service.triggerMetadataFetch([]string{}, false)

	assert.Empty(t, steamMock.calledWithAppIDs)
}

func TestComputeFullPath_WithDriveC(t *testing.T) {
	tempDir := t.TempDir()

	// Create Wine-style prefix structure
	driveC := filepath.Join(tempDir, "drive_c")
	require.NoError(t, os.MkdirAll(filepath.Join(driveC, "users", "steamuser"), 0755))

	service := &Service{
		Config: &config.File{
			Emulators: []config.Emulator{
				{ID: "gse"},
			},
		},
	}

	paths, err := service.computeFullPath(tempDir)
	require.NoError(t, err)
	assert.Len(t, paths, 1)
	assert.Equal(t, filepath.Join(driveC, "users", "steamuser", "AppData/Roaming/GSE Saves"), paths[0])
}

func TestComputeFullPath_NoDriveC(t *testing.T) {
	tempDir := t.TempDir()

	service := &Service{
		Config: &config.File{
			Emulators: []config.Emulator{
				{ID: "gse"},
			},
		},
	}

	_, err := service.computeFullPath(tempDir)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "could not find drive_c")
}

// ─── validateAppID tests ──────────────────────────────────────────────────────

func TestValidateAppID(t *testing.T) {
	tests := []struct {
		input    string
		expected bool
	}{
		{"0", true},
		{"1493710", true},
		{"1665460", true},
		{"2147483647", true},
		{"2147483648", false},
		{"3117852746", false},
		{"3237746183", false},
		{"3989101494", false},
		{"18446744073709551616", false},
		{"abc", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			assert.Equal(t, tt.expected, validateAppID(tt.input))
		})
	}
}

// ─── scanAndWatchPrefix tests ──────────────────────────────────────────────────

func TestScanAndWatchPrefix_Compatdata_FiltersShortcuts(t *testing.T) {
	tempDir := t.TempDir()
	prefixDir := filepath.Join(tempDir, "compatdata")

	emuPath := filepath.Join("AppData", "Roaming", "GSE Saves")
	storeGameDir := filepath.Join(prefixDir, "drive_c", "users", "steamuser", emuPath, "1493710")
	shortcutDir := filepath.Join(prefixDir, "drive_c", "users", "steamuser", emuPath, "3237746183")
	require.NoError(t, os.MkdirAll(storeGameDir, 0755))
	require.NoError(t, os.MkdirAll(shortcutDir, 0755))
	writeAchievementJSON(t, storeGameDir)
	writeAchievementJSON(t, shortcutDir)

	achMock := &mockAchManager{}
	service := &Service{
		Ach:   achMock,
		Steam: &mockSteam{},
		Config: &config.File{
			Emulators: []config.Emulator{{ID: "gse"}},
		},
	}
	service.watcher = createTestWatcher(t)

	service.scanAndWatchPrefix(prefixDir)

	assert.Contains(t, service.watcher.WatchList(), storeGameDir)
	assert.NotContains(t, service.watcher.WatchList(), shortcutDir)
	assert.Equal(t, 1, achMock.saveCalls)
}

func TestScanAndWatchPrefix_Compatdata_DoesNotWalkEntireTree(t *testing.T) {
	tempDir := t.TempDir()
	prefixDir := filepath.Join(tempDir, "compatdata")

	emuPath := filepath.Join("AppData", "Roaming", "GSE Saves")
	gameDir := filepath.Join(prefixDir, "drive_c", "users", "steamuser", emuPath, "1493710")
	require.NoError(t, os.MkdirAll(gameDir, 0755))
	writeAchievementJSON(t, gameDir)

	// Create numeric system dirs that should NOT be found by scan
	systemDir := filepath.Join(prefixDir, "drive_c", "windows", "system32", "spool", "drivers", "w32x86", "3")
	require.NoError(t, os.MkdirAll(systemDir, 0755))
	writeAchievementJSON(t, systemDir)

	achMock := &mockAchManager{}
	service := &Service{
		Ach:   achMock,
		Steam: &mockSteam{},
		Config: &config.File{
			Emulators: []config.Emulator{{ID: "gse"}},
		},
	}
	service.watcher = createTestWatcher(t)

	service.scanAndWatchPrefix(prefixDir)

	assert.Contains(t, service.watcher.WatchList(), gameDir)
	assert.NotContains(t, service.watcher.WatchList(), systemDir)
	assert.Equal(t, 1, achMock.saveCalls)
}

func TestScanAndWatchPrefix_NonCompatdata_FiltersShortcuts(t *testing.T) {
	tempDir := t.TempDir()
	prefixDir := filepath.Join(tempDir, "customprefix")

	emuPath := filepath.Join("AppData", "Roaming", "GSE Saves")
	gameDir := filepath.Join(prefixDir, "drive_c", "users", "steamuser", emuPath, "99999")
	require.NoError(t, os.MkdirAll(gameDir, 0755))
	writeAchievementJSON(t, gameDir)

	// Shortcut IDs are filtered for all prefixes.
	shortcutDir := filepath.Join(prefixDir, "drive_c", "users", "steamuser", emuPath, "3989101494")
	require.NoError(t, os.MkdirAll(shortcutDir, 0755))
	writeAchievementJSON(t, shortcutDir)

	achMock := &mockAchManager{}
	service := &Service{
		Ach:   achMock,
		Steam: &mockSteam{},
		Config: &config.File{
			Emulators: []config.Emulator{{ID: "gse"}},
		},
	}
	service.watcher = createTestWatcher(t)

	service.scanAndWatchPrefix(prefixDir)

	assert.Contains(t, service.watcher.WatchList(), gameDir)
	assert.NotContains(t, service.watcher.WatchList(), shortcutDir)
	assert.Equal(t, 1, achMock.saveCalls)
}

func TestComputeSourceRoots_SkipsDriveCAndFindsSiblingPrefixes(t *testing.T) {
	for _, layout := range []string{"heroic", "steam"} {
		t.Run(layout, func(t *testing.T) {
			root := t.TempDir()
			var expected []string
			for _, game := range []string{"100", "200"} {
				prefix := filepath.Join(root, game)
				if layout == "steam" {
					prefix = filepath.Join(prefix, "pfx")
				}

				driveC := filepath.Join(prefix, "drive_c")
				require.NoError(t, os.MkdirAll(filepath.Join(driveC, "nested", "drive_c"), 0755))
				expected = append(expected, filepath.Join(driveC, backend.EmuDir))
			}

			service := &Service{Config: &config.File{
				Emulators: []config.Emulator{{ID: "gse"}},
			}}
			sources, err := service.computeSourceRoots(root)
			require.NoError(t, err)

			var actual []string
			for _, source := range sources {
				actual = append(actual, source.Path)
				assert.Equal(t, "gse", source.Source.ID)
			}
			assert.ElementsMatch(t, expected, actual)
		})
	}
}

func TestScanAndWatchPrefix_PrefixNoLongerExists(t *testing.T) {
	achMock := &mockAchManager{}
	service := &Service{
		Ach:   achMock,
		Steam: &mockSteam{},
	}
	service.watcher = createTestWatcher(t)

	service.scanAndWatchPrefix("/nonexistent/path")

	assert.Empty(t, service.watcher.WatchList())
	assert.Equal(t, 0, achMock.saveCalls)
}

func TestScanAndWatchPrefix_NoDriveC(t *testing.T) {
	tempDir := t.TempDir()

	achMock := &mockAchManager{}
	service := &Service{
		Ach:    achMock,
		Steam:  &mockSteam{},
		Config: &config.File{},
	}
	service.watcher = createTestWatcher(t)

	service.scanAndWatchPrefix(tempDir)

	assert.Empty(t, service.watcher.WatchList())
	assert.Equal(t, 0, achMock.saveCalls)
}

// ─── Start shortcut filtering test ────────────────────────────────────────────

func TestStart_CompatdataPrefix_FiltersShortcuts(t *testing.T) {
	tempDir := t.TempDir()
	prefixDir := filepath.Join(tempDir, "compatdata")

	emuPath := filepath.Join("AppData", "Roaming", "GSE Saves")
	storeDir := filepath.Join(prefixDir, "drive_c", "users", "steamuser", emuPath, "1493710")
	shortcutDir := filepath.Join(prefixDir, "drive_c", "users", "steamuser", emuPath, "3989101494")
	require.NoError(t, os.MkdirAll(storeDir, 0755))
	require.NoError(t, os.MkdirAll(shortcutDir, 0755))
	writeAchievementJSON(t, storeDir)
	writeAchievementJSON(t, shortcutDir)

	steamMock := &mockSteam{done: make(chan struct{})}
	achMock := &mockAchManager{}
	service := &Service{
		Config: &config.File{
			Prefixes:  []config.Prefix{{Path: prefixDir}},
			Emulators: []config.Emulator{{ID: "gse"}},
		},
		Steam: steamMock,
		Ach:   achMock,
	}

	require.NoError(t, service.Start())
	<-steamMock.done

	assert.Contains(t, steamMock.calledWithAppIDs, "1493710")
	assert.NotContains(t, steamMock.calledWithAppIDs, "3989101494")
	assert.Len(t, steamMock.calledWithAppIDs, 1)

	service.Stop()
}

func TestStart_NonCompatdataPrefix_FiltersShortcuts(t *testing.T) {
	tempDir := t.TempDir()
	prefixDir := filepath.Join(tempDir, "customprefix")

	emuPath := filepath.Join("AppData", "Roaming", "GSE Saves")
	storeDir := filepath.Join(prefixDir, "drive_c", "users", "steamuser", emuPath, "1493710")
	shortcutDir := filepath.Join(prefixDir, "drive_c", "users", "steamuser", emuPath, "3989101494")
	require.NoError(t, os.MkdirAll(storeDir, 0755))
	require.NoError(t, os.MkdirAll(shortcutDir, 0755))
	writeAchievementJSON(t, storeDir)
	writeAchievementJSON(t, shortcutDir)

	steamMock := &mockSteam{done: make(chan struct{})}
	achMock := &mockAchManager{}
	service := &Service{
		Config: &config.File{
			Prefixes:  []config.Prefix{{Path: prefixDir}},
			Emulators: []config.Emulator{{ID: "gse"}},
		},
		Steam: steamMock,
		Ach:   achMock,
	}

	require.NoError(t, service.Start())
	<-steamMock.done

	assert.Contains(t, steamMock.calledWithAppIDs, "1493710")
	assert.NotContains(t, steamMock.calledWithAppIDs, "3989101494")
	assert.Len(t, steamMock.calledWithAppIDs, 1)
	assert.Contains(t, service.watcher.WatchList(), storeDir)
	assert.NotContains(t, service.watcher.WatchList(), shortcutDir)
	assert.Equal(t, 1, achMock.saveCalls)

	service.Stop()
}

func TestComputeFullPath_WithSteamUserSources(t *testing.T) {
	tempDir := t.TempDir()

	// Create Wine-style prefix structure
	driveC := filepath.Join(tempDir, "drive_c")
	require.NoError(t, os.MkdirAll(filepath.Join(driveC, "users", "steamuser"), 0755))

	service := &Service{
		Config: &config.File{
			Emulators: []config.Emulator{
				{ID: "gse"},
				{ID: "goldberg-steamemu"},
			},
		},
	}

	paths, err := service.computeFullPath(tempDir)
	require.NoError(t, err)
	assert.Len(t, paths, 2)
	assert.Contains(t, paths, filepath.Join(driveC, "users", "steamuser", "AppData/Roaming/GSE Saves"))
	assert.Contains(t, paths, filepath.Join(driveC, "users", "steamuser", "AppData/Roaming/Goldberg SteamEmu Saves"))
}

func TestComputeFullPath_NoKnownEmulatorSources(t *testing.T) {
	service := &Service{
		Config: &config.File{
			Emulators: []config.Emulator{
				{ID: "unknown"},
			},
		},
	}

	paths, err := service.computeFullPath(t.TempDir())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no configured emulator sources")
	assert.Empty(t, paths)
}

func TestComputeFullPath_WithBuiltInDriveCSources(t *testing.T) {
	tempDir := t.TempDir()
	driveC := filepath.Join(tempDir, "drive_c")
	require.NoError(t, os.MkdirAll(filepath.Join(driveC, "users", "steamuser"), 0755))

	service := &Service{
		Config: &config.File{
			Emulators: []config.Emulator{
				{ID: "goldberg-steamemu"},
				{ID: "codex"},
				{ID: "rune"},
			},
		},
	}

	paths, err := service.computeFullPath(tempDir)
	require.NoError(t, err)

	assert.Contains(t, paths, filepath.Join(driveC, "users", "steamuser", "AppData/Roaming/Goldberg SteamEmu Saves"))
	assert.Contains(t, paths, filepath.Join(driveC, "users", "Public", "Documents", "Steam", "CODEX"))
	assert.Contains(t, paths, filepath.Join(driveC, "users", "Public", "Documents", "Steam", "RUNE"))
}

func TestScanSources_IncludesNumericAppFoldersWithoutAchievementFile(t *testing.T) {
	tempDir := t.TempDir()
	jsonRoot := filepath.Join(tempDir, "json")
	iniRoot := filepath.Join(tempDir, "ini")
	jsonAppDir := filepath.Join(jsonRoot, "11111")
	iniAppDir := filepath.Join(iniRoot, "22222")
	missingFileDir := filepath.Join(jsonRoot, "33333")
	nonNumericDir := filepath.Join(iniRoot, "notanumber")
	require.NoError(t, os.MkdirAll(jsonAppDir, 0755))
	require.NoError(t, os.MkdirAll(iniAppDir, 0755))
	require.NoError(t, os.MkdirAll(missingFileDir, 0755))
	require.NoError(t, os.MkdirAll(nonNumericDir, 0755))
	writeAchievementJSON(t, jsonAppDir)
	writeAchievementINI(t, iniAppDir)
	writeAchievementINI(t, nonNumericDir)

	service := &Service{}
	result := service.scanSources([]resolvedSource{
		{
			Path: jsonRoot,
			Source: config.EmulatorSource{
				AchievementFile: "achievements.json",
			},
		},
		{
			Path: iniRoot,
			Source: config.EmulatorSource{
				AchievementFile: "achievements.ini",
			},
		},
		{
			Path: filepath.Join(tempDir, "missing"),
			Source: config.EmulatorSource{
				AchievementFile: "achievements.json",
			},
		},
	})

	assert.ElementsMatch(t, []string{"11111", "22222", "33333"}, result.AppIDs)
	assert.Contains(t, result.AppIDPaths, jsonAppDir)
	assert.Contains(t, result.AppIDPaths, iniAppDir)
	assert.Contains(t, result.AppIDPaths, missingFileDir)
	assert.Len(t, result.Sources, 3)
}

func TestScanSources_ResolvesMappedUplayIDsAndSkipsUnmappedIDs(t *testing.T) {
	tempDir := t.TempDir()
	uplayRoot := filepath.Join(tempDir, "uplay")
	mappedDir := filepath.Join(uplayRoot, "273")
	unmappedDir := filepath.Join(uplayRoot, "999999999")
	nonNumericDir := filepath.Join(uplayRoot, "not-a-uplay-id")
	require.NoError(t, os.MkdirAll(mappedDir, 0755))
	require.NoError(t, os.MkdirAll(unmappedDir, 0755))
	require.NoError(t, os.MkdirAll(nonNumericDir, 0755))
	writeAchievementJSON(t, mappedDir)
	writeAchievementJSON(t, unmappedDir)

	service := &Service{}
	result := service.scanSources([]resolvedSource{{
		Path: uplayRoot,
		Source: config.EmulatorSource{
			ID:              "uplay-r2",
			AchievementFile: "achievements.json",
		},
	}})

	assert.Equal(t, []string{"242050"}, result.AppIDs)
	assert.Equal(t, []string{mappedDir}, result.AppIDPaths)
	assert.Len(t, result.Sources, 1)
}

func TestStart_UplayR2EndToEnd(t *testing.T) {
	tempDir := t.TempDir()
	prefixDir := filepath.Join(tempDir, "prefix")
	appDir := filepath.Join(prefixDir, "drive_c", "users", "steamuser", "AppData", "Roaming", "Goldberg UplayEmu Saves", "273")
	require.NoError(t, os.MkdirAll(appDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(appDir, "achievements.json"), []byte(`{
		"ACH_1": {"earned": 0, "earned_time": 0}
	}`), 0644))

	oldCacheDir, oldDataDir := backend.ACHCacheDataDir, backend.DataDir
	backend.DataDir = tempDir
	backend.ACHCacheDataDir = filepath.Join(tempDir, "cache")
	t.Cleanup(func() {
		backend.ACHCacheDataDir, backend.DataDir = oldCacheDir, oldDataDir
	})

	steamMock := &mockSteam{done: make(chan struct{})}
	notifMock := &mockNotifier{notified: make(chan struct{}, 1)}
	service := &Service{
		Config: &config.File{
			Prefixes:  []config.Prefix{{Path: prefixDir}},
			Emulators: []config.Emulator{{ID: "uplay-r2", ShouldNotify: true}},
		},
		Steam:    steamMock,
		Ach:      &ach.Service{},
		Notifier: notifMock,
	}

	require.NoError(t, service.Start())
	defer service.Stop()
	<-steamMock.done

	assert.Contains(t, steamMock.calledWithAppIDs, "242050")
	assert.Contains(t, service.watcher.WatchList(), appDir)
	_, err := os.Stat(filepath.Join(backend.ACHCacheDataDir, "242050.json"))
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(appDir, "achievements.json"), []byte(`{
		"ACH_1": {"earned": 1, "earned_time": 123}
	}`), 0644))
	select {
	case <-notifMock.notified:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the real filesystem event")
	}

	assert.Equal(t, 1, notifMock.calls)
	assert.Equal(t, "242050", notifMock.lastID)
	require.Eventually(t, func() bool {
		cached, err := (&ach.Service{}).LoadCachedAch("242050")
		return err == nil && bool(cached.Achievements["ACH_1"].Earned)
	}, 2*time.Second, 10*time.Millisecond)
	cached, err := (&ach.Service{}).LoadCachedAch("242050")
	require.NoError(t, err)
	assert.True(t, bool(cached.Achievements["ACH_1"].Earned))
	_, err = os.Stat(filepath.Join(backend.ACHCacheDataDir, "273.json"))
	assert.ErrorIs(t, err, os.ErrNotExist)

	latestUnlockPath := filepath.Join(backend.DataDir, latestUnlockFilename)
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(latestUnlockPath)
		return err == nil && len(data) > 0
	}, 2*time.Second, 10*time.Millisecond)
	data, err := os.ReadFile(latestUnlockPath)
	require.NoError(t, err)
	assert.JSONEq(t, `{"appId":"242050","latestUnlock":123}`, string(data))
}

func TestWriteLatestUnlockToFile_UpdatesRecord(t *testing.T) {
	oldDataDir := backend.DataDir
	backend.DataDir = t.TempDir()
	t.Cleanup(func() {
		backend.DataDir = oldDataDir
	})

	path := filepath.Join(backend.DataDir, latestUnlockFilename)
	require.NoError(t, os.WriteFile(path, nil, 0600))
	service := &Service{}
	require.NoError(t, service.writeLatestUnlockToFile("1", map[string]ach.Achievement{
		"A": {EarnedTime: 10},
		"B": {EarnedTime: 20},
	}))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.JSONEq(t, `{"appId":"1","latestUnlock":20}`, string(data))

	require.NoError(t, service.writeLatestUnlockToFile("1", map[string]ach.Achievement{"C": {EarnedTime: 30}}))
	require.NoError(t, service.writeLatestUnlockToFile("1", map[string]ach.Achievement{"C": {EarnedTime: 10}}))
	data, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.JSONEq(t, `{"appId":"1","latestUnlock":30}`, string(data))

	require.NoError(t, service.writeLatestUnlockToFile("2", map[string]ach.Achievement{"D": {EarnedTime: 40}}))
	data, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.JSONEq(t, `{"appId":"2","latestUnlock":40}`, string(data))
}

func TestScanAndWatchPrefix_WatchesNumericFolderBeforeAchievementFileExists(t *testing.T) {
	tempDir := t.TempDir()
	prefixDir := filepath.Join(tempDir, "customprefix")

	codexDir := filepath.Join(prefixDir, "drive_c", "users", "Public", "Documents", "Steam", "CODEX", "814380")
	runeDir := filepath.Join(prefixDir, "drive_c", "users", "Public", "Documents", "Steam", "RUNE", "1716740")
	pendingDir := filepath.Join(prefixDir, "drive_c", "users", "Public", "Documents", "Steam", "CODEX", "22222")
	require.NoError(t, os.MkdirAll(codexDir, 0755))
	require.NoError(t, os.MkdirAll(runeDir, 0755))
	require.NoError(t, os.MkdirAll(pendingDir, 0755))
	writeAchievementINI(t, codexDir)
	writeAchievementINI(t, runeDir)

	achMock := &mockAchManager{}
	service := &Service{
		Ach:   achMock,
		Steam: &mockSteam{},
		Config: &config.File{
			Emulators: []config.Emulator{
				{ID: "codex"},
				{ID: "rune"},
			},
		},
	}
	service.watcher = createTestWatcher(t)

	service.scanAndWatchPrefix(prefixDir)

	assert.Contains(t, service.watcher.WatchList(), codexDir)
	assert.Contains(t, service.watcher.WatchList(), runeDir)
	assert.Contains(t, service.watcher.WatchList(), pendingDir)
	assert.Equal(t, 2, achMock.saveCalls)
	assert.Equal(t, "achievements.ini", service.sourceByAppPath[codexDir].AchievementFile)
	assert.Equal(t, "achievements.ini", service.sourceByAppPath[runeDir].AchievementFile)
	assert.Equal(t, "achievements.ini", service.sourceByAppPath[pendingDir].AchievementFile)
}

func TestScanAndWatchPrefix_DoesNotAutoDiscoverTenokeStyleGameDirectory(t *testing.T) {
	tempDir := t.TempDir()
	prefixDir := filepath.Join(tempDir, "customprefix")

	tenokeDir := filepath.Join(prefixDir, "drive_c", "Games", "Any Game", "12345")
	require.NoError(t, os.MkdirAll(tenokeDir, 0755))
	writeAchievementINI(t, tenokeDir)

	achMock := &mockAchManager{}
	service := &Service{
		Ach:   achMock,
		Steam: &mockSteam{},
		Config: &config.File{
			Emulators: []config.Emulator{{ID: "codex"}},
		},
	}
	service.watcher = createTestWatcher(t)

	service.scanAndWatchPrefix(prefixDir)

	assert.NotContains(t, service.watcher.WatchList(), tenokeDir)
	assert.Equal(t, 0, achMock.saveCalls)
}
