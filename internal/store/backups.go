package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/ghoti-cat/owl/internal/httputil"
	"github.com/google/uuid"
)

const (
	defaultBackupPrefix   = "owl"
	defaultBackupJobLimit = 200
	maxBackupJobLimit     = 1000
	defaultBackupClaimLim = 10
)

const backupTargetSelectCols = `id, name, type, enabled, endpoint, prefix,
	s3_region, s3_bucket, s3_access_key, s3_secret_key, s3_use_path_style,
	octopus_pool, octopus_api_key, uploaded_count, uploaded_bytes, created_at, updated_at`

const recordingBackupSelectJoin = `SELECT
	rb.id, rb.recording_id, c.name, rb.target_id, t.name, t.type,
	r.path, rb.remote_key, rb.status, rb.attempts, rb.size_bytes,
	rb.last_error, rb.next_attempt_at, rb.uploaded_at, rb.created_at, rb.updated_at
FROM recording_backups rb
JOIN recordings r ON r.id = rb.recording_id
JOIN cameras c ON c.id = r.camera_id
JOIN backup_targets t ON t.id = rb.target_id`

// NormalizeBackupPrefix cleans a remote key prefix, defaulting to "owl" when empty.
func NormalizeBackupPrefix(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.ReplaceAll(trimmed, `\`, "/")
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return defaultBackupPrefix, nil
	}
	parts := strings.Split(trimmed, "/")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", fmt.Errorf("%w: backup prefix cannot contain '..'", ErrInvalid)
		}
		clean = append(clean, p)
	}
	if len(clean) == 0 {
		return defaultBackupPrefix, nil
	}
	return strings.Join(clean, "/"), nil
}

func isValidBackupType(typ string) bool {
	return typ == BackupTypeS3 || typ == BackupTypeOctopus
}

func isValidBackupStatus(status string) bool {
	switch status {
	case BackupStatusPending, BackupStatusUploading, BackupStatusSucceeded, BackupStatusFailed:
		return true
	default:
		return false
	}
}

func validateBackupTarget(t *BackupTarget) error {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" {
		return fmt.Errorf("%w: backup target name is required", ErrInvalid)
	}
	t.Type = strings.TrimSpace(strings.ToLower(t.Type))
	if !isValidBackupType(t.Type) {
		return fmt.Errorf("%w: backup target type %q", ErrInvalid, t.Type)
	}
	t.Endpoint = strings.TrimRight(strings.TrimSpace(t.Endpoint), "/")
	if err := validateTargetEndpoint(t.Endpoint, t.Type); err != nil {
		return err
	}
	prefix, err := NormalizeBackupPrefix(t.Prefix)
	if err != nil {
		return err
	}
	t.Prefix = prefix

	switch t.Type {
	case BackupTypeS3:
		t.S3Region = strings.TrimSpace(t.S3Region)
		if t.S3Region == "" {
			t.S3Region = "us-east-1"
		}
		t.S3Bucket = strings.TrimSpace(t.S3Bucket)
		t.S3AccessKey = strings.TrimSpace(t.S3AccessKey)
		t.S3SecretKey = strings.TrimSpace(t.S3SecretKey)
		if t.S3Bucket == "" {
			return fmt.Errorf("%w: s3_bucket is required", ErrInvalid)
		}
		if t.S3AccessKey == "" {
			return fmt.Errorf("%w: s3_access_key is required", ErrInvalid)
		}
		if t.S3SecretKey == "" {
			return fmt.Errorf("%w: s3_secret_key is required", ErrInvalid)
		}
		t.OctopusPool = ""
		t.OctopusAPIKey = ""
	case BackupTypeOctopus:
		t.OctopusPool = strings.TrimSpace(t.OctopusPool)
		t.OctopusAPIKey = strings.TrimSpace(t.OctopusAPIKey)
		if t.OctopusPool == "" {
			return fmt.Errorf("%w: octopus_pool is required", ErrInvalid)
		}
		if t.OctopusAPIKey == "" {
			return fmt.Errorf("%w: octopus_api_key is required", ErrInvalid)
		}
		t.S3Region = ""
		t.S3Bucket = ""
		t.S3AccessKey = ""
		t.S3SecretKey = ""
		t.S3UsePathStyle = false
	}
	t.HasSecret = t.S3SecretKey != "" || t.OctopusAPIKey != ""
	return nil
}

func validateTargetEndpoint(raw, targetType string) error {
	if raw == "" {
		return fmt.Errorf("%w: endpoint is required", ErrInvalid)
	}
	if err := httputil.ValidateHTTPURL(raw); err != nil {
		return fmt.Errorf("%w: endpoint must be a valid http or https URL", ErrInvalid)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: endpoint must be a valid http or https URL", ErrInvalid)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%w: endpoint must not include a query or fragment", ErrInvalid)
	}
	if targetType == BackupTypeS3 && u.Path != "" {
		return fmt.Errorf("%w: s3 endpoint must not include a URL path", ErrInvalid)
	}
	return nil
}

func scanBackupTarget(row interface{ Scan(...any) error }) (BackupTarget, error) {
	var t BackupTarget
	var enabled, pathStyle int
	var created, updated int64
	if err := row.Scan(
		&t.ID, &t.Name, &t.Type, &enabled, &t.Endpoint, &t.Prefix,
		&t.S3Region, &t.S3Bucket, &t.S3AccessKey, &t.S3SecretKey, &pathStyle,
		&t.OctopusPool, &t.OctopusAPIKey, &t.UploadedCount, &t.UploadedBytes,
		&created, &updated,
	); err != nil {
		return BackupTarget{}, err
	}
	t.Enabled = enabled != 0
	t.S3UsePathStyle = pathStyle != 0
	t.HasSecret = t.S3SecretKey != "" || t.OctopusAPIKey != ""
	t.CreatedAt = fromNanos(created)
	t.UpdatedAt = fromNanos(updated)
	return t, nil
}

func scanRecordingBackup(row interface{ Scan(...any) error }) (RecordingBackup, error) {
	var jb RecordingBackup
	var nextAt, uploadedAt sql.NullInt64
	var created, updated int64
	if err := row.Scan(
		&jb.ID, &jb.RecordingID, &jb.CameraName, &jb.TargetID, &jb.TargetName, &jb.TargetType,
		&jb.LocalPath, &jb.RemoteKey, &jb.Status, &jb.Attempts, &jb.SizeBytes,
		&jb.LastError, &nextAt, &uploadedAt, &created, &updated,
	); err != nil {
		return RecordingBackup{}, err
	}
	jb.NextAttemptAt = fromNullNanos(nextAt)
	jb.UploadedAt = fromNullNanos(uploadedAt)
	jb.CreatedAt = fromNanos(created)
	jb.UpdatedAt = fromNanos(updated)
	return jb, nil
}

func getBackupTarget(ctx context.Context, q querier, id string) (BackupTarget, error) {
	t, err := scanBackupTarget(q.QueryRowContext(ctx,
		`SELECT `+backupTargetSelectCols+` FROM backup_targets WHERE id = ?`, id,
	))
	if err != nil {
		return BackupTarget{}, notFound(err, "backup target "+id)
	}
	return t, nil
}

// CreateBackupTarget creates a new S3 or Octopus remote backup destination.
func (s *Store) CreateBackupTarget(ctx context.Context, in BackupTargetInput) (BackupTarget, error) {
	t := BackupTarget{
		ID:             uuid.NewString(),
		Name:           in.Name,
		Type:           in.Type,
		Enabled:        boolDefault(in.Enabled, true),
		Endpoint:       in.Endpoint,
		Prefix:         in.Prefix,
		S3Region:       in.S3Region,
		S3Bucket:       in.S3Bucket,
		S3AccessKey:    in.S3AccessKey,
		S3SecretKey:    in.S3SecretKey,
		S3UsePathStyle: in.S3UsePathStyle,
		OctopusPool:    in.OctopusPool,
		OctopusAPIKey:  in.OctopusAPIKey,
	}
	if err := validateBackupTarget(&t); err != nil {
		return BackupTarget{}, err
	}

	var created BackupTarget
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var dup int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM backup_targets WHERE LOWER(name) = LOWER(?)`, t.Name,
		).Scan(&dup); err != nil {
			return err
		}
		if dup > 0 {
			return fmt.Errorf("%w: backup target %q already exists", ErrConflict, t.Name)
		}
		now := toNanos(s.now())
		_, err := tx.ExecContext(ctx,
			`INSERT INTO backup_targets (
				id, name, type, enabled, endpoint, prefix,
				s3_region, s3_bucket, s3_access_key, s3_secret_key, s3_use_path_style,
				octopus_pool, octopus_api_key, uploaded_count, uploaded_bytes, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?)`,
			t.ID, t.Name, t.Type, boolInt(t.Enabled), t.Endpoint, t.Prefix,
			t.S3Region, t.S3Bucket, t.S3AccessKey, t.S3SecretKey, boolInt(t.S3UsePathStyle),
			t.OctopusPool, t.OctopusAPIKey, now, now,
		)
		if err != nil {
			return fmt.Errorf("insert backup target: %w", err)
		}
		created, err = getBackupTarget(ctx, tx, t.ID)
		return err
	})
	return created, err
}

// GetBackupTarget returns one remote backup target by ID.
func (s *Store) GetBackupTarget(ctx context.Context, id string) (BackupTarget, error) {
	return getBackupTarget(ctx, s.db, strings.TrimSpace(id))
}

// ListBackupTargets returns all configured backup targets ordered by creation time.
func (s *Store) ListBackupTargets(ctx context.Context) ([]BackupTarget, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+backupTargetSelectCols+` FROM backup_targets ORDER BY created_at ASC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(rows)

	targets := []BackupTarget{}
	for rows.Next() {
		t, err := scanBackupTarget(rows)
		if err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

// UpdateBackupTarget applies partial updates to a backup target. Passing a nil
// or empty secret preserves the previously stored secret.
func (s *Store) UpdateBackupTarget(ctx context.Context, id string, upd BackupTargetUpdate) (BackupTarget, error) {
	var updated BackupTarget
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		t, err := getBackupTarget(ctx, tx, strings.TrimSpace(id))
		if err != nil {
			return err
		}
		applyPtr(&t.Name, upd.Name)
		applyPtr(&t.Enabled, upd.Enabled)
		applyPtr(&t.Endpoint, upd.Endpoint)
		applyPtr(&t.Prefix, upd.Prefix)
		applyPtr(&t.S3Region, upd.S3Region)
		applyPtr(&t.S3Bucket, upd.S3Bucket)
		applyPtr(&t.S3AccessKey, upd.S3AccessKey)
		if upd.S3SecretKey != nil && strings.TrimSpace(*upd.S3SecretKey) != "" {
			t.S3SecretKey = *upd.S3SecretKey
		}
		applyPtr(&t.S3UsePathStyle, upd.S3UsePathStyle)
		applyPtr(&t.OctopusPool, upd.OctopusPool)
		if upd.OctopusAPIKey != nil && strings.TrimSpace(*upd.OctopusAPIKey) != "" {
			t.OctopusAPIKey = *upd.OctopusAPIKey
		}

		if err := validateBackupTarget(&t); err != nil {
			return err
		}
		var dup int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM backup_targets WHERE LOWER(name) = LOWER(?) AND id != ?`, t.Name, t.ID,
		).Scan(&dup); err != nil {
			return err
		}
		if dup > 0 {
			return fmt.Errorf("%w: backup target %q already exists", ErrConflict, t.Name)
		}

		_, err = tx.ExecContext(ctx,
			`UPDATE backup_targets SET
				name = ?, enabled = ?, endpoint = ?, prefix = ?,
				s3_region = ?, s3_bucket = ?, s3_access_key = ?, s3_secret_key = ?, s3_use_path_style = ?,
				octopus_pool = ?, octopus_api_key = ?, updated_at = ?
			WHERE id = ?`,
			t.Name, boolInt(t.Enabled), t.Endpoint, t.Prefix,
			t.S3Region, t.S3Bucket, t.S3AccessKey, t.S3SecretKey, boolInt(t.S3UsePathStyle),
			t.OctopusPool, t.OctopusAPIKey, toNanos(s.now()), t.ID,
		)
		if err != nil {
			return fmt.Errorf("update backup target: %w", err)
		}
		updated, err = getBackupTarget(ctx, tx, t.ID)
		return err
	})
	return updated, err
}

// DeleteBackupTarget removes a backup target and cascades deletion to its queue rows.
func (s *Store) DeleteBackupTarget(ctx context.Context, id string) error {
	return s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		t, err := getBackupTarget(ctx, tx, strings.TrimSpace(id))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM backup_targets WHERE id = ?`, t.ID)
		return err
	})
}

// EnqueueRecordingBackups enqueues pending backup upload jobs for recordingID
// honoring its camera's backup_mode (inherit / disabled / custom target IDs).
// Events and event screenshots are never enqueued for remote backup.
func (s *Store) EnqueueRecordingBackups(ctx context.Context, recordingID string) (int, error) {
	var enqueued int
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		n, err := s.enqueueRecordingBackupsTx(ctx, tx, recordingID)
		if err != nil {
			return err
		}
		enqueued = n
		return nil
	})
	return enqueued, err
}

type backupTargetRef struct {
	id     string
	prefix string
}

func selectBackupTargetsForCameraTx(ctx context.Context, tx *sql.Tx, backupMode, backupTargetIDsJSON string) ([]backupTargetRef, error) {
	var allowedTargets map[string]struct{}
	if backupMode == BackupModeCustom {
		ids := unmarshalStringSlice(backupTargetIDsJSON)
		if len(ids) == 0 {
			return nil, nil
		}
		allowedTargets = make(map[string]struct{}, len(ids))
		for _, id := range ids {
			allowedTargets[id] = struct{}{}
		}
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT id, prefix FROM backup_targets WHERE enabled = 1 ORDER BY created_at ASC, id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(rows)

	var targets []backupTargetRef
	for rows.Next() {
		var tr backupTargetRef
		if err := rows.Scan(&tr.id, &tr.prefix); err != nil {
			return nil, err
		}
		if allowedTargets != nil {
			if _, ok := allowedTargets[tr.id]; !ok {
				continue
			}
		}
		targets = append(targets, tr)
	}
	return targets, rows.Err()
}

func (s *Store) enqueueRecordingBackupsTx(ctx context.Context, tx *sql.Tx, recordingID string) (int, error) {
	var (
		recPath             string
		startedNanos        int64
		sizeBytes           int64
		camSlug             string
		backupEnabled       int
		backupMode          string
		backupTargetIDsJSON string
	)
	err := tx.QueryRowContext(ctx, `
		SELECT r.path, r.started_at, r.size_bytes, c.slug, c.backup_enabled, c.backup_mode, c.backup_target_ids_json
		FROM recordings r
		JOIN cameras c ON c.id = r.camera_id
		WHERE r.id = ?`, strings.TrimSpace(recordingID),
	).Scan(&recPath, &startedNanos, &sizeBytes, &camSlug, &backupEnabled, &backupMode, &backupTargetIDsJSON)
	if err != nil {
		return 0, notFound(err, "recording "+recordingID)
	}
	backupMode = strings.TrimSpace(strings.ToLower(backupMode))
	if backupMode == BackupModeDisabled || backupEnabled == 0 {
		return 0, nil
	}

	targets, err := selectBackupTargetsForCameraTx(ctx, tx, backupMode, backupTargetIDsJSON)
	if err != nil || len(targets) == 0 {
		return 0, err
	}

	base := filepath.Base(recPath)
	if base == "" || base == "." || base == "/" {
		base = recordingID + ".mp4"
	}
	datePart := fromNanos(startedNanos).UTC().Format("2006-01-02")
	now := toNanos(s.now())

	var enqueued int
	for _, tr := range targets {
		remoteKey := path.Join(tr.prefix, camSlug, datePart, base)
		res, err := tx.ExecContext(ctx,
			`INSERT INTO recording_backups (
				id, recording_id, target_id, remote_key, status, attempts,
				size_bytes, last_error, next_attempt_at, uploaded_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, 0, ?, '', NULL, NULL, ?, ?)
			ON CONFLICT(recording_id, target_id) DO NOTHING`,
			uuid.NewString(), recordingID, tr.id, remoteKey, BackupStatusPending,
			sizeBytes, now, now,
		)
		if err != nil {
			return 0, fmt.Errorf("enqueue recording backup: %w", err)
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 {
			enqueued += int(n)
		}
	}
	return enqueued, nil
}

// RecoverInterruptedBackups resets any in-flight 'uploading' jobs back to
// 'pending' on startup after a crash or restart.
func (s *Store) RecoverInterruptedBackups(ctx context.Context) (int, error) {
	var recovered int
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE recording_backups SET status = ?, updated_at = ? WHERE status = ?`,
			BackupStatusPending, toNanos(s.now()), BackupStatusUploading,
		)
		if err != nil {
			return fmt.Errorf("recover interrupted backups: %w", err)
		}
		if n, err := res.RowsAffected(); err == nil {
			recovered = int(n)
		}
		return nil
	})
	return recovered, err
}

// ClaimDueBackupJobs atomically marks up to limit due 'pending' or retryable
// 'failed' backup jobs as 'uploading' and returns them with full target details.
func (s *Store) ClaimDueBackupJobs(ctx context.Context, now time.Time, limit int) ([]ClaimedBackupJob, error) {
	if limit <= 0 {
		limit = defaultBackupClaimLim
	}
	if now.IsZero() {
		now = s.now()
	}
	nowNanos := toNanos(now)

	var claimed []ClaimedBackupJob
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		ids, err := queryStrings(ctx, tx, `
			SELECT rb.id
			FROM recording_backups rb
			JOIN backup_targets t ON t.id = rb.target_id
			WHERE t.enabled = 1
			  AND (
				(rb.status = ? AND (rb.next_attempt_at IS NULL OR rb.next_attempt_at <= ?))
				OR (rb.status = ? AND rb.next_attempt_at IS NOT NULL AND rb.next_attempt_at <= ?)
			  )
			ORDER BY COALESCE(rb.next_attempt_at, rb.created_at) ASC, rb.created_at ASC, t.name ASC, rb.id ASC
			LIMIT ?`,
			BackupStatusPending, nowNanos, BackupStatusFailed, nowNanos, limit,
		)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			claimed = []ClaimedBackupJob{}
			return nil
		}

		claimed = make([]ClaimedBackupJob, 0, len(ids))
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx,
				`UPDATE recording_backups SET status = ?, updated_at = ? WHERE id = ?`,
				BackupStatusUploading, nowNanos, id,
			); err != nil {
				return fmt.Errorf("mark backup job uploading: %w", err)
			}
			job, err := scanRecordingBackup(tx.QueryRowContext(ctx, recordingBackupSelectJoin+` WHERE rb.id = ?`, id))
			if err != nil {
				return err
			}
			target, err := getBackupTarget(ctx, tx, job.TargetID)
			if err != nil {
				return err
			}
			claimed = append(claimed, ClaimedBackupJob{Job: job, Target: target})
		}
		return nil
	})
	return claimed, err
}

// CompleteBackupJob marks a backup job as succeeded and updates its target's
// cumulative uploaded count and byte total.
func (s *Store) CompleteBackupJob(ctx context.Context, jobID string, sizeBytes int64) error {
	if sizeBytes < 0 {
		sizeBytes = 0
	}
	return s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var targetID, prevStatus string
		err := tx.QueryRowContext(ctx,
			`SELECT target_id, status FROM recording_backups WHERE id = ?`, strings.TrimSpace(jobID),
		).Scan(&targetID, &prevStatus)
		if err != nil {
			return notFound(err, "backup job "+jobID)
		}
		now := toNanos(s.now())
		if _, err := tx.ExecContext(ctx,
			`UPDATE recording_backups
			SET status = ?, size_bytes = ?, last_error = '', next_attempt_at = NULL, uploaded_at = ?, updated_at = ?
			WHERE id = ?`,
			BackupStatusSucceeded, sizeBytes, now, now, jobID,
		); err != nil {
			return fmt.Errorf("complete backup job: %w", err)
		}
		if prevStatus != BackupStatusSucceeded {
			if _, err := tx.ExecContext(ctx,
				`UPDATE backup_targets
				SET uploaded_count = uploaded_count + 1, uploaded_bytes = uploaded_bytes + ?, updated_at = ?
				WHERE id = ?`,
				sizeBytes, now, targetID,
			); err != nil {
				return fmt.Errorf("increment backup target stats: %w", err)
			}
		}
		return nil
	})
}

// FailBackupJob marks a backup job as failed, increments its attempt counter,
// records errMsg, and schedules nextAttemptAt (nil stops automatic retries).
func (s *Store) FailBackupJob(ctx context.Context, jobID, errMsg string, nextAttemptAt *time.Time) error {
	return s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM recording_backups WHERE id = ?`, strings.TrimSpace(jobID),
		).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return fmt.Errorf("backup job %s: %w", jobID, ErrNotFound)
		}
		_, err := tx.ExecContext(ctx,
			`UPDATE recording_backups
			SET status = ?, attempts = attempts + 1, last_error = ?, next_attempt_at = ?, updated_at = ?
			WHERE id = ?`,
			BackupStatusFailed, strings.TrimSpace(errMsg), toNullNanos(nextAttemptAt), toNanos(s.now()), jobID,
		)
		if err != nil {
			return fmt.Errorf("fail backup job: %w", err)
		}
		return nil
	})
}

// RetryFailedBackups resets failed jobs back to pending with cleared retry delay.
// When targetID is non-empty, only jobs for that target are reset.
func (s *Store) RetryFailedBackups(ctx context.Context, targetID string) (int, error) {
	var retried int
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		now := toNanos(s.now())
		var (
			res sql.Result
			err error
		)
		if tid := strings.TrimSpace(targetID); tid != "" {
			res, err = tx.ExecContext(ctx,
				`UPDATE recording_backups
				SET status = ?, attempts = 0, last_error = '', next_attempt_at = NULL, updated_at = ?
				WHERE status = ? AND target_id = ?`,
				BackupStatusPending, now, BackupStatusFailed, tid,
			)
		} else {
			res, err = tx.ExecContext(ctx,
				`UPDATE recording_backups
				SET status = ?, attempts = 0, last_error = '', next_attempt_at = NULL, updated_at = ?
				WHERE status = ?`,
				BackupStatusPending, now, BackupStatusFailed,
			)
		}
		if err != nil {
			return fmt.Errorf("retry failed backups: %w", err)
		}
		if n, err := res.RowsAffected(); err == nil {
			retried = int(n)
		}
		return nil
	})
	return retried, err
}

// ListBackupJobs returns a paginated page of backup upload jobs (newest first)
// along with the total matching count.
func (s *Store) ListBackupJobs(ctx context.Context, f BackupJobFilter) ([]RecordingBackup, int, error) {
	var conds []string
	var args []any
	if tid := strings.TrimSpace(f.TargetID); tid != "" {
		conds = append(conds, "rb.target_id = ?")
		args = append(args, tid)
	}
	if rid := strings.TrimSpace(f.RecordingID); rid != "" {
		conds = append(conds, "rb.recording_id = ?")
		args = append(args, rid)
	}
	if status := strings.TrimSpace(f.Status); status != "" {
		if !isValidBackupStatus(status) {
			return nil, 0, fmt.Errorf("%w: backup status %q", ErrInvalid, status)
		}
		conds = append(conds, "rb.status = ?")
		args = append(args, status)
	}

	whereClause := ""
	if len(conds) > 0 {
		whereClause = " WHERE " + strings.Join(conds, " AND ")
	}

	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM recording_backups rb`+whereClause, args...,
	).Scan(&total); err != nil {
		return nil, 0, err
	}

	limit := f.Limit
	if limit <= 0 {
		limit = defaultBackupJobLimit
	}
	limit = min(limit, maxBackupJobLimit)
	offset := max(f.Offset, 0)

	rows, err := s.db.QueryContext(ctx,
		recordingBackupSelectJoin+whereClause+` ORDER BY rb.created_at DESC, rb.id DESC LIMIT ? OFFSET ?`,
		append(args, limit, offset)...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer closeQuietly(rows)

	jobs := []RecordingBackup{}
	for rows.Next() {
		jb, err := scanRecordingBackup(rows)
		if err != nil {
			return nil, 0, err
		}
		jobs = append(jobs, jb)
	}
	return jobs, total, rows.Err()
}

// GetBackupSummary returns aggregate counts across all backup targets and jobs.
func (s *Store) GetBackupSummary(ctx context.Context) (BackupQueueSummary, error) {
	var sum BackupQueueSummary
	if err := s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN enabled != 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(uploaded_bytes), 0)
		FROM backup_targets`,
	).Scan(&sum.TargetsTotal, &sum.TargetsEnabled, &sum.UploadedBytes); err != nil {
		return BackupQueueSummary{}, err
	}

	rows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM recording_backups GROUP BY status`)
	if err != nil {
		return BackupQueueSummary{}, err
	}
	defer closeQuietly(rows)

	for rows.Next() {
		var status string
		var cnt int
		if err := rows.Scan(&status, &cnt); err != nil {
			return BackupQueueSummary{}, err
		}
		switch status {
		case BackupStatusPending:
			sum.Pending = cnt
		case BackupStatusUploading:
			sum.Uploading = cnt
		case BackupStatusSucceeded:
			sum.Succeeded = cnt
		case BackupStatusFailed:
			sum.Failed = cnt
		}
	}
	return sum, rows.Err()
}
