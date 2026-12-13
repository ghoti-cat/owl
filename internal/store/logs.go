package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const (
	defaultLogLimit = 200
	maxLogLimit     = 1000
)

// AppendLog appends an entry to operation_logs.
func (s *Store) AppendLog(ctx context.Context, entry OperationLog) error {
	action := strings.TrimSpace(entry.Action)
	if action == "" {
		return fmt.Errorf("%w: log action is required", ErrInvalid)
	}
	status := strings.TrimSpace(entry.Status)
	if status == "" {
		status = "succeeded"
	}
	createdAt := entry.CreatedAt
	if createdAt.IsZero() {
		createdAt = s.now()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO operation_logs (actor_id, actor_name, action, target_type, target_id, status, detail, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.ActorID, entry.ActorName, action, entry.TargetType, entry.TargetID, status, entry.Detail, toNanos(createdAt),
	)
	if err != nil {
		return fmt.Errorf("append operation log: %w", err)
	}
	return nil
}

// ListLogs returns operation logs matching f, newest first.
func (s *Store) ListLogs(ctx context.Context, f LogFilter) ([]OperationLog, error) {
	var conds []string
	var args []any
	if action := strings.TrimSpace(f.Action); action != "" {
		conds = append(conds, "action = ?")
		args = append(args, action)
	}
	if status := strings.TrimSpace(f.Status); status != "" {
		conds = append(conds, "status = ?")
		args = append(args, status)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + escapeLike(q) + "%"
		conds = append(conds, `(actor_name LIKE ? ESCAPE '\' OR action LIKE ? ESCAPE '\' OR target_id LIKE ? ESCAPE '\' OR detail LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like)
	}
	query := `SELECT id, actor_id, actor_name, action, target_type, target_id, status, detail, created_at FROM operation_logs`
	if len(conds) > 0 {
		query += ` WHERE ` + strings.Join(conds, " AND ")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = defaultLogLimit
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, query, append(args, min(limit, maxLogLimit))...)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(rows)

	logs := []OperationLog{}
	for rows.Next() {
		var l OperationLog
		var created int64
		if err := rows.Scan(&l.ID, &l.ActorID, &l.ActorName, &l.Action, &l.TargetType, &l.TargetID, &l.Status, &l.Detail, &created); err != nil {
			return nil, err
		}
		l.CreatedAt = fromNanos(created)
		logs = append(logs, l)
	}
	return logs, rows.Err()
}

// PruneLogs deletes operation_logs created strictly before cutoff and returns
// how many rows were removed.
func (s *Store) PruneLogs(ctx context.Context, cutoff time.Time) (int, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM operation_logs WHERE created_at < ?`, toNanos(cutoff))
	if err != nil {
		return 0, fmt.Errorf("prune operation logs: %w", err)
	}
	n, err := res.RowsAffected()
	return int(n), err
}
