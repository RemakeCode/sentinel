package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sentinel/backend"
	"sentinel/backend/backups"
	"sentinel/backend/config"
	"sentinel/backend/decky"
	"sentinel/backend/decky/updater"
	"sentinel/backend/generator"
	"sentinel/backend/notifier"
	"sentinel/backend/steam"
	"sentinel/backend/watcher"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
)

// AppError represents an application-level error with HTTP status code
type AppError struct {
	Status  int
	Message string
}

func (e AppError) Error() string {
	return e.Message
}

type HandlerFunc func(http.ResponseWriter, *http.Request) error

var sseHeartbeatInterval = 15 * time.Second

// Wrap converts our HandlerFunc into a standard http.HandlerFunc
func Wrap(h HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		err := h(w, r)
		if err != nil {
			handleError(w, r, err)
		}
	}
}

// handleError logs and responds with a JSON error
func handleError(w http.ResponseWriter, r *http.Request, err error) {
	// Log the error
	slog.Error(err.Error(), "method", r.Method, "path", r.URL.Path)

	// Default values
	status := http.StatusInternalServerError
	message := "An internal server error occurred"

	// Check if it's a specific AppError
	if appErr, ok := errors.AsType[AppError](err); ok {
		status = appErr.Status
		message = appErr.Message
	}

	// Send JSON error response (matches success format)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	err = json.NewEncoder(w).Encode(map[string]string{
		"status":  "error",
		"message": message,
	})
	if err != nil {
		return
	}
}

// JSON responds with a JSON-encoded value and status code
func JSON(w http.ResponseWriter, status int, v interface{}) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(v)
}

type Router struct {
	Config    *config.File
	Steam     *steam.Service
	Watcher   *watcher.Service
	Notifier  *notifier.Service
	Generator *generator.Service
	Backups   *backups.Service
	Updater   *updater.Service
}

type updatePrepareRequest struct {
	Version string `json:"version"`
}

func NewRouter(c *config.File, s *steam.Service, w *watcher.Service, n *notifier.Service, g *generator.Service, b *backups.Service, u *updater.Service) *Router {
	return &Router{Config: c, Steam: s, Watcher: w, Notifier: n, Generator: g, Backups: b, Updater: u}
}

func (r *Router) handleUpdateCheck(w http.ResponseWriter, req *http.Request) error {
	if r.Updater == nil {
		return AppError{Status: http.StatusServiceUnavailable, Message: "Decky updater is unavailable"}
	}

	state, err := r.Updater.CheckUpdate(req.Context())
	if err != nil {
		return AppError{Status: http.StatusBadGateway, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, state)
}

func (r *Router) handleUpdatePrepare(w http.ResponseWriter, req *http.Request) error {
	if r.Updater == nil {
		return AppError{Status: http.StatusServiceUnavailable, Message: "Decky updater is unavailable"}
	}

	var input updatePrepareRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 4096)).Decode(&input); err != nil || input.Version == "" {
		return AppError{Status: http.StatusBadRequest, Message: "a selected update version is required"}
	}

	state, err := r.Updater.PrepareUpdate(req.Context(), input.Version)
	if err != nil {
		return AppError{Status: http.StatusBadGateway, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, state)
}

// Handler returns a fully configured chi router as an http.Handler
func (r *Router) Handler() http.Handler {
	router := chi.NewRouter()

	router.Use(cors.Handler(cors.Options{
		AllowOriginFunc: func(r *http.Request, origin string) bool {
			return true
		},
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Content-Type"},
		AllowCredentials: true,
		MaxAge:           300,
	}))

	router.Use(middleware.Logger)    // Logs requests to terminal
	router.Use(middleware.Recoverer) // Prevents app from crashing on API panics

	router.Route("/decky-backend", func(api chi.Router) {
		api.Post("/updates/check", Wrap(r.handleUpdateCheck))
		api.Post("/updates/prepare", Wrap(r.handleUpdatePrepare))
		api.Get("/ready", Wrap(r.handleReady))
		api.Get("/config", Wrap(r.handleGetConfig))
		api.Get("/config/available-sounds", Wrap(r.handleGetAvailableSounds))
		api.Put("/config/steam-api-key", Wrap(r.handleSetSteamAPIKey))
		api.Put("/config/steam-data-source", Wrap(r.handleSetSteamDataSource))
		api.Put("/config/logging", Wrap(r.handleSetLogging))
		api.Put("/config/backup-directory", Wrap(r.handleSetBackupDirectory))
		api.Get("/backups", Wrap(r.handleListBackups))
		api.Post("/backups", Wrap(r.handleCreateBackup))
		api.Post("/backups/restore", Wrap(r.handleRestoreBackup))
		api.Delete("/backups/{name}", Wrap(r.handleDeleteBackup))
		api.Put("/config/achievement-progress-update-mode", Wrap(r.handleSetAchievementProgressUpdateMode))
		api.Put("/config/decky/use-steam-grid", Wrap(r.handleSetDeckyUseSteamGrid))
		api.Post("/config/notification-sound", Wrap(r.handleSetSound))
		api.Patch("/config/emulator-notification/{index}", Wrap(r.handleToggleEmulatorNotification))
		api.Post("/config/prefix", Wrap(r.handleAddPrefix))
		api.Delete("/config/prefix/{index}", Wrap(r.handleRemovePrefix))

		// Watcher service endpoints
		api.Post("/watcher/start", Wrap(r.handleStartWatcher))
		api.Post("/watcher/stop", Wrap(r.handleStopWatcher))

		// Games service endpoints
		api.Get("/games", Wrap(r.handleGetAllGames))
		api.Get("/games/search", Wrap(r.handleSearchGames))
		api.Get("/games/sync-status", Wrap(r.handleGetLibrarySyncStatus))
		api.Post("/games/{id}/refresh", Wrap(r.handleRefreshGame))
		api.Get("/games/{id}/global-achievement-percentages", Wrap(r.handleGetGlobalAchievementPercentages))

		// Notifier service endpoints
		api.Post("/notifications/test", Wrap(r.handleTestNotification))
		api.Post("/notifications/test-progress", Wrap(r.handleTestNotificationProgress))
		api.Get("/notifications", r.handleNotifications)

		api.Get("/gbe-setup/managed", Wrap(r.handleManagedGBESetups))
		api.Post("/gbe-setup/start", Wrap(r.handleSetupGBE))
		api.Post("/gbe-setup/cancel", Wrap(r.handleCancelGBESetup))
		api.Post("/gbe-setup/{id}/undo", Wrap(r.handleUndoGBESetup))
	})

	// Serve media files under /api to keep asset paths clean and avoid
	// confusion with the backend API routes
	router.Get("/api/media/steamgrid/{shortcutAppId}/portrait", http.HandlerFunc(r.handleServeSteamGridPortrait))
	router.Get("/api/media/*", http.HandlerFunc(r.handleServeMedia))

	return router
}

func (r *Router) handleListBackups(w http.ResponseWriter, _ *http.Request) error {
	snapshots, err := r.Backups.List()
	if err != nil {
		return backupRequestError(err)
	}

	if snapshots == nil {
		snapshots = []backups.Snapshot{}
	}

	return JSON(w, http.StatusOK, snapshots)
}

func (r *Router) handleCreateBackup(w http.ResponseWriter, _ *http.Request) error {
	if err := r.Backups.Backup(); err != nil {
		return backupRequestError(err)
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

func (r *Router) handleRestoreBackup(w http.ResponseWriter, req *http.Request) error {
	var body struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return AppError{Status: http.StatusBadRequest, Message: "Invalid request body"}
	}

	if strings.TrimSpace(body.Path) == "" {
		return AppError{Status: http.StatusBadRequest, Message: "Backup archive path is required"}
	}

	if err := r.Backups.Restore(body.Path); err != nil {
		return backupRequestError(err)
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

func (r *Router) handleDeleteBackup(w http.ResponseWriter, req *http.Request) error {
	if err := r.Backups.Delete(chi.URLParam(req, "name")); err != nil {
		return backupRequestError(err)
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

func (r *Router) handleSetBackupDirectory(w http.ResponseWriter, req *http.Request) error {
	var body struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return AppError{Status: http.StatusBadRequest, Message: "Invalid request body"}
	}

	if strings.TrimSpace(body.Path) == "" {
		return AppError{Status: http.StatusBadRequest, Message: "Backup directory is required"}
	}

	if err := r.Config.SetBackupDirectory(body.Path); err != nil {
		return backupRequestError(err)
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

func (r *Router) handleManagedGBESetups(w http.ResponseWriter, _ *http.Request) error {
	return JSON(w, http.StatusOK, r.Generator.ManagedGBESetups())
}

func (r *Router) handleSearchGames(w http.ResponseWriter, req *http.Request) error {
	query := req.URL.Query().Get("query")
	results, err := r.Steam.SearchApps(query)
	if err != nil {
		if errors.Is(err, steam.ErrInvalidSearchQuery) {
			return AppError{Status: http.StatusBadRequest, Message: err.Error()}
		}
		return err
	}
	return JSON(w, http.StatusOK, results)
}

func (r *Router) handleSetupGBE(w http.ResponseWriter, req *http.Request) error {
	var body generator.SetupRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return AppError{Status: http.StatusBadRequest, Message: "Invalid request body"}
	}
	result, err := r.Generator.SetupGBE(body)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, generator.ErrGBESetupRunning) {
			status = http.StatusConflict
		} else if errors.Is(err, generator.ErrInvalidSetupRequest) || strings.Contains(err.Error(), "selected") {
			status = http.StatusBadRequest
		}
		return AppError{Status: status, Message: err.Error()}
	}
	return JSON(w, http.StatusOK, result)
}

func (r *Router) handleCancelGBESetup(w http.ResponseWriter, _ *http.Request) error {
	return JSON(w, http.StatusOK, map[string]bool{"cancelled": r.Generator.CancelGBESetup()})
}

func (r *Router) handleUndoGBESetup(w http.ResponseWriter, req *http.Request) error {
	if err := r.Generator.UndoGBESetup(chi.URLParam(req, "id")); err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}
	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

func (r *Router) handleReady(w http.ResponseWriter, req *http.Request) error {
	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

func (r *Router) handleSetSound(w http.ResponseWriter, req *http.Request) error {
	var body struct {
		Sound string `json:"sound"`
	}

	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return AppError{Status: http.StatusBadRequest, Message: "Invalid request body"}
	}

	if err := r.Config.SetNotificationSound(body.Sound); err != nil {
		return AppError{Status: http.StatusBadRequest, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

// handleGetConfig returns the current configuration
func (r *Router) handleGetConfig(w http.ResponseWriter, req *http.Request) error {
	return JSON(w, http.StatusOK, r.Config)
}

// handleGetAvailableSounds returns available notification sounds
func (r *Router) handleGetAvailableSounds(w http.ResponseWriter, req *http.Request) error {
	sounds := r.Config.GetAvailableSounds()
	return JSON(w, http.StatusOK, sounds)
}

// handleSetSteamAPIKey saves the Steam API key
func (r *Router) handleSetSteamAPIKey(w http.ResponseWriter, req *http.Request) error {
	var body struct {
		APIKey string `json:"apiKey"`
	}

	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return AppError{Status: http.StatusBadRequest, Message: "Invalid request body"}
	}

	if err := r.Config.SetSteamAPIKey(body.APIKey); err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

// handleSetSteamDataSource sets the Steam data source
func (r *Router) handleSetSteamDataSource(w http.ResponseWriter, req *http.Request) error {
	var body struct {
		Source config.SteamSource `json:"source"`
	}

	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return AppError{Status: http.StatusBadRequest, Message: "Invalid request body"}
	}

	if err := r.Config.SetSteamDataSource(body.Source); err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

// handleSetLogging toggles logging
func (r *Router) handleSetLogging(w http.ResponseWriter, req *http.Request) error {
	var body struct {
		Enabled bool `json:"enabled"`
	}

	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return AppError{Status: http.StatusBadRequest, Message: "Invalid request body"}
	}

	if err := r.Config.SetLoggingEnabled(body.Enabled); err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

// handleToggleEmulatorNotification toggles emulator notification
func (r *Router) handleToggleEmulatorNotification(w http.ResponseWriter, req *http.Request) error {
	indexStr := chi.URLParam(req, "index")
	index, err := strconv.Atoi(indexStr)
	if err != nil {
		return AppError{Status: http.StatusBadRequest, Message: "Invalid index"}
	}

	if err := r.Config.ToggleEmulatorNotification(index); err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

// handleSetAchievementProgressUpdateMode sets the achievement progress update mode
func (r *Router) handleSetAchievementProgressUpdateMode(w http.ResponseWriter, req *http.Request) error {
	var body struct {
		Mode config.AchievementProgressUpdateMode `json:"mode"`
	}

	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return AppError{Status: http.StatusBadRequest, Message: "Invalid request body"}
	}

	if err := r.Config.SetAchievementProgressUpdateMode(body.Mode); err != nil {
		return AppError{Status: http.StatusBadRequest, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

func (r *Router) handleSetDeckyUseSteamGrid(w http.ResponseWriter, req *http.Request) error {
	var body struct {
		UseSteamGrid bool `json:"useSteamGrid"`
	}

	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return AppError{Status: http.StatusBadRequest, Message: "Invalid request body"}
	}

	if err := r.Config.SetDeckyUseSteamGrid(body.UseSteamGrid); err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

// handleAddPrefix adds a prefix path
func (r *Router) handleAddPrefix(w http.ResponseWriter, req *http.Request) error {
	var body struct {
		Path string `json:"path"`
	}

	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		return AppError{Status: http.StatusBadRequest, Message: "Invalid request body"}
	}

	if err := r.Config.AddPrefix(body.Path); err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

// handleRemovePrefix removes a prefix path
func (r *Router) handleRemovePrefix(w http.ResponseWriter, req *http.Request) error {
	indexStr := chi.URLParam(req, "index")
	index, err := strconv.Atoi(indexStr)
	if err != nil {
		return AppError{Status: http.StatusBadRequest, Message: "Invalid index"}
	}

	if err := r.Config.RemovePrefix(index); err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

// handleStartWatcher starts the watcher with the current configuration
func (r *Router) handleStartWatcher(w http.ResponseWriter, req *http.Request) error {
	if r.Watcher == nil {
		return AppError{Status: http.StatusInternalServerError, Message: "Watcher service is unavailable"}
	}

	if err := r.Watcher.Start(); err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

// handleStopWatcher stops the watcher if it is running
func (r *Router) handleStopWatcher(w http.ResponseWriter, req *http.Request) error {
	if r.Watcher != nil {
		r.Watcher.Stop()
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

// handleGetAllGames returns all cached games
func (r *Router) handleGetAllGames(w http.ResponseWriter, req *http.Request) error {
	query := req.URL.Query()
	if len(query["sort"]) > 1 {
		return AppError{Status: http.StatusBadRequest, Message: "only one library sort is supported"}
	}

	order := steam.LibrarySort(query.Get("sort"))
	switch order {
	case steam.LibrarySortNone:
		if query.Has("sort") {
			return AppError{Status: http.StatusBadRequest, Message: "unsupported library sort"}
		}
	case steam.LibrarySortNameAsc, steam.LibrarySortNameDesc, steam.LibrarySortLatestUnlock, steam.LibrarySortCompletionDesc:
	default:
		return AppError{Status: http.StatusBadRequest, Message: "unsupported library sort"}
	}

	library, err := r.Steam.LoadAllCachedGameData(order)
	if err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}

	if order == steam.LibrarySortNone {
		return JSON(w, http.StatusOK, library.Games)
	}

	return JSON(w, http.StatusOK, library)
}

// handleGetLibrarySyncStatus returns current library sync progress
func (r *Router) handleGetLibrarySyncStatus(w http.ResponseWriter, req *http.Request) error {
	if r.Steam == nil {
		return AppError{Status: http.StatusInternalServerError, Message: "Steam service is unavailable"}
	}

	return JSON(w, http.StatusOK, r.Steam.GetLibrarySyncStatus())
}

// handleRefreshGame refetches one cached game and returns the updated payload
func (r *Router) handleRefreshGame(w http.ResponseWriter, req *http.Request) error {
	id := strings.TrimSpace(chi.URLParam(req, "id"))
	if id == "" {
		return AppError{Status: http.StatusBadRequest, Message: "Missing game id"}
	}

	game, err := r.Steam.RefetchGameData(id)
	if err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, game)
}

// handleGetGlobalAchievementPercentages returns global achievement percentages
func (r *Router) handleGetGlobalAchievementPercentages(w http.ResponseWriter, req *http.Request) error {
	id := chi.URLParam(req, "id")

	percentages, err := r.Steam.GetGlobalAchievementPercentages(id)
	if err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, percentages)
}

// handleTestNotification sends a test notification
func (r *Router) handleTestNotification(w http.ResponseWriter, req *http.Request) error {
	if err := r.Notifier.TestNotification(); err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

// handleTestNotificationProgress sends a test progress notification
func (r *Router) handleTestNotificationProgress(w http.ResponseWriter, req *http.Request) error {
	if err := r.Notifier.TestNotificationProgress(); err != nil {
		return AppError{Status: http.StatusInternalServerError, Message: err.Error()}
	}

	return JSON(w, http.StatusOK, map[string]string{"status": "success"})
}

// handleNotifications serves as the SSE endpoint for real-time notifications.
func (r *Router) handleNotifications(w http.ResponseWriter, req *http.Request) {
	if _, ok := w.(http.Flusher); !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	// Set SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	clientID := fmt.Sprintf("sse-client-%d", time.Now().UnixNano())

	notifications := make(chan string, 100)

	// Register this client
	r.Notifier.RegisterClient(clientID, notifications)
	defer func() {
		r.Notifier.UnregisterClient(clientID)
		slog.Info("SSE client disconnected", "clientID", clientID)
	}()

	controller := http.NewResponseController(w)
	if err := writeSSE(w, controller, ": connected\n\n"); err != nil {
		slog.Warn("Failed to establish SSE connection", "clientID", clientID, "error", err)
		return
	}
	slog.Info("SSE client established", "clientID", clientID)

	heartbeat := time.NewTicker(sseHeartbeatInterval)
	defer heartbeat.Stop()

	for {
		select {
		case <-req.Context().Done():
			return
		case notification := <-notifications:
			if err := writeSSE(w, controller, fmt.Sprintf("data: %s\n\n", notification)); err != nil {
				slog.Warn("Failed to write SSE notification", "clientID", clientID, "error", err)
				return
			}
		case <-heartbeat.C:
			if err := writeSSE(w, controller, ": heartbeat\n\n"); err != nil {
				slog.Warn("Failed to write SSE heartbeat", "clientID", clientID, "error", err)
				return
			}
		}
	}
}

func writeSSE(w io.Writer, controller *http.ResponseController, event string) error {
	if _, err := io.WriteString(w, event); err != nil {
		return err
	}
	return controller.Flush()
}

func (r *Router) handleServeSteamGridPortrait(w http.ResponseWriter, req *http.Request) {
	shortcutAppID := chi.URLParam(req, "shortcutAppId")
	if _, err := strconv.ParseUint(shortcutAppID, 10, 32); err != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}

	portraitPath, err := decky.FindSteamGridPortrait(shortcutAppID)
	if err != nil {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}

	http.ServeFile(w, req, portraitPath)
}

// handleServeMedia serves local media files (game images, achievement icons, sounds)
func (r *Router) handleServeMedia(w http.ResponseWriter, req *http.Request) {
	// Get the wildcard path from chi
	relPath := chi.URLParam(req, "*")

	// Sanitize: clean the path to remove any ./ or ../ components
	relPath = filepath.Clean(relPath)

	// Prevent directory traversal attacks
	if strings.Contains(relPath, "..") {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	// Prevent directory listing
	if strings.HasSuffix(relPath, "/") || relPath == "" || relPath == "." {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	// Construct full path
	fullPath := filepath.Join(backend.DataDir, relPath)

	// Double-check the resolved path is within DataDir (defense in depth)
	absDataDir, _ := filepath.Abs(backend.DataDir)
	absFullPath, _ := filepath.Abs(fullPath)

	if !strings.HasPrefix(absFullPath, absDataDir) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	// Check if file exists and is not a directory
	info, err := os.Stat(fullPath)
	if os.IsNotExist(err) {
		http.Error(w, "Not Found", http.StatusNotFound)
		return
	}
	if info.IsDir() {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	// Serve the file
	http.ServeFile(w, req, fullPath)
}

func backupRequestError(err error) error {
	status := http.StatusInternalServerError
	if errors.Is(err, backups.ErrOperationRunning) {
		status = http.StatusConflict
	}

	return AppError{Status: status, Message: err.Error()}
}
