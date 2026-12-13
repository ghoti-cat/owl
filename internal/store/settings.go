package store

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strconv"

	"github.com/ghoti-cat/owl/internal/config"
)

const (
	settingKeyMinFreeBytes           = "min_free_bytes"
	settingKeyMinFreePercent         = "min_free_percent"
	settingKeyMaxStorageBytes        = "max_storage_bytes"
	settingKeyDefaultRetentionDays   = "default_retention_days"
	settingKeyEventSnapshotMinIntSec = "event_snapshot_min_interval_sec"
)

// SystemSettings holds runtime-editable global storage and event screenshot policies.
type SystemSettings struct {
	MinFreeBytes                int64   `json:"min_free_bytes"`
	MinFreePercent              float64 `json:"min_free_percent"`
	MaxStorageBytes             int64   `json:"max_storage_bytes"`
	DefaultRetentionDays        int     `json:"default_retention_days"`
	EventSnapshotMinIntervalSec int     `json:"event_snapshot_min_interval_sec"`
}

// SystemSettingsUpdate holds optional fields for UpdateSystemSettings; nil fields are unchanged.
type SystemSettingsUpdate struct {
	MinFreeBytes                *int64   `json:"min_free_bytes,omitempty"`
	MinFreePercent              *float64 `json:"min_free_percent,omitempty"`
	MaxStorageBytes             *int64   `json:"max_storage_bytes,omitempty"`
	DefaultRetentionDays        *int     `json:"default_retention_days,omitempty"`
	EventSnapshotMinIntervalSec *int     `json:"event_snapshot_min_interval_sec,omitempty"`
}

func validateStoragePolicy(p config.StoragePolicy) error {
	if errs := config.ValidateStoragePolicy(p, ""); len(errs) > 0 {
		return fmt.Errorf("%w: %w", ErrInvalid, errs[0])
	}
	return nil
}

func validateSystemSettings(s SystemSettings) error {
	return validateStoragePolicy(config.StoragePolicy{
		MinFreeBytes:                s.MinFreeBytes,
		MinFreePercent:              s.MinFreePercent,
		MaxStorageBytes:             s.MaxStorageBytes,
		DefaultRetentionDays:        s.DefaultRetentionDays,
		EventSnapshotMinIntervalSec: s.EventSnapshotMinIntervalSec,
	})
}

func validateSystemSettingsUpdate(upd SystemSettingsUpdate) error {
	p := config.StoragePolicy{DefaultRetentionDays: 1}
	applyPtr(&p.MinFreeBytes, upd.MinFreeBytes)
	applyPtr(&p.MinFreePercent, upd.MinFreePercent)
	applyPtr(&p.MaxStorageBytes, upd.MaxStorageBytes)
	applyPtr(&p.DefaultRetentionDays, upd.DefaultRetentionDays)
	applyPtr(&p.EventSnapshotMinIntervalSec, upd.EventSnapshotMinIntervalSec)
	return validateStoragePolicy(p)
}

// SeedSystemSettingsDefaults inserts initial TOML-derived policy defaults into
// system_settings using INSERT OR IGNORE so existing runtime edits are preserved.
func (s *Store) SeedSystemSettingsDefaults(ctx context.Context, defaults SystemSettings) error {
	if err := validateSystemSettings(defaults); err != nil {
		return err
	}
	entries := [][2]string{
		{settingKeyMinFreeBytes, strconv.FormatInt(defaults.MinFreeBytes, 10)},
		{settingKeyMinFreePercent, strconv.FormatFloat(defaults.MinFreePercent, 'f', -1, 64)},
		{settingKeyMaxStorageBytes, strconv.FormatInt(defaults.MaxStorageBytes, 10)},
		{settingKeyDefaultRetentionDays, strconv.Itoa(defaults.DefaultRetentionDays)},
		{settingKeyEventSnapshotMinIntSec, strconv.Itoa(defaults.EventSnapshotMinIntervalSec)},
	}
	return s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		now := toNanos(s.now())
		for _, kv := range entries {
			if _, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO system_settings (key, value, updated_at) VALUES (?, ?, ?)`,
				kv[0], kv[1], now,
			); err != nil {
				return fmt.Errorf("seed system setting %s: %w", kv[0], err)
			}
		}
		return nil
	})
}

func getSystemSettings(ctx context.Context, q querier, fallback SystemSettings) (SystemSettings, error) {
	out := fallback
	rows, err := q.QueryContext(ctx, `SELECT key, value FROM system_settings`)
	if err != nil {
		return SystemSettings{}, err
	}
	defer closeQuietly(rows)

	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return SystemSettings{}, err
		}
		applySettingRow(&out, k, v)
	}
	return out, rows.Err()
}

func applySettingRow(out *SystemSettings, key, val string) {
	switch key {
	case settingKeyMinFreeBytes:
		if n, err := strconv.ParseInt(val, 10, 64); err == nil && n >= 0 {
			out.MinFreeBytes = n
		}
	case settingKeyMinFreePercent:
		if f, err := strconv.ParseFloat(val, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 && f <= 95 {
			out.MinFreePercent = f
		}
	case settingKeyMaxStorageBytes:
		if n, err := strconv.ParseInt(val, 10, 64); err == nil && n >= 0 {
			out.MaxStorageBytes = n
		}
	case settingKeyDefaultRetentionDays:
		if n, err := strconv.Atoi(val); err == nil && n >= 1 {
			out.DefaultRetentionDays = n
		}
	case settingKeyEventSnapshotMinIntSec:
		if n, err := strconv.Atoi(val); err == nil && n >= 0 {
			out.EventSnapshotMinIntervalSec = n
		}
	}
}

// GetSystemSettings returns the effective runtime policy, overlaying persisted
// system_settings rows on top of fallback defaults.
func (s *Store) GetSystemSettings(ctx context.Context, fallback SystemSettings) (SystemSettings, error) {
	return getSystemSettings(ctx, s.db, fallback)
}

// UpdateSystemSettings validates and persists partial updates to system_settings,
// returning the resulting effective policy.
func (s *Store) UpdateSystemSettings(ctx context.Context, fallback SystemSettings, upd SystemSettingsUpdate) (SystemSettings, error) {
	if err := validateSystemSettingsUpdate(upd); err != nil {
		return SystemSettings{}, err
	}
	var pairs [][2]string
	if upd.MinFreeBytes != nil {
		pairs = append(pairs, [2]string{settingKeyMinFreeBytes, strconv.FormatInt(*upd.MinFreeBytes, 10)})
	}
	if upd.MinFreePercent != nil {
		pairs = append(pairs, [2]string{settingKeyMinFreePercent, strconv.FormatFloat(*upd.MinFreePercent, 'f', -1, 64)})
	}
	if upd.MaxStorageBytes != nil {
		pairs = append(pairs, [2]string{settingKeyMaxStorageBytes, strconv.FormatInt(*upd.MaxStorageBytes, 10)})
	}
	if upd.DefaultRetentionDays != nil {
		pairs = append(pairs, [2]string{settingKeyDefaultRetentionDays, strconv.Itoa(*upd.DefaultRetentionDays)})
	}
	if upd.EventSnapshotMinIntervalSec != nil {
		pairs = append(pairs, [2]string{settingKeyEventSnapshotMinIntSec, strconv.Itoa(*upd.EventSnapshotMinIntervalSec)})
	}

	var updated SystemSettings
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		now := toNanos(s.now())
		for _, kv := range pairs {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO system_settings (key, value, updated_at) VALUES (?, ?, ?)
				ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
				kv[0], kv[1], now,
			); err != nil {
				return fmt.Errorf("update system setting %s: %w", kv[0], err)
			}
		}
		var err error
		updated, err = getSystemSettings(ctx, tx, fallback)
		return err
	})
	return updated, err
}
