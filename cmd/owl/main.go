// Command owl runs the Owl Network Video Recorder server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ghoti-cat/owl/internal/api"
	"github.com/ghoti-cat/owl/internal/auth"
	"github.com/ghoti-cat/owl/internal/backup"
	"github.com/ghoti-cat/owl/internal/config"
	"github.com/ghoti-cat/owl/internal/detector"
	"github.com/ghoti-cat/owl/internal/media"
	"github.com/ghoti-cat/owl/internal/store"
	"github.com/ghoti-cat/owl/internal/telemetry"
)

const (
	housekeepingInterval = 1 * time.Minute
	httpShutdownTimeout  = 30 * time.Second
)

func main() {
	configPath := flag.String("config", "", "path to the TOML configuration file (default $OWL_CONFIG, ./owl.toml if present, or "+config.DefaultPath+")")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(logger)

	if err := serve(config.ResolvePath(*configPath)); err != nil {
		slog.Error("owl exited with error", "error", err)
		os.Exit(1)
	}
}

// serve runs the Owl server until SIGINT or SIGTERM.
func serve(configPath string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return run(ctx, stop, configPath, nil)
}

type readyCallback func(httpAddr, rtspAddr string)

func run(ctx context.Context, stopSignals context.CancelFunc, configPath string, onReady readyCallback) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	if err := ensureStorageDirs(cfg.Storage); err != nil {
		return err
	}

	st, err := store.Open(ctx, cfg.Storage.DatabasePath)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()

	if err := bootstrapStore(ctx, st, cfg); err != nil {
		return err
	}

	var srvPtr atomic.Pointer[api.Server]

	backupMgr := backup.NewManager(st, backup.Options{
		WorkerConcurrency: cfg.Backup.WorkerConcurrency,
		PollInterval:      cfg.Backup.PollInterval(),
		OnChange: func() {
			if s := srvPtr.Load(); s != nil {
				s.NotifyUpdate(api.TopicBackups, api.TopicRecordings, api.TopicOverview)
			}
		},
		Logger: slog.Default(),
	})
	backupCtx, cancelBackup := context.WithCancel(context.Background())
	defer cancelBackup()
	if err := backupMgr.Start(backupCtx); err != nil {
		return fmt.Errorf("start backup manager: %w", err)
	}
	defer backupMgr.Close()

	telemetrySampler := telemetry.NewSampler(2 * time.Second)
	telemetryCtx, cancelTelemetry := context.WithCancel(context.Background())
	defer cancelTelemetry()
	telemetrySampler.Start(telemetryCtx)
	defer telemetrySampler.Close()

	catalog := newStoreCatalog(st, backupMgr, &srvPtr)

	hub, err := newMediaHub(st, catalog, cfg, &srvPtr)
	if err != nil {
		return fmt.Errorf("create media hub: %w", err)
	}

	// Control hub lifecycle explicitly so graceful shutdown drains HTTP before
	// hub.Close() cuts and finalizes active segments, strictly before backupMgr.Close()
	// and st.Close().
	hubCtx, cancelHub := context.WithCancel(context.Background())
	defer cancelHub()
	if err := hub.Start(hubCtx); err != nil {
		return fmt.Errorf("start media hub: %w", err)
	}
	defer func() { _ = hub.Close() }()

	detectorSvc := detector.NewService(detector.Options{
		Enabled:       cfg.Detector.Enabled,
		Backend:       cfg.Detector.Backend,
		PythonBinary:  cfg.Detector.PythonBinary,
		ScriptPath:    resolveDetectorScriptPath(cfg.Detector.ScriptPath),
		Endpoint:      cfg.Detector.Endpoint,
		ModelPath:     cfg.Detector.ModelPath,
		CacheDir:      cfg.Detector.CacheDir,
		Device:        cfg.Detector.Device,
		SampleFPS:     cfg.Detector.SampleFPS,
		MinConfidence: cfg.Detector.MinConfidence,
		MotionGated:   cfg.Detector.MotionGated,
		Labels:        cfg.Detector.Labels,
		EventCooldown: cfg.Detector.EventCooldown(),
		FetchFrame: func(fetchCtx context.Context, cameraID string) ([]byte, error) {
			return hub.CaptureSnapshot(fetchCtx, cameraID, true)
		},
		OnDetection: func(cameraID, primaryLabel, summary string, annotatedJPEG []byte, detections []detector.Detection) {
			if s := srvPtr.Load(); s != nil {
				s.HandleDetectionEvent(cameraID, primaryLabel, summary, annotatedJPEG, detections)
			}
		},
		Logger: slog.Default(),
	})
	detectorCtx, cancelDetector := context.WithCancel(context.Background())
	defer cancelDetector()
	defer func() { _ = detectorSvc.Close() }()

	srv := api.New(st, hub, *cfg, api.Options{
		BackupManager:    backupMgr,
		DetectorService:  detectorSvc,
		TelemetrySampler: telemetrySampler,
		Logger:           slog.Default(),
	})
	srvPtr.Store(srv)
	defer srv.Close()

	if err := detectorSvc.Start(detectorCtx); err != nil {
		slog.Warn("start detector service failed; continuing without AI detection", "error", err)
	}

	if err := srv.SyncAllCameras(ctx); err != nil {
		return fmt.Errorf("sync cameras: %w", err)
	}

	housekeepCtx, stopHousekeep := context.WithCancel(context.Background())
	housekeepDone := make(chan struct{})
	go func() {
		defer close(housekeepDone)
		runHousekeepingLoop(housekeepCtx, st, srv, cfg)
	}()

	ln, err := net.Listen("tcp", cfg.Server.ListenAddr)
	if err != nil {
		stopHousekeep()
		<-housekeepDone
		return fmt.Errorf("listen %s: %w", cfg.Server.ListenAddr, err)
	}

	// No WriteTimeout so long-lived chunked fMP4 /live.mp4 streams are never cut off.
	httpServer := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	errc := make(chan error, 1)
	go func() {
		slog.Info("owl listening",
			"addr", ln.Addr().String(),
			"rtsp_relay_enabled", cfg.Server.RTSPRelayEnabled,
			"rtsp_addr", hub.RTSPRelayAddr(),
		)
		if onReady != nil {
			onReady(ln.Addr().String(), hub.RTSPRelayAddr())
		}
		errc <- httpServer.Serve(ln)
	}()

	var serveErr error
	select {
	case err := <-errc:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr = fmt.Errorf("http server: %w", err)
		}
	case <-ctx.Done():
		if stopSignals != nil {
			stopSignals()
		}
		slog.Info("shutting down owl")
	}

	// 1. Stop periodic housekeeping, AI detector, and cancel active live streams & event watchers.
	stopHousekeep()
	<-housekeepDone
	detErr := detectorSvc.Close()
	srv.Close()

	// 2. Drain HTTP server connections cleanly.
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), httpShutdownTimeout)
	defer cancelShutdown()
	shutdownErr := httpServer.Shutdown(shutdownCtx)

	// 3. Stop all camera pipelines, flush/fsync active segments, and finalize SQLite rows
	//    (enqueuing remote backups for newly finalized segments).
	hubErr := hub.Close()

	// 4. Stop remote backup workers cleanly BEFORE deferred st.Close() executes.
	backupMgr.Close()

	return errors.Join(serveErr, detErr, shutdownErr, hubErr)
}

func newStoreCatalog(st *store.Store, backupMgr *backup.Manager, srvPtr *atomic.Pointer[api.Server]) *api.StoreCatalog {
	catalog := api.NewStoreCatalog(st, backupMgr, func() {
		if s := srvPtr.Load(); s != nil {
			s.NotifyUpdate(api.TopicRecordings, api.TopicStorage, api.TopicOverview)
			s.TriggerAutoPrune()
		}
	})
	catalog.SetOnStarted(func() {
		if s := srvPtr.Load(); s != nil {
			s.NotifyUpdate(api.TopicRecordings, api.TopicEvents, api.TopicStorage, api.TopicOverview)
		}
	})
	return catalog
}

func newMediaHub(st *store.Store, catalog media.Catalog, cfg *config.Config, srvPtr *atomic.Pointer[api.Server]) (*media.Hub, error) {
	return media.NewHub(catalog, media.HubOptions{
		RecordingsDir:     cfg.Storage.RecordingsDir,
		SegmentDuration:   cfg.Storage.SegmentDuration(),
		RTSPRelayEnabled:  cfg.Server.RTSPRelayEnabled,
		RTSPListenAddr:    cfg.Server.RTSPListenAddr,
		RTSPAuthenticator: rtspAuthenticator(st),
		FFmpegBinary:      cfg.Media.FFmpegBinary,
		FFprobeBinary:     cfg.Media.FFprobeBinary,
		HWAccel:           cfg.Media.HWAccel,
		VAAPIDevice:       cfg.Media.VAAPIDevice,
		SnapshotCacheTTL:  cfg.Media.SnapshotCacheTTL(),
		ReconnectMaxDelay: cfg.Media.ReconnectMaxDelay(),
		OnStateChange: func(cameraID string) {
			if s := srvPtr.Load(); s != nil {
				s.NotifyCameraStateChange(cameraID)
			}
		},
		OnStoragePressure: func() {
			if s := srvPtr.Load(); s != nil {
				s.TriggerAutoPrune()
			}
		},
		Logger: slog.Default(),
	})
}

func resolveDetectorScriptPath(configured string) string {
	path := strings.TrimSpace(configured)
	if path != "" {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	const localFallback = "./tools/owl-detector/owl_detector.py"
	if path == "" || path == "/usr/local/share/owl/owl_detector.py" {
		if _, err := os.Stat(localFallback); err == nil {
			return localFallback
		}
	}
	return path
}

func ensureStorageDirs(st config.StorageConfig) error {
	for _, dir := range []string{st.RecordingsDir, st.SnapshotsDir} {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("create storage dir %s: %w", dir, err)
		}
	}
	return nil
}

func bootstrapStore(ctx context.Context, st *store.Store, cfg *config.Config) error {
	if err := st.SeedSystemSettingsDefaults(ctx, store.SystemSettings{
		MinFreeBytes:                cfg.Storage.MinFreeBytes,
		MinFreePercent:              cfg.Storage.MinFreePercent,
		MaxStorageBytes:             cfg.Storage.MaxStorageBytes,
		DefaultRetentionDays:        cfg.Storage.DefaultRetentionDays,
		EventSnapshotMinIntervalSec: cfg.Storage.EventSnapshotMinIntervalSec,
	}); err != nil {
		return fmt.Errorf("seed system settings defaults: %w", err)
	}

	recovered, corrupted, err := st.RecoverInterruptedRecordings(ctx)
	if err != nil {
		return fmt.Errorf("recover interrupted recordings: %w", err)
	}
	if recovered > 0 || corrupted > 0 {
		slog.Info("recovered interrupted recording segments on startup",
			"recovered", recovered,
			"corrupted", corrupted,
		)
	}

	adminUser, generatedPW, err := st.EnsureBootstrapAdmin(
		ctx,
		cfg.Auth.BootstrapAdminUsername,
		cfg.Auth.BootstrapAdminPassword,
		auth.HashPassword,
	)
	if err != nil {
		return fmt.Errorf("bootstrap admin user: %w", err)
	}
	if generatedPW != "" {
		slog.Warn("generated bootstrap local admin password; store it now, it is shown only once",
			"username", adminUser.Username,
			"password", generatedPW,
		)
	}

	createdKey, err := st.EnsureBootstrapAPIKey(ctx, cfg.Auth.BootstrapAPIKey)
	if err != nil {
		return fmt.Errorf("bootstrap API key: %w", err)
	}
	if createdKey {
		slog.Info("registered configured bootstrap admin API key")
	}
	return nil
}

func rtspAuthenticator(st *store.Store) func(username, password, streamPath string) bool {
	return func(username, password, _ string) bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Accept any valid owl_ API key supplied as the RTSP password, username,
		// or ?api_key= query token (forwarded via password by the relay server).
		if store.IsAPIKeyToken(password) {
			if _, err := st.AuthenticateAPIKey(ctx, password); err == nil {
				return true
			}
		}
		if store.IsAPIKeyToken(username) {
			if _, err := st.AuthenticateAPIKey(ctx, username); err == nil {
				return true
			}
		}

		// Accept active local user credentials.
		username = strings.TrimSpace(username)
		if username == "" || password == "" {
			return false
		}
		u, err := st.GetUserByUsername(ctx, username)
		if err != nil || u.Disabled || u.AuthProvider != store.ProviderLocal {
			return false
		}
		return auth.VerifyPassword(password, u.PasswordHash)
	}
}

func runHousekeepingLoop(ctx context.Context, st *store.Store, srv *api.Server, cfg *config.Config) {
	ticker := time.NewTicker(housekeepingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runHousekeepingPass(ctx, st, srv, cfg)
		}
	}
}

func runHousekeepingPass(ctx context.Context, st *store.Store, srv *api.Server, cfg *config.Config) {
	if deleted, reclaimed, err := srv.PruneStorage(ctx); err != nil {
		slog.Warn("periodic storage prune failed", "error", err)
	} else if deleted > 0 {
		slog.Info("periodic storage prune completed", "deleted_segments", deleted, "reclaimed_bytes", reclaimed)
	}

	now := time.Now().UTC()
	if n, err := st.PruneExpiredSessions(ctx, now); err != nil {
		slog.Warn("prune expired sessions failed", "error", err)
	} else if n > 0 {
		slog.Debug("pruned expired sessions", "count", n)
	}

	if n, err := st.PruneLogs(ctx, now.Add(-cfg.Storage.LogRetention())); err != nil {
		slog.Warn("prune audit logs failed", "error", err)
	} else if n > 0 {
		slog.Debug("pruned old audit logs", "count", n)
	}
}
