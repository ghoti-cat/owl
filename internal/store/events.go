package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	defaultEventLimit = 200
	maxEventLimit     = 1000
)

const eventSelectJoin = `SELECT
	e.id, e.camera_id, c.name, e.type, e.source, e.summary,
	e.snapshot_path, e.recording_id, e.detections_json, e.occurred_at
FROM events e
JOIN cameras c ON c.id = e.camera_id`

func scanEvent(row interface{ Scan(...any) error }) (Event, error) {
	var ev Event
	var detectionsJSON string
	var occurred int64
	if err := row.Scan(
		&ev.ID, &ev.CameraID, &ev.CameraName, &ev.Type, &ev.Source,
		&ev.Summary, &ev.SnapshotPath, &ev.RecordingID, &detectionsJSON, &occurred,
	); err != nil {
		return Event{}, err
	}
	ev.Detections = []EventDetection{}
	if detectionsJSON != "" && detectionsJSON != "[]" {
		var parsed []EventDetection
		if err := json.Unmarshal([]byte(detectionsJSON), &parsed); err == nil && parsed != nil {
			ev.Detections = parsed
		}
	}
	ev.OccurredAt = fromNanos(occurred)
	return ev, nil
}

// CreateEvent links the active recording in the same transaction as the insert.
// If the first keyframe arrives later, CreateRecordingSegment completes the link.
func (s *Store) CreateEvent(ctx context.Context, ev Event) (Event, error) {
	if strings.TrimSpace(ev.CameraID) == "" {
		return Event{}, fmt.Errorf("%w: camera_id is required", ErrInvalid)
	}
	ev.Type = strings.TrimSpace(ev.Type)
	if ev.Type == "" {
		return Event{}, fmt.Errorf("%w: event type is required", ErrInvalid)
	}
	ev.Source = strings.TrimSpace(ev.Source)
	if ev.Source == "" {
		ev.Source = EventSourceSystem
	}
	if ev.ID == "" {
		ev.ID = uuid.NewString()
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = s.now()
	}
	detections := ev.Detections
	if detections == nil {
		detections = []EventDetection{}
	}
	detBytes, err := json.Marshal(detections)
	if err != nil {
		return Event{}, fmt.Errorf("marshal event detections: %w", err)
	}

	var created Event
	err = s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		cam, err := getCamera(ctx, tx, ev.CameraID)
		if err != nil {
			return err
		}
		if ev.RecordingID == "" {
			err = tx.QueryRowContext(ctx, `SELECT COALESCE((
				SELECT id FROM recordings WHERE camera_id = ? AND status = ?
				ORDER BY started_at DESC LIMIT 1
			), '')`, cam.ID, RecordingActive).Scan(&ev.RecordingID)
			if err != nil {
				return fmt.Errorf("find active recording for event: %w", err)
			}
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO events (id, camera_id, type, source, summary, snapshot_path, recording_id, detections_json, occurred_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ev.ID, cam.ID, ev.Type, ev.Source, strings.TrimSpace(ev.Summary),
			strings.TrimSpace(ev.SnapshotPath), strings.TrimSpace(ev.RecordingID),
			string(detBytes), toNanos(ev.OccurredAt),
		)
		if err != nil {
			return fmt.Errorf("insert event: %w", err)
		}
		created, err = getEvent(ctx, tx, ev.ID)
		return err
	})
	return created, err
}

func getEvent(ctx context.Context, q querier, id string) (Event, error) {
	ev, err := scanEvent(q.QueryRowContext(ctx, eventSelectJoin+` WHERE e.id = ?`, id))
	if err != nil {
		return Event{}, notFound(err, "event "+id)
	}
	return ev, nil
}

// GetEvent returns one event by ID with CameraName populated.
func (s *Store) GetEvent(ctx context.Context, id string) (Event, error) {
	return getEvent(ctx, s.db, id)
}

// ListEvents returns a paginated list of events matching f (newest first)
// along with the total matching count.
func (s *Store) ListEvents(ctx context.Context, f EventFilter) ([]Event, int, error) {
	var conds []string
	var args []any
	if cid := strings.TrimSpace(f.CameraID); cid != "" {
		camID, found, err := resolveCameraID(ctx, s.db, cid)
		if err != nil {
			return nil, 0, err
		}
		if !found {
			return []Event{}, 0, nil
		}
		conds = append(conds, "e.camera_id = ?")
		args = append(args, camID)
	}
	if typ := strings.TrimSpace(f.Type); typ != "" {
		conds = append(conds, "e.type = ?")
		args = append(args, typ)
	}
	if src := strings.TrimSpace(f.Source); src != "" {
		conds = append(conds, "e.source = ?")
		args = append(args, src)
	}
	if label := strings.TrimSpace(f.Label); label != "" {
		jsonLabel, err := json.Marshal(strings.ToLower(label))
		if err != nil {
			return nil, 0, fmt.Errorf("encode event label filter: %w", err)
		}
		pattern := `%"label":` + escapeLike(string(jsonLabel)) + `%`
		conds = append(conds, `(LOWER(e.type) = LOWER(?) OR LOWER(e.detections_json) LIKE ? ESCAPE '\')`)
		args = append(args, label, pattern)
	}
	if f.HasSnapshot != nil {
		if *f.HasSnapshot {
			conds = append(conds, "e.snapshot_path != ''")
		} else {
			conds = append(conds, "e.snapshot_path = ''")
		}
	}
	if f.From != nil && !f.From.IsZero() {
		conds = append(conds, "e.occurred_at >= ?")
		args = append(args, toNanos(*f.From))
	}
	if f.To != nil && !f.To.IsZero() {
		conds = append(conds, "e.occurred_at < ?")
		args = append(args, toNanos(*f.To))
	}

	whereClause := ""
	if len(conds) > 0 {
		whereClause = " WHERE " + strings.Join(conds, " AND ")
	}

	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM events e JOIN cameras c ON c.id = e.camera_id`+whereClause, args...,
	).Scan(&total); err != nil {
		return nil, 0, err
	}

	limit := f.Limit
	if limit <= 0 {
		limit = defaultEventLimit
	}
	limit = min(limit, maxEventLimit)
	offset := max(f.Offset, 0)

	rows, err := s.db.QueryContext(ctx,
		eventSelectJoin+whereClause+` ORDER BY e.occurred_at DESC, e.id DESC LIMIT ? OFFSET ?`,
		append(args, limit, offset)...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer closeQuietly(rows)

	events := []Event{}
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, 0, err
		}
		events = append(events, ev)
	}
	return events, total, rows.Err()
}

// DeleteEvent removes an event and returns the deleted record so callers can
// remove any associated snapshot file.
func (s *Store) DeleteEvent(ctx context.Context, id string) (Event, error) {
	var removed Event
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		ev, err := getEvent(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM events WHERE id = ?`, id); err != nil {
			return err
		}
		removed = ev
		return nil
	})
	return removed, err
}

// CountEventsSince returns how many events occurred at or after since.
func (s *Store) CountEventsSince(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE occurred_at >= ?`, toNanos(since)).Scan(&n)
	return n, err
}

type cameraRetentionRow struct {
	id      string
	retDays int
}

func loadCameraRetentionsTx(ctx context.Context, tx *sql.Tx) ([]cameraRetentionRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, retention_days FROM cameras`)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(rows)

	var cams []cameraRetentionRow
	for rows.Next() {
		var c cameraRetentionRow
		if err := rows.Scan(&c.id, &c.retDays); err != nil {
			return nil, err
		}
		cams = append(cams, c)
	}
	return cams, rows.Err()
}

func pruneExpiredCameraEventsTx(ctx context.Context, tx *sql.Tx, camID string, cutoff int64, seen map[string]struct{}, snapshotPaths *[]string) (int, error) {
	rawPaths, err := queryStrings(ctx, tx,
		`SELECT snapshot_path FROM events WHERE camera_id = ? AND occurred_at < ?`,
		camID, cutoff,
	)
	if err != nil {
		return 0, err
	}
	for _, p := range rawPaths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			*snapshotPaths = append(*snapshotPaths, p)
		}
	}

	res, err := tx.ExecContext(ctx,
		`DELETE FROM events WHERE camera_id = ? AND occurred_at < ?`,
		camID, cutoff,
	)
	if err != nil {
		return 0, fmt.Errorf("prune expired events for camera %s: %w", camID, err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// PruneExpiredOrphanEvents removes any remaining events older than their
// camera's effective retention window (camera retention_days if > 0, else
// defaultRetentionDays), returning unique non-empty snapshot paths to unlink.
func (s *Store) PruneExpiredOrphanEvents(ctx context.Context, now time.Time, defaultRetentionDays int) (snapshotPaths []string, deletedCount int, err error) {
	if now.IsZero() {
		now = s.now()
	}
	err = s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		cams, qErr := loadCameraRetentionsTx(ctx, tx)
		if qErr != nil {
			return qErr
		}
		seen := make(map[string]struct{})
		for _, c := range cams {
			retDays := c.retDays
			if retDays <= 0 {
				retDays = defaultRetentionDays
			}
			if retDays <= 0 {
				continue
			}
			cutoff := toNanos(now.Add(-time.Duration(retDays) * 24 * time.Hour))
			n, pErr := pruneExpiredCameraEventsTx(ctx, tx, c.id, cutoff, seen, &snapshotPaths)
			if pErr != nil {
				return pErr
			}
			deletedCount += n
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return snapshotPaths, deletedCount, nil
}
