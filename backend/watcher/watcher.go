package watcher

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sentinel/backend"
	"sentinel/backend/steam/types"
	"slices"
	"strconv"
	"strings"
	"time"

	"sentinel/backend/ach"
	"sentinel/backend/config"
	"sentinel/backend/steam"

	"github.com/fsnotify/fsnotify"
)

type SteamService interface {
	FetchAppDetailsBulk(appIDs []string, language types.Language) ([]*steam.GameBasics, error)
}

type AchService interface {
	SaveAch(path, appID string) error
	ParseAch(path string) (*ach.AchievementData, error)
	LoadCachedAch(appId string) (*ach.AchievementData, error)
}

type Notifier interface {
	SendNotification(appId string, achievements map[string]ach.Achievement, isProgress bool, shouldNotify bool) error
}

type EventPublisher interface {
	SendEvent(messageType string, payload any)
}

type Service struct {
	watcher         *fsnotify.Watcher
	done            chan struct{}
	failedPaths     []string // Tracks paths that failed to watch
	retryTimer      *time.Timer
	Steam           SteamService
	Ach             AchService
	Config          *config.File
	Notifier        Notifier // Injected dependency for notifications
	Events          EventPublisher
	prefixPaths     []string // Top-level prefix paths from config to watch for new games
	appIDPaths      []string // All appId paths being watched
	sourceByAppPath map[string]config.EmulatorSource
}

var numericRegex = regexp.MustCompile(`^\d+$`)

const latestUnlockFilename = "latest-unlock.json"

type latestUnlockRecord struct {
	AppID        string `json:"appId"`
	LatestUnlock int64  `json:"latestUnlock"`
}

// scanResult contains the results of scanning for steam emulator appid folders
type scanResult struct {
	AppIDs     []string // Array of app IDs (numeric strings)
	AppIDPaths []string // Array of full paths to app ID folders
	Sources    []config.EmulatorSource
}

type resolvedSource struct {
	Path   string
	Source config.EmulatorSource
}

func (s *Service) Startup(ctx context.Context) error {
	if s.Config == nil {
		c, err := config.Get()
		if err != nil {
			return err
		}
		s.Config = c
	}

	s.initializeLatestUnlockFile()

	prefixPaths, err := s.Config.GetPrefixPaths()

	if err != nil {
		return err
	}

	if len(prefixPaths) == 0 {
		slog.Info("Watcher disabled: no prefix paths configured")
		return nil
	}

	err = s.Start()

	if err != nil {
		return err
	}
	return nil
}

func (s *Service) scan(paths []string) scanResult {
	var appIDs []string
	var appIDPaths []string

	for _, path := range paths {
		entries, err := os.ReadDir(path)

		if err != nil {
			continue
		}

		for _, entry := range entries {
			if entry.IsDir() && numericRegex.MatchString(entry.Name()) {
				appID := entry.Name()
				appIDs = append(appIDs, appID)
				appIDPaths = append(appIDPaths, filepath.Join(path, appID))
			}
		}
	}

	return scanResult{
		AppIDs:     appIDs,
		AppIDPaths: appIDPaths,
	}
}

// Start initializes the file system watcher and begins monitoring paths
func (s *Service) Start() error {
	prefixPaths, err := s.Config.GetPrefixPaths()
	if err != nil {
		slog.Error("Failed to get prefix paths", "error", err)
		return err
	}

	s.prefixPaths = prefixPaths

	var allAppIDs []string
	var allAppIDPaths []string
	var allSources []config.EmulatorSource

	if len(prefixPaths) > 0 {
		for _, prefix := range prefixPaths {
			sources, err := s.computeSourceRoots(prefix)

			if err != nil {
				slog.Warn("Failed to compute additional path", "prefix", prefix, "error", err)
				continue
			}

			result := s.scanSources(sources)

			for i, appID := range result.AppIDs {
				allAppIDs = append(allAppIDs, appID)
				allAppIDPaths = append(allAppIDPaths, result.AppIDPaths[i])
				allSources = append(allSources, result.Sources[i])
			}
		}
		slog.Info("Prefix paths configured, scanning prefix × emulator paths", "prefixes", len(prefixPaths))
	} else {
		slog.Info("No prefix paths configured, scanning emulator paths directly")
	}

	scanResult := scanResult{AppIDs: allAppIDs, AppIDPaths: allAppIDPaths, Sources: allSources}

	// Fetch metadata for all discovered appIds
	if len(scanResult.AppIDs) > 0 {
		s.triggerMetadataFetch(scanResult.AppIDs, false)
	}
	//Watch the exact folder with achievements
	slog.Info("Starting watcher", "paths", scanResult.AppIDPaths)

	// Create new fsnotify watcher
	fswatcher, err := fsnotify.NewWatcher()

	if err != nil {
		slog.Error("Failed to create watcher", "error", err)
		return err
	}
	s.watcher = fswatcher
	s.done = make(chan struct{})
	s.failedPaths = nil
	s.sourceByAppPath = make(map[string]config.EmulatorSource)

	// Add all appId paths to the watcher
	for i, path := range scanResult.AppIDPaths {
		appID := scanResult.AppIDs[i]
		source := config.EmulatorSource{}
		if i < len(scanResult.Sources) {
			source = scanResult.Sources[i]
			s.sourceByAppPath[path] = source
		}

		if achievementFileExists(path, source) {
			if err := s.Ach.SaveAch(path, appID); err != nil {
				slog.Warn("Could not cache ach from path", "path", path, "error", err)
			}
		}

		if err := s.watchPath(path); err != nil {
			slog.Warn("Failed to watch path", "path", path, "error", err)
			s.failedPaths = append(s.failedPaths, path)
		}
	}

	// Start retry timer for failed paths
	if len(s.failedPaths) > 0 {
		s.startRetryTimer()
	}

	// Start event processing loop
	go s.processEvents()

	// Start path walker for finding new games while app is running
	go s.PathWalker()

	slog.Info("Watcher started successfully")
	return nil
}

// Stop gracefully shuts down the watcher
func (s *Service) Stop() {
	slog.Info("Stopping watcher")

	if s.done == nil {
		slog.Info("Watcher already stopped")
		return
	}

	// Stop retry timer
	if s.retryTimer != nil {
		s.retryTimer.Stop()
		s.retryTimer = nil
	}

	close(s.done)
	s.done = nil

	if s.watcher != nil {
		if err := s.watcher.Close(); err != nil {
			slog.Error("Error closing watcher", "error", err)
		}
	}

	slog.Info("Watcher stopped")
}

// PathWalker periodically walks prefix directories to find new games
func (s *Service) PathWalker() {
	slog.Info("Path walker started", "interval", backend.WalkerInterval)
	ticker := time.NewTicker(backend.WalkerInterval)
	defer ticker.Stop()

	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			for _, prefix := range s.prefixPaths {
				s.scanAndWatchPrefix(prefix)
			}
		}
	}
}

// scanAndWatchPrefix scans the emulator save paths for new game directories and watches them
func (s *Service) scanAndWatchPrefix(prefix string) {
	if _, err := os.Stat(prefix); err != nil {
		slog.Warn("Prefix path no longer exists, skipping", "prefix", prefix, "error", err)
		return
	}

	watchlist := s.watcher.WatchList()

	sourceRoots, err := s.computeSourceRoots(prefix)
	if err != nil {
		slog.Debug("Failed to compute full path", "prefix", prefix, "error", err)
		return
	}

	result := s.scanSources(sourceRoots)

	for i, appID := range result.AppIDs {
		path := result.AppIDPaths[i]
		if slices.Contains(watchlist, path) {
			continue
		}

		if s.sourceByAppPath == nil {
			s.sourceByAppPath = make(map[string]config.EmulatorSource)
		}
		if i < len(result.Sources) {
			s.sourceByAppPath[path] = result.Sources[i]
		}

		if err := s.watchPath(path); err != nil {
			slog.Warn("Failed to watch path", "path", path, "error", err)
			continue
		}

		if i < len(result.Sources) && achievementFileExists(path, result.Sources[i]) {
			if err := s.Ach.SaveAch(path, appID); err != nil {
				slog.Warn("Failed to cache ach from path", "path", path, "error", err)
			}
		}

		s.triggerMetadataFetch([]string{appID}, true)
	}
}

// watchPath adds a path to the file system watcher
func (s *Service) watchPath(path string) error {
	// Check if path exists and is a directory
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return os.ErrNotExist
	}

	// Add path to watcher
	if err := s.watcher.Add(path); err != nil {
		return err
	}

	slog.Debug("Watching path", "path", path)
	return nil
}

// startRetryTimer starts a timer to retry watching failed paths every 5 minutes
func (s *Service) startRetryTimer() {
	s.retryTimer = time.AfterFunc(5*time.Minute, func() {
		s.retryFailedPaths()
	})
}

// retryFailedPaths attempts to re-watch paths that previously failed
func (s *Service) retryFailedPaths() {
	select {
	case <-s.done:
		return
	default:
	}

	slog.Info("Retrying failed paths", "count", len(s.failedPaths))

	var stillFailed []string
	for _, path := range s.failedPaths {
		if err := s.watchPath(path); err != nil {
			slog.Warn("Still failed to watch path", "path", path, "error", err)
			stillFailed = append(stillFailed, path)
		} else {
			slog.Info("Successfully re-watched path", "path", path)
		}
	}

	s.failedPaths = stillFailed

	// Restart timer if there are still failed paths
	if len(s.failedPaths) > 0 {
		s.startRetryTimer()
	}
}

// processEvents handles file system events from the watcher
func (s *Service) processEvents() {
	for {
		select {
		case <-s.done:
			// Stop processing events
			return

		case event, ok := <-s.watcher.Events:
			if !ok {
				return
			}
			slog.Debug("File system event", "path", event.Name, "event", event.Op.String())

			s.handleEvent(event)

		case err, ok := <-s.watcher.Errors:
			if !ok {
				return
			}
			slog.Error("Watcher error", "error", err)
		}
	}
}

// handleEvent processes a file system event
// Currently logs events for future implementation
func (s *Service) handleEvent(event fsnotify.Event) {
	path := event.Name

	appId := filepath.Base(filepath.Dir(path))
	if source, ok := s.sourceByAppPath[filepath.Dir(path)]; ok {
		resolvedAppID, ok := s.resolveAppID(source, appId)
		if !ok {
			return
		}
		appId = resolvedAppID
	}

	// Log the event with relevant details
	slog.Info("File system event detected",
		"path", path,
		"appId", appId,
		"operation", event.Op.String(),
	)

	if (event.Has(fsnotify.Write) || event.Has(fsnotify.Create)) && s.isAchievementFileEvent(path) {
		s.handleAchievementsWriteEvent(path, appId)
	}
}

func (s *Service) isAchievementFileEvent(path string) bool {
	fileName := filepath.Base(path)
	appPath := filepath.Dir(path)
	if s.sourceByAppPath != nil {
		if source, ok := s.sourceByAppPath[appPath]; ok {
			return fileName == source.AchievementFile
		}
	}
	return fileName == "achievements.json" || fileName == "achievements.ini"
}

// handleAchievementsWriteEvent processes write events on achievements.json files
func (s *Service) handleAchievementsWriteEvent(path, appId string) {
	newAch, err := s.Ach.ParseAch(path)

	if err != nil {
		slog.Error("Failed to parse achievements", "error", err)
		return
	}

	oldAch, err := s.Ach.LoadCachedAch(appId)
	if err != nil {
		oldAch = nil
	}

	diff := newAch.Diff(oldAch)

	if len(diff.NewlyEarned) > 0 || len(diff.ProgressUpdated) > 0 {
		notifierService := s.Notifier
		shouldNotify := s.Config.CheckShouldNotify(path)
		if len(diff.NewlyEarned) > 0 {
			err := notifierService.SendNotification(appId, diff.NewlyEarned, false, shouldNotify)
			if err != nil {
				return
			}
		}
		if len(diff.ProgressUpdated) > 0 {
			err := notifierService.SendNotification(appId, diff.ProgressUpdated, true, shouldNotify)
			if err != nil {
				return
			}
		}

	}

	if oldAch == nil || len(diff.NewlyEarned) > 0 || len(diff.ProgressUpdated) > 0 {
		if err := s.Ach.SaveAch(filepath.Dir(path), appId); err != nil {
			slog.Error("Failed to save achievements", "error", err)

			// write latest unlock only on newlyEarned.
		} else if len(diff.NewlyEarned) > 0 {
			if err := s.writeLatestUnlockToFile(appId, diff.NewlyEarned); err != nil {
				slog.Warn("Failed to write latest unlock", "appID", appId, "error", err)
			}
		}
	}

	s.emitDataUpdated()
}

func (s *Service) initializeLatestUnlockFile() {
	path := filepath.Join(backend.DataDir, latestUnlockFilename)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
	if err == nil {
		err = file.Close()
	}
	if err != nil {
		slog.Warn("Failed to initialize latest unlock file", "error", err)
	}
}

func (s *Service) writeLatestUnlockToFile(appID string, unlocked map[string]ach.Achievement) error {
	path := filepath.Join(backend.DataDir, latestUnlockFilename)
	data, err := os.ReadFile(path)

	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	record := latestUnlockRecord{AppID: appID}
	for _, achievement := range unlocked {
		record.LatestUnlock = max(record.LatestUnlock, achievement.EarnedTime)
	}

	if len(data) > 0 {
		var current latestUnlockRecord
		if err := json.Unmarshal(data, &current); err != nil {
			return err
		}
		if current.AppID == appID && record.LatestUnlock <= current.LatestUnlock {
			return nil
		}
	}

	data, err = json.Marshal(record)
	if err != nil {
		return err
	}

	return os.WriteFile(path, data, 0600)
}

// triggerMetadataFetch fetches Steam metadata for the given appIds in a background goroutine
func (s *Service) triggerMetadataFetch(appIDs []string, emitDataUpdated bool) {
	if len(appIDs) == 0 {
		return
	}

	// Fetch in background goroutine
	go func() {
		slog.Info("Fetching metadata", "appIDs", appIDs)

		games, err := s.Steam.FetchAppDetailsBulk(appIDs, s.Config.Language)
		if emitDataUpdated && len(games) > 0 {
			s.emitDataUpdated()
		}

		if err != nil {
			slog.Error("Failed to fetch metadata", "error", err)
			return
		}

		slog.Info("Metadata fetched successfully", "count", len(appIDs))
	}()
}

func (s *Service) scanSources(sources []resolvedSource) scanResult {
	var appIDs []string
	var appIDPaths []string
	var sourceResults []config.EmulatorSource

	for _, source := range sources {
		entries, err := os.ReadDir(source.Path)
		if err != nil {
			continue
		}

		for _, entry := range entries {
			if !entry.IsDir() || !numericRegex.MatchString(entry.Name()) {
				continue
			}

			if !validateAppID(entry.Name()) {
				continue
			}

			appPath := filepath.Join(source.Path, entry.Name())
			appID, ok := s.resolveAppID(source.Source, entry.Name())
			if !ok {
				continue
			}

			appIDs = append(appIDs, appID)
			appIDPaths = append(appIDPaths, appPath)
			sourceResults = append(sourceResults, source.Source)
		}
	}

	return scanResult{
		AppIDs:     appIDs,
		AppIDPaths: appIDPaths,
		Sources:    sourceResults,
	}
}

func (s *Service) computeFullPath(prefixPath string) ([]string, error) {
	sources, err := s.computeSourceRoots(prefixPath)
	if err != nil {
		return nil, err
	}

	paths := make([]string, 0, len(sources))
	for _, source := range sources {
		paths = append(paths, source.Path)
	}
	return paths, nil
}

func (s *Service) computeSourceRoots(prefixPath string) ([]resolvedSource, error) {
	emuSources, err := s.Config.GetEmulatorSources()
	if err != nil {
		return nil, err
	}
	if len(emuSources) == 0 {
		return nil, errors.New("no configured emulator sources")
	}

	var search func(dir string) []resolvedSource
	search = func(dir string) []resolvedSource {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}

		var results []resolvedSource
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}

			if strings.EqualFold(entry.Name(), "drive_c") {
				driveC := filepath.Join(dir, entry.Name())
				for _, source := range emuSources {
					results = append(results, resolvedSource{
						Path:   resolveSourceRoot(driveC, source),
						Source: source,
					})
				}

				continue
			}

			subPath := filepath.Join(dir, entry.Name())
			results = append(results, search(subPath)...)
		}

		return results
	}

	result := search(prefixPath)
	if len(result) == 0 {
		return nil, errors.New("could not find drive_c in prefix path")
	}
	return result, nil
}

func resolveSourceRoot(driveC string, source config.EmulatorSource) string {
	return filepath.Join(driveC, source.Path)
}

func validateAppID(appID string) bool {
	id, err := strconv.ParseUint(appID, 10, 64)
	if err != nil {
		slog.Debug("Skipping invalid app ID", "appID", appID, "error", err)
		return false
	}

	if id >= 2147483648 {
		slog.Debug("Skipping invalid app ID", "appID", appID, "reason", "ID is in the shortcut range")
		return false
	}

	return true
}

func achievementFileExists(appPath string, source config.EmulatorSource) bool {
	if source.AchievementFile == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(appPath, source.AchievementFile))
	return err == nil
}

func (s *Service) resolveAppID(source config.EmulatorSource, directoryID string) (string, bool) {
	if source.ID != "uplay-r2" {
		return directoryID, true
	}

	appID, ok := uplaySteamMapping[directoryID]
	if !ok {
		slog.Warn("Skipping unmapped Uplay R2 directory", "uplayID", directoryID)
		return "", false
	}

	return appID, true
}
