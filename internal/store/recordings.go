package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ghoti-cat/owl/internal/fsutil"
	"github.com/ghoti-cat/owl/internal/strutil"
	"github.com/google/uuid"
)

const (
	defaultRecordingLimit = 200
	maxRecordingLimit     = 1000
)

// Older recordings could remain open during a camera outage. Use the media
// end for those rows, preserving normal sub-second rotation boundaries.
const recordingEndSQL = `CASE
    WHEN r.status = 'completed' AND r.duration_ms > 0
        AND r.ended_at - r.started_at > (r.duration_ms + 1000) * 1000000
    THEN r.started_at + r.duration_ms * 1000000
    ELSE r.ended_at END`

const recordingSelectJoin = `SELECT
	r.id, r.camera_id, c.name, r.path, r.trigger, r.status,
	r.video_codec, r.audio_codec, r.width, r.height,
	r.started_at, ` + recordingEndSQL + `, r.duration_ms, r.size_bytes,
	(SELECT COUNT(*) FROM recording_backups rb WHERE rb.recording_id = r.id AND rb.status = 'succeeded'),
	r.created_at
FROM recordings r
JOIN cameras c ON c.id = r.camera_id`

func scanRecording(row interface{ Scan(...any) error }) (Recording, error) {
	var rec Recording
	var started, created int64
	var ended sql.NullInt64
	if err := row.Scan(
		&rec.ID, &rec.CameraID, &rec.CameraName, &rec.Path, &rec.Trigger, &rec.Status,
		&rec.VideoCodec, &rec.AudioCodec, &rec.Width, &rec.Height,
		&started, &ended, &rec.DurationMS, &rec.SizeBytes, &rec.BackedUpCount, &created,
	); err != nil {
		return Recording{}, err
	}
	rec.StartedAt = fromNanos(started)
	rec.EndedAt = fromNullNanos(ended)
	rec.CreatedAt = fromNanos(created)
	return rec, nil
}

func isValidRecordingStatus(status string) bool {
	switch status {
	case RecordingActive, RecordingRecoveryPending, RecordingCompleted, RecordingCorrupted:
		return true
	default:
		return false
	}
}

func isValidTrigger(trigger string) bool {
	return trigger == TriggerContinuous || trigger == TriggerEvent
}

// CreateRecordingSegment inserts a newly opened recording segment row.
func (s *Store) CreateRecordingSegment(ctx context.Context, rec Recording) (Recording, error) {
	if strings.TrimSpace(rec.CameraID) == "" {
		return Recording{}, fmt.Errorf("%w: camera_id is required", ErrInvalid)
	}
	rec.Path = strings.TrimSpace(rec.Path)
	if rec.Path == "" {
		return Recording{}, fmt.Errorf("%w: recording path is required", ErrInvalid)
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	if rec.Trigger == "" {
		rec.Trigger = TriggerContinuous
	}
	if !isValidTrigger(rec.Trigger) {
		return Recording{}, fmt.Errorf("%w: trigger %q", ErrInvalid, rec.Trigger)
	}
	if rec.Status == "" {
		rec.Status = RecordingActive
	}
	if !isValidRecordingStatus(rec.Status) {
		return Recording{}, fmt.Errorf("%w: status %q", ErrInvalid, rec.Status)
	}
	now := s.now()
	if rec.StartedAt.IsZero() {
		rec.StartedAt = now
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}

	var created Recording
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := getCamera(ctx, tx, rec.CameraID); err != nil {
			return err
		}
		var dup int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM recordings WHERE path = ?`, rec.Path).Scan(&dup); err != nil {
			return err
		}
		if dup > 0 {
			return fmt.Errorf("%w: recording path %q already exists", ErrConflict, rec.Path)
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO recordings (
				id, camera_id, path, trigger, status, video_codec, audio_codec,
				width, height, started_at, ended_at, duration_ms, size_bytes, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			rec.ID, rec.CameraID, rec.Path, rec.Trigger, rec.Status,
			rec.VideoCodec, rec.AudioCodec, rec.Width, rec.Height,
			toNanos(rec.StartedAt), toNullNanos(rec.EndedAt),
			rec.DurationMS, rec.SizeBytes, toNanos(rec.CreatedAt),
		)
		if err != nil {
			return fmt.Errorf("insert recording segment: %w", err)
		}
		if rec.Trigger == TriggerEvent && rec.Status == RecordingActive {
			// Events can arrive before the first keyframe opens this segment.
			_, err = tx.ExecContext(ctx, `UPDATE events SET recording_id = ?
				WHERE camera_id = ? AND recording_id = '' AND occurred_at > ? AND occurred_at <= ?`,
				rec.ID, rec.CameraID, toNanos(rec.StartedAt.Add(-EventRecordingHold)), toNanos(rec.StartedAt))
			if err != nil {
				return fmt.Errorf("link pending events: %w", err)
			}
		}
		created, err = getRecording(ctx, tx, rec.ID)
		return err
	})
	if err == nil {
		s.invalidateStorageRoots()
	}
	return created, err
}

// FinalizeRecordingSegment marks an open recording segment as completed (or
// corrupted) with its final end time, duration, byte size and optional seek index.
func (s *Store) FinalizeRecordingSegment(ctx context.Context, id string, endedAt time.Time, durationMS, sizeBytes int64, status string, seekIndex []byte) (Recording, error) {
	if status == "" {
		status = RecordingCompleted
	}
	if !isValidRecordingStatus(status) {
		return Recording{}, fmt.Errorf("%w: status %q", ErrInvalid, status)
	}
	if endedAt.IsZero() {
		endedAt = s.now()
	}
	if durationMS < 0 {
		durationMS = 0
	}
	if sizeBytes < 0 {
		sizeBytes = 0
	}

	var updated Recording
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := getRecording(ctx, tx, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`UPDATE recordings SET status = ?, ended_at = ?, duration_ms = ?, size_bytes = ? WHERE id = ?`,
			status, toNanos(endedAt), durationMS, sizeBytes, id,
		)
		if err != nil {
			return fmt.Errorf("finalize recording segment: %w", err)
		}
		if status == RecordingCompleted && len(seekIndex) > 0 {
			_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO recording_playback (recording_id, seek_index) VALUES (?, ?)`, id, seekIndex)
		} else {
			_, err = tx.ExecContext(ctx, `DELETE FROM recording_playback WHERE recording_id = ?`, id)
		}
		if err != nil {
			return fmt.Errorf("save recording seek index: %w", err)
		}
		updated, err = getRecording(ctx, tx, id)
		return err
	})
	return updated, err
}

// RecordingSeekIndex loads playback data only on explicit seeks. Older or
// recovered segments can lack an index and still be playable.
func (s *Store) RecordingSeekIndex(ctx context.Context, id string) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT seek_index FROM recording_playback WHERE recording_id = ?`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return data, err
}

type pendingRecording struct {
	id        string
	path      string
	status    string
	startedAt time.Time
}

type recoveryOutcome struct {
	id         string
	status     string
	endedAt    time.Time
	durationMS int64
	sizeBytes  int64
	seekIndex  []byte
}

func inspectPendingRecording(p pendingRecording, now time.Time) (recoveryOutcome, error) {
	corrupt := recoveryOutcome{id: p.id, status: RecordingCorrupted, endedAt: now}
	info, err := os.Stat(p.path)
	// A missing recording directory can indicate an unmounted volume.
	// Only classify a missing file when its directory is accessible.
	if errors.Is(err, os.ErrNotExist) && p.status != RecordingRecoveryPending {
		if dir, statErr := os.Stat(filepath.Dir(p.path)); statErr == nil && dir.IsDir() {
			return corrupt, nil
		}
	}
	if err != nil {
		return recoveryOutcome{}, err
	}
	if !info.Mode().IsRegular() {
		return recoveryOutcome{}, errors.New("recording is not a regular file")
	}

	repairedSize, durationMS, validFragments, seekIndex, err := inspectAndRepairFMP4(p.path)
	if err != nil {
		return recoveryOutcome{}, err
	}
	if validFragments == 0 {
		if err := os.Remove(p.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return recoveryOutcome{}, err
		}
		return corrupt, nil
	}
	if durationMS <= 0 {
		durationMS = max(info.ModTime().Sub(p.startedAt).Milliseconds(), 0)
	}
	return recoveryOutcome{
		id:         p.id,
		status:     RecordingCompleted,
		endedAt:    p.startedAt.Add(time.Duration(durationMS) * time.Millisecond),
		durationMS: durationMS,
		sizeBytes:  repairedSize,
		seekIndex:  seekIndex,
	}, nil
}

// RecoverInterruptedRecordings inspects interrupted and pending recordings
// at startup. Files containing at least one complete fMP4
// moof+mdat fragment after ftyp+moov are repaired by truncating any torn
// trailing bytes, marked completed with their repaired byte size and media
// duration, and enqueued for remote backup. Missing, empty, corrupt, or
// 0-fragment stub files are removed from disk, marked corrupted, and skipped
// from remote backup. I/O failures leave that recording pending for the next
// startup without preventing recovery of other cameras.
func (s *Store) RecoverInterruptedRecordings(ctx context.Context) (int, int, error) {
	pending, err := s.listPendingRecordings(ctx)
	if err != nil || len(pending) == 0 {
		return 0, 0, err
	}

	now := s.now()
	outcomes := make([]recoveryOutcome, len(pending))
	for i, p := range pending {
		outcome, err := inspectPendingRecording(p, now)
		if err != nil {
			slog.WarnContext(ctx, "deferring interrupted recording recovery", "recording_id", p.id, "error", err)
			outcome = recoveryOutcome{id: p.id, status: RecordingRecoveryPending}
		}
		outcomes[i] = outcome
	}

	var recovered, corrupted int
	err = s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		for _, o := range outcomes {
			if o.status == RecordingRecoveryPending {
				if _, err := tx.ExecContext(ctx, `UPDATE recordings SET status = ? WHERE id = ?`, o.status, o.id); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.ExecContext(ctx,
				`UPDATE recordings SET status = ?, ended_at = ?, duration_ms = ?, size_bytes = ? WHERE id = ?`,
				o.status, toNanos(o.endedAt), o.durationMS, o.sizeBytes, o.id,
			); err != nil {
				return err
			}
			if o.status == RecordingCorrupted {
				corrupted++
				continue
			}
			if len(o.seekIndex) > 0 {
				if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO recording_playback (recording_id, seek_index) VALUES (?, ?)`, o.id, o.seekIndex); err != nil {
					return fmt.Errorf("save recovered recording seek index: %w", err)
				}
			}
			if _, err := s.enqueueRecordingBackupsTx(ctx, tx, o.id); err != nil {
				return err
			}
			recovered++
		}
		return nil
	})
	return recovered, corrupted, err
}

func (s *Store) listPendingRecordings(ctx context.Context) ([]pendingRecording, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, path, status, started_at FROM recordings WHERE status IN (?, ?) ORDER BY started_at ASC`,
		RecordingActive, RecordingRecoveryPending,
	)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(rows)

	var pending []pendingRecording
	for rows.Next() {
		var p pendingRecording
		var started int64
		if err := rows.Scan(&p.id, &p.path, &p.status, &started); err != nil {
			return nil, err
		}
		p.startedAt = fromNanos(started)
		pending = append(pending, p)
	}
	return pending, rows.Err()
}

func getRecording(ctx context.Context, q querier, id string) (Recording, error) {
	rec, err := scanRecording(q.QueryRowContext(ctx, recordingSelectJoin+` WHERE r.id = ?`, id))
	if err != nil {
		return Recording{}, notFound(err, "recording "+id)
	}
	return rec, nil
}

// GetRecording returns a recording segment by ID with CameraName populated.
func (s *Store) GetRecording(ctx context.Context, id string) (Recording, error) {
	return getRecording(ctx, s.db, id)
}

// ListRecordings returns a paginated page of recordings matching f (newest first)
// together with the total matching row count. A time filter selects segments
// overlapping [From, To), counting an active segment only through the current time.
func (s *Store) ListRecordings(ctx context.Context, f RecordingFilter) ([]Recording, int, error) {
	var conds []string
	var args []any
	if cid := strings.TrimSpace(f.CameraID); cid != "" {
		camID, found, err := resolveCameraID(ctx, s.db, cid)
		if err != nil {
			return nil, 0, err
		}
		if !found {
			return []Recording{}, 0, nil
		}
		conds = append(conds, "r.camera_id = ?")
		args = append(args, camID)
	}
	if status := strings.TrimSpace(f.Status); status != "" {
		conds = append(conds, "r.status = ?")
		args = append(args, status)
	}
	if trigger := strings.TrimSpace(f.Trigger); trigger != "" {
		conds = append(conds, "r.trigger = ?")
		args = append(args, trigger)
	}
	hasFrom := f.From != nil && !f.From.IsZero()
	hasTo := f.To != nil && !f.To.IsZero()
	if hasFrom && hasTo && !f.From.Before(*f.To) {
		return []Recording{}, 0, nil
	}
	if hasFrom {
		// A pending recovery has no live progress. Match its known span,
		// including its start instant when no duration was persisted.
		conds = append(conds, "COALESCE("+recordingEndSQL+", CASE WHEN r.status = ? THEN r.started_at + MAX(1, r.duration_ms * 1000000) ELSE ? END) > ?")
		args = append(args, RecordingRecoveryPending, toNanos(s.now()), toNanos(*f.From))
	}
	if hasTo {
		conds = append(conds, "r.started_at < ?")
		args = append(args, toNanos(*f.To))
	}

	whereClause := ""
	if len(conds) > 0 {
		whereClause = " WHERE " + strings.Join(conds, " AND ")
	}

	var total int
	countQuery := `SELECT COUNT(*) FROM recordings r JOIN cameras c ON c.id = r.camera_id` + whereClause
	if err := s.db.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	limit := f.Limit
	if limit <= 0 {
		limit = defaultRecordingLimit
	}
	limit = min(limit, maxRecordingLimit)
	offset := max(f.Offset, 0)

	query := recordingSelectJoin + whereClause + ` ORDER BY r.started_at DESC, r.id DESC LIMIT ? OFFSET ?`
	rows, err := s.db.QueryContext(ctx, query, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer closeQuietly(rows)

	recs := []Recording{}
	for rows.Next() {
		rec, err := scanRecording(rows)
		if err != nil {
			return nil, 0, err
		}
		recs = append(recs, rec)
	}
	return recs, total, rows.Err()
}

// RecordingSummary returns the total segment count and disk bytes tracked across
// all non-corrupted recordings.
func (s *Store) RecordingSummary(ctx context.Context) (RecordingStats, error) {
	var stats RecordingStats
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM recordings WHERE status != ?`,
		RecordingCorrupted,
	).Scan(&stats.SegmentCount, &stats.TotalBytes)
	return stats, err
}

func getDeletableRecording(ctx context.Context, tx *sql.Tx, id string) (Recording, error) {
	rec, err := getRecording(ctx, tx, id)
	if err != nil {
		return Recording{}, err
	}
	if rec.Status != RecordingCompleted && rec.Status != RecordingCorrupted {
		return Recording{}, fmt.Errorf("%w: cannot delete a recording before finalization", ErrConflict)
	}
	return rec, nil
}

// DeleteRecording deletes a finalized recording catalog row and returns the removed record
// so callers can remove the corresponding segment file from disk.
func (s *Store) DeleteRecording(ctx context.Context, id string) (Recording, error) {
	var removed Recording
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		rec, err := getDeletableRecording(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recordings WHERE id = ?`, id); err != nil {
			return err
		}
		removed = rec
		return nil
	})
	if err == nil {
		s.invalidateStorageRoots()
	}
	return removed, err
}

// ListCameraRecordingPaths returns all file paths associated with cameraID.
func (s *Store) ListCameraRecordingPaths(ctx context.Context, cameraID string) ([]string, error) {
	return queryStrings(ctx, s.db, `SELECT path FROM recordings WHERE camera_id = ?`, cameraID)
}

// RecordingStorageRoot extracts the cleaned <StorageDir> root prefix from a
// catalog recording path of the form <StorageDir>/<cameraID>/<YYYY-MM-DD>/<file>.mp4.
// It rejects relative traversal, invalid date folders, mismatched camera IDs,
// non-.mp4 filenames, and bare filesystem root ("/").
func RecordingStorageRoot(recPath, cameraID string) (string, bool) {
	rawPath := strings.TrimSpace(recPath)
	camID := strings.TrimSpace(cameraID)
	if rawPath == "" || camID == "" || hasPathTraversal(rawPath) {
		return "", false
	}
	if camID == "." || camID == ".." || strings.ContainsAny(camID, `/\`) {
		return "", false
	}

	clean := filepath.Clean(rawPath)
	file := filepath.Base(clean)
	if len(file) <= len(".mp4") || !strings.HasSuffix(strings.ToLower(file), ".mp4") {
		return "", false
	}

	dateDir := filepath.Dir(clean)
	datePart := filepath.Base(dateDir)
	if len(datePart) != len("2006-01-02") {
		return "", false
	}
	if _, err := time.Parse("2006-01-02", datePart); err != nil {
		return "", false
	}

	camDir := filepath.Dir(dateDir)
	if filepath.Base(camDir) != camID {
		return "", false
	}

	rootDir := filepath.Dir(camDir)
	if rootDir == "" || rootDir == "." || rootDir == camDir || rootDir == string(filepath.Separator) {
		return "", false
	}
	return rootDir, true
}

// ListRecordingStorageRoots returns the sorted distinct storage root directories
// referenced by cataloged recording segments.
func (s *Store) ListRecordingStorageRoots(ctx context.Context) ([]string, error) {
	s.storageRootsMu.Lock()
	if s.storageRootsValid {
		cached := slices.Clone(s.storageRoots)
		s.storageRootsMu.Unlock()
		return cached, nil
	}
	gen := s.storageRootsGen
	s.storageRootsMu.Unlock()

	rows, err := s.db.QueryContext(ctx, `SELECT path, camera_id FROM recordings`)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(rows)

	seen := make(map[string]struct{})
	for rows.Next() {
		var p, camID string
		if err := rows.Scan(&p, &camID); err != nil {
			return nil, err
		}
		if root, ok := RecordingStorageRoot(p, camID); ok {
			seen[root] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	roots := make([]string, 0, len(seen))
	for r := range seen {
		roots = append(roots, r)
	}
	slices.Sort(roots)

	s.storageRootsMu.Lock()
	if s.storageRootsGen == gen {
		s.storageRoots = slices.Clone(roots)
		s.storageRootsValid = true
	}
	s.storageRootsMu.Unlock()
	return roots, nil
}

// DiskPressure describes how many bytes should be freed on a specific storage root.
// Multiple entries sharing the same non-empty DeviceID draw from one shared
// filesystem byte budget while preserving longest-RootDir prefix matching.
// A zero budget protects nested roots. An empty RootDir applies to unmatched paths.
type DiskPressure struct {
	RootDir     string
	DeviceID    string
	BytesToFree int64
}

// RetentionPlanInput configures multi-disk FIFO recording retention selection.
type RetentionPlanInput struct {
	Now                  time.Time
	DefaultRetentionDays int
	GlobalMaxBytes       int64
	GlobalRecordingsDir  string
	DiskPressures        []DiskPressure
}

type retentionCandidate struct {
	rec            Recording
	camRetDays     int
	camMaxBytes    int64
	camStoragePath string
	diskIdx        int
}

func normalizeDiskPressures(raw []DiskPressure) []DiskPressure {
	byRoot := make(map[string]int, len(raw))
	out := make([]DiskPressure, 0, len(raw))
	for _, dp := range raw {
		root := strings.TrimSpace(dp.RootDir)
		if dp.BytesToFree < 0 || (dp.BytesToFree == 0 && root == "") {
			continue
		}
		if root != "" {
			root = filepath.Clean(root)
		}
		devID := strings.TrimSpace(dp.DeviceID)
		if idx, exists := byRoot[root]; exists {
			if dp.BytesToFree > out[idx].BytesToFree {
				out[idx].BytesToFree = dp.BytesToFree
			}
			if out[idx].DeviceID == "" && devID != "" {
				out[idx].DeviceID = devID
			}
			continue
		}
		byRoot[root] = len(out)
		out = append(out, DiskPressure{RootDir: root, DeviceID: devID, BytesToFree: dp.BytesToFree})
	}
	return out
}

func bestRootMatch(candidatePath string, pressures []DiskPressure) int {
	bestIdx := -1
	bestLen := -1
	for i, dp := range pressures {
		if dp.RootDir == "" {
			continue
		}
		if fsutil.PathWithinRoot(dp.RootDir, candidatePath) && len(dp.RootDir) > bestLen {
			bestIdx = i
			bestLen = len(dp.RootDir)
		}
	}
	return bestIdx
}

func matchDiskPressureIndex(recPath, effectiveDir string, pressures []DiskPressure) int {
	if len(pressures) == 0 {
		return -1
	}
	// Only a bare filename lacks location information. A segment with a
	// directory can predate a change to the camera's storage path.
	if filepath.Base(recPath) == recPath {
		recPath = filepath.Join(effectiveDir, recPath)
	}
	if idx := bestRootMatch(recPath, pressures); idx >= 0 {
		return idx
	}
	for i, dp := range pressures {
		if dp.RootDir == "" {
			return i
		}
	}
	return -1
}

func (s *Store) loadRetentionCandidates(ctx context.Context, globalDir string, pressures []DiskPressure) ([]retentionCandidate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT
		r.id, r.camera_id, c.name, r.path, r.trigger, r.status,
		r.video_codec, r.audio_codec, r.width, r.height,
		r.started_at, r.ended_at, r.duration_ms, r.size_bytes, r.created_at,
		c.retention_days, c.max_storage_bytes, c.storage_path
	FROM recordings r
	JOIN cameras c ON c.id = r.camera_id
	WHERE r.status IN (?, ?)
	ORDER BY r.started_at ASC, r.id ASC`, RecordingCompleted, RecordingCorrupted)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(rows)

	var candidates []retentionCandidate
	for rows.Next() {
		var cand retentionCandidate
		var started, created int64
		var ended sql.NullInt64
		if err := rows.Scan(
			&cand.rec.ID, &cand.rec.CameraID, &cand.rec.CameraName, &cand.rec.Path, &cand.rec.Trigger, &cand.rec.Status,
			&cand.rec.VideoCodec, &cand.rec.AudioCodec, &cand.rec.Width, &cand.rec.Height,
			&started, &ended, &cand.rec.DurationMS, &cand.rec.SizeBytes, &created,
			&cand.camRetDays, &cand.camMaxBytes, &cand.camStoragePath,
		); err != nil {
			return nil, err
		}
		cand.rec.StartedAt = fromNanos(started)
		cand.rec.EndedAt = fromNullNanos(ended)
		cand.rec.CreatedAt = fromNanos(created)
		effDir := Camera{StoragePath: cand.camStoragePath}.EffectiveStorageDir(globalDir)
		cand.diskIdx = matchDiskPressureIndex(cand.rec.Path, effDir, pressures)
		candidates = append(candidates, cand)
	}
	return candidates, rows.Err()
}

type retentionPlanner struct {
	candidates []retentionCandidate
	evicted    []bool
	camBytes   map[string]int64
	totalBytes int64
	budgetIdx  []int
	diskNeed   []int64
}

func newRetentionPlanner(candidates []retentionCandidate, pressures []DiskPressure) *retentionPlanner {
	p := &retentionPlanner{
		candidates: candidates,
		evicted:    make([]bool, len(candidates)),
		camBytes:   make(map[string]int64),
		budgetIdx:  make([]int, len(pressures)),
	}
	for _, c := range candidates {
		p.camBytes[c.rec.CameraID] += c.rec.SizeBytes
		p.totalBytes += c.rec.SizeBytes
	}
	byDevice := make(map[string]int)
	for i, dp := range pressures {
		if dp.DeviceID != "" {
			if slot, exists := byDevice[dp.DeviceID]; exists {
				p.budgetIdx[i] = slot
				if dp.BytesToFree > p.diskNeed[slot] {
					p.diskNeed[slot] = dp.BytesToFree
				}
				continue
			}
			slot := len(p.diskNeed)
			byDevice[dp.DeviceID] = slot
			p.budgetIdx[i] = slot
			p.diskNeed = append(p.diskNeed, dp.BytesToFree)
			continue
		}
		slot := len(p.diskNeed)
		p.budgetIdx[i] = slot
		p.diskNeed = append(p.diskNeed, dp.BytesToFree)
	}
	return p
}

func (p *retentionPlanner) evict(i int) {
	if p.evicted[i] {
		return
	}
	p.evicted[i] = true
	sz := p.candidates[i].rec.SizeBytes
	p.camBytes[p.candidates[i].rec.CameraID] -= sz
	p.totalBytes -= sz
	if d := p.candidates[i].diskIdx; d >= 0 && sz > 0 {
		p.diskNeed[p.budgetIdx[d]] -= sz
	}
}

func (p *retentionPlanner) applyAgeRule(now time.Time, defaultRetentionDays int) {
	for i, c := range p.candidates {
		retDays := c.camRetDays
		if retDays <= 0 {
			retDays = defaultRetentionDays
		}
		if retDays > 0 && c.rec.StartedAt.Before(now.Add(-time.Duration(retDays)*24*time.Hour)) {
			p.evict(i)
		}
	}
}

func (p *retentionPlanner) applyCameraQuotaRule() {
	for i, c := range p.candidates {
		if p.evicted[i] || c.camMaxBytes <= 0 || c.rec.SizeBytes <= 0 {
			continue
		}
		if p.camBytes[c.rec.CameraID] > c.camMaxBytes {
			p.evict(i)
		}
	}
}

func (p *retentionPlanner) applyGlobalQuotaRule(globalMaxBytes int64) {
	if globalMaxBytes <= 0 || p.totalBytes <= globalMaxBytes {
		return
	}
	for i, c := range p.candidates {
		if p.totalBytes <= globalMaxBytes {
			return
		}
		if p.evicted[i] || c.rec.SizeBytes <= 0 {
			continue
		}
		p.evict(i)
	}
}

func (p *retentionPlanner) applyDiskPressureRule() {
	for i, c := range p.candidates {
		if p.evicted[i] || c.rec.SizeBytes <= 0 || c.diskIdx < 0 {
			continue
		}
		if p.diskNeed[p.budgetIdx[c.diskIdx]] > 0 {
			p.evict(i)
		}
	}
}

func (p *retentionPlanner) selected() []Recording {
	var out []Recording
	for i, c := range p.candidates {
		if p.evicted[i] {
			out = append(out, c.rec)
		}
	}
	return out
}

// SelectRecordingsForRetentionPlan returns finalized recording segments eligible
// for FIFO cleanup across age retention, per-camera max_storage_bytes, global
// max_storage_bytes, and per-filesystem free-space pressures (deduplicated).
func (s *Store) SelectRecordingsForRetentionPlan(ctx context.Context, in RetentionPlanInput) ([]Recording, error) {
	now := in.Now
	if now.IsZero() {
		now = s.now()
	}
	pressures := normalizeDiskPressures(in.DiskPressures)
	candidates, err := s.loadRetentionCandidates(ctx, in.GlobalRecordingsDir, pressures)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	planner := newRetentionPlanner(candidates, pressures)
	planner.applyAgeRule(now, in.DefaultRetentionDays)
	planner.applyCameraQuotaRule()
	planner.applyGlobalQuotaRule(in.GlobalMaxBytes)
	planner.applyDiskPressureRule()
	return planner.selected(), nil
}

// SelectRecordingsForRetention returns finalized recording segments eligible
// for FIFO cleanup:
//  1. Segments older than their camera's retention_days (or defaultRetentionDays).
//  2. Additional oldest segments needed to satisfy maxStorageBytes and diskBytesToFree.
func (s *Store) SelectRecordingsForRetention(ctx context.Context, now time.Time, defaultRetentionDays int, maxStorageBytes, diskBytesToFree int64) ([]Recording, error) {
	var pressures []DiskPressure
	if diskBytesToFree > 0 {
		pressures = []DiskPressure{{RootDir: "", BytesToFree: diskBytesToFree}}
	}
	return s.SelectRecordingsForRetentionPlan(ctx, RetentionPlanInput{
		Now:                  now,
		DefaultRetentionDays: defaultRetentionDays,
		GlobalMaxBytes:       maxStorageBytes,
		DiskPressures:        pressures,
	})
}

// EvictRecordingWithEvents atomically removes a finalized recording segment along with all
// associated events (linked by recording_id or falling within the segment's time
// window for that camera), returning the recording, unique event snapshot paths
// to unlink on disk, and the count of deleted events.
func (s *Store) EvictRecordingWithEvents(ctx context.Context, recordingID string) (rec Recording, snapshotPaths []string, deletedEvents int, err error) {
	id := strings.TrimSpace(recordingID)
	err = s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		got, gErr := getDeletableRecording(ctx, tx, id)
		if gErr != nil {
			return gErr
		}
		rec = got

		var (
			rawPaths []string
			qErr     error
		)
		if rec.EndedAt != nil {
			rawPaths, qErr = queryStrings(ctx, tx,
				`SELECT snapshot_path FROM events
				WHERE camera_id = ?
				  AND (recording_id = ? OR (occurred_at >= ? AND occurred_at <= ?))`,
				rec.CameraID, rec.ID, toNanos(rec.StartedAt), toNanos(*rec.EndedAt),
			)
		} else {
			rawPaths, qErr = queryStrings(ctx, tx,
				`SELECT snapshot_path FROM events WHERE camera_id = ? AND recording_id = ?`,
				rec.CameraID, rec.ID,
			)
		}
		if qErr != nil {
			return fmt.Errorf("select associated event snapshots: %w", qErr)
		}
		snapshotPaths = strutil.NormalizeSlice(rawPaths, false)

		var res sql.Result
		if rec.EndedAt != nil {
			res, qErr = tx.ExecContext(ctx,
				`DELETE FROM events
				WHERE camera_id = ?
				  AND (recording_id = ? OR (occurred_at >= ? AND occurred_at <= ?))`,
				rec.CameraID, rec.ID, toNanos(rec.StartedAt), toNanos(*rec.EndedAt),
			)
		} else {
			res, qErr = tx.ExecContext(ctx,
				`DELETE FROM events WHERE camera_id = ? AND recording_id = ?`,
				rec.CameraID, rec.ID,
			)
		}
		if qErr != nil {
			return fmt.Errorf("delete associated events: %w", qErr)
		}
		if n, nErr := res.RowsAffected(); nErr == nil {
			deletedEvents = int(n)
		}
		if _, dErr := tx.ExecContext(ctx, `DELETE FROM recordings WHERE id = ?`, rec.ID); dErr != nil {
			return fmt.Errorf("delete recording: %w", dErr)
		}
		return nil
	})
	if err != nil {
		return Recording{}, nil, 0, err
	}
	s.invalidateStorageRoots()
	return rec, snapshotPaths, deletedEvents, nil
}
