package backup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/ghoti-cat/owl/internal/store"
)

const (
	defaultWorkerConcurrency = 2
	defaultPollInterval      = 15 * time.Second
	defaultMaxAttempts       = 5
	defaultBaseRetryDelay    = 30 * time.Second
	maxRetryDelay            = 30 * time.Minute
	testTargetTimeout        = 15 * time.Second
)

// Options configures the background remote backup manager.
type Options struct {
	WorkerConcurrency    int
	PollInterval         time.Duration
	MaxAttempts          int
	BaseRetryDelay       time.Duration
	HTTPClient           *http.Client
	S3MultipartThreshold int64
	S3PartSize           int64
	OnChange             func()
	Logger               *slog.Logger
}

// Manager runs upload-only background backup workers for S3 and Octopus targets.
type Manager struct {
	store          *store.Store
	concurrency    int
	pollInterval   time.Duration
	maxAttempts    int
	baseRetryDelay time.Duration
	httpClient     *http.Client
	s3Opts         s3UploadOptions
	onChange       func()
	logger         *slog.Logger
	now            func() time.Time

	notifyCh chan struct{}

	mu      sync.Mutex
	started bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// NewManager constructs a backup Manager with sane defaults for unset options.
func NewManager(st *store.Store, opts Options) *Manager {
	if opts.WorkerConcurrency <= 0 {
		opts.WorkerConcurrency = defaultWorkerConcurrency
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = defaultPollInterval
	}
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = defaultMaxAttempts
	}
	if opts.BaseRetryDelay <= 0 {
		opts.BaseRetryDelay = defaultBaseRetryDelay
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = defaultHTTPClient()
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Manager{
		store:          st,
		concurrency:    opts.WorkerConcurrency,
		pollInterval:   opts.PollInterval,
		maxAttempts:    opts.MaxAttempts,
		baseRetryDelay: opts.BaseRetryDelay,
		httpClient:     opts.HTTPClient,
		s3Opts: s3UploadOptions{
			multipartThreshold: opts.S3MultipartThreshold,
			partSize:           opts.S3PartSize,
		}.resolved(),
		onChange: opts.OnChange,
		logger:   opts.Logger,
		now:      func() time.Time { return time.Now().UTC() },
		notifyCh: make(chan struct{}, 1),
	}
}

func defaultHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   15 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			MaxIdleConns:          16,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   15 * time.Second,
			ExpectContinueTimeout: 2 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
		},
	}
}

// Start recovers interrupted uploading jobs and launches the background worker pool.
func (m *Manager) Start(ctx context.Context) error {
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return nil
	}
	if recovered, err := m.store.RecoverInterruptedBackups(ctx); err != nil {
		m.mu.Unlock()
		return fmt.Errorf("recover interrupted backup jobs: %w", err)
	} else if recovered > 0 {
		m.logger.Info("recovered interrupted backup jobs", "count", recovered)
		defer m.notifyChange()
	}

	runCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	m.started = true

	jobCh := make(chan store.ClaimedBackupJob, m.concurrency)
	for range m.concurrency {
		m.wg.Go(func() {
			m.workerLoop(runCtx, jobCh)
		})
	}

	m.wg.Go(func() {
		defer close(jobCh)
		m.dispatchLoop(runCtx, jobCh)
	})
	m.mu.Unlock()

	m.Notify()
	return nil
}

// Close cancels background backup workers and waits for in-flight work to exit.
func (m *Manager) Close() {
	m.mu.Lock()
	if !m.started {
		m.mu.Unlock()
		return
	}
	cancel := m.cancel
	m.started = false
	m.cancel = nil
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
}

// Notify wakes the dispatcher immediately to claim newly enqueued or retried jobs.
func (m *Manager) Notify() {
	select {
	case m.notifyCh <- struct{}{}:
	default:
	}
}

// EnqueueRecording enqueues backup jobs for recordingID and wakes workers if any were added.
func (m *Manager) EnqueueRecording(ctx context.Context, recordingID string) (int, error) {
	n, err := m.store.EnqueueRecordingBackups(ctx, recordingID)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		m.Notify()
		m.notifyChange()
	}
	return n, nil
}

func (m *Manager) notifyChange() {
	if m.onChange != nil {
		m.onChange()
	}
}

// TestTarget tests connectivity and credentials for an S3 or Octopus backup target.
func (m *Manager) TestTarget(ctx context.Context, target store.BackupTarget) error {
	testCtx, cancel := context.WithTimeout(ctx, testTargetTimeout)
	defer cancel()

	switch target.Type {
	case store.BackupTypeS3:
		return TestS3Target(testCtx, target, m.httpClient)
	case store.BackupTypeOctopus:
		return TestOctopusTarget(testCtx, target, m.httpClient)
	default:
		return fmt.Errorf("unsupported backup target type %q", target.Type)
	}
}

func (m *Manager) dispatchLoop(ctx context.Context, jobCh chan<- store.ClaimedBackupJob) {
	ticker := time.NewTicker(m.pollInterval)
	defer ticker.Stop()

	for {
		m.claimAndDispatch(ctx, jobCh)
		select {
		case <-ctx.Done():
			return
		case <-m.notifyCh:
		case <-ticker.C:
		}
	}
}

func (m *Manager) claimAndDispatch(ctx context.Context, jobCh chan<- store.ClaimedBackupJob) {
	for {
		if ctx.Err() != nil {
			return
		}
		claimed, err := m.store.ClaimDueBackupJobs(ctx, m.now(), m.concurrency)
		if err != nil {
			if ctx.Err() == nil {
				m.logger.Error("claim due backup jobs failed", "error", err)
			}
			return
		}
		if len(claimed) == 0 {
			return
		}
		m.notifyChange()
		for _, item := range claimed {
			select {
			case jobCh <- item:
			case <-ctx.Done():
				return
			}
		}
		if len(claimed) < m.concurrency {
			return
		}
	}
}

func (m *Manager) workerLoop(ctx context.Context, jobCh <-chan store.ClaimedBackupJob) {
	for item := range jobCh {
		if ctx.Err() != nil {
			return
		}
		m.processJob(ctx, item)
	}
}

func (m *Manager) processJob(ctx context.Context, item store.ClaimedBackupJob) {
	var (
		sizeBytes int64
		err       error
	)
	switch item.Target.Type {
	case store.BackupTypeS3:
		sizeBytes, err = uploadFileS3(ctx, item.Target, item.Job.LocalPath, item.Job.RemoteKey, m.httpClient, m.s3Opts)
	case store.BackupTypeOctopus:
		sizeBytes, err = uploadFileOctopus(ctx, item.Target, item.Job.LocalPath, item.Job.RemoteKey, m.httpClient)
	default:
		err = fmt.Errorf("unsupported backup target type %q", item.Target.Type)
	}

	if err == nil {
		if cErr := m.store.CompleteBackupJob(context.WithoutCancel(ctx), item.Job.ID, sizeBytes); cErr != nil {
			m.logger.Error("complete backup job failed", "job_id", item.Job.ID, "error", cErr)
		} else {
			m.notifyChange()
		}
		return
	}

	if ctx.Err() != nil {
		// Interrupted by shutdown; RecoverInterruptedBackups will reset to pending on next boot.
		return
	}

	errMsg := err.Error()
	var nextAttempt *time.Time
	if errors.Is(err, os.ErrNotExist) {
		errMsg = "local recording file no longer exists (pruned)"
	} else {
		attempts := item.Job.Attempts + 1
		if attempts < m.maxAttempts {
			delay := min(m.baseRetryDelay<<(attempts-1), maxRetryDelay)
			t := m.now().Add(delay)
			nextAttempt = &t
		}
	}

	if fErr := m.store.FailBackupJob(context.WithoutCancel(ctx), item.Job.ID, errMsg, nextAttempt); fErr != nil {
		m.logger.Error("fail backup job update failed", "job_id", item.Job.ID, "error", fErr)
		return
	}
	m.notifyChange()
	m.logger.Warn("backup upload failed",
		"job_id", item.Job.ID,
		"target", item.Target.Name,
		"remote_key", item.Job.RemoteKey,
		"attempt", item.Job.Attempts+1,
		"error", errMsg,
	)
}
