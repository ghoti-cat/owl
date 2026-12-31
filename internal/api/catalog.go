package api

import (
	"context"
	"log/slog"

	"github.com/ghoti-cat/owl/internal/backup"
	"github.com/ghoti-cat/owl/internal/media"
	"github.com/ghoti-cat/owl/internal/store"
)

// StoreCatalog adapts a *store.Store (and optional *backup.Manager) to the
// media.Catalog interface used by media.Hub.
type StoreCatalog struct {
	st          *store.Store
	backupMgr   *backup.Manager
	onStarted   []func()
	onCompleted []func()
}

// NewStoreCatalog adapts a *store.Store (and optional *backup.Manager) to the
// media.Catalog interface used by media.Hub to record segment start and
// finalization transitions in SQLite, enqueue remote backups on completion,
// and optionally notify post-completion hooks (such as automatic FIFO pruning).
func NewStoreCatalog(st *store.Store, backupMgr *backup.Manager, onCompleted ...func()) *StoreCatalog {
	hooks := make([]func(), 0, len(onCompleted))
	for _, fn := range onCompleted {
		if fn != nil {
			hooks = append(hooks, fn)
		}
	}
	return &StoreCatalog{
		st:          st,
		backupMgr:   backupMgr,
		onCompleted: hooks,
	}
}

// SetOnStarted registers an optional callback invoked after a recording segment
// row is created in SQLite.
func (c *StoreCatalog) SetOnStarted(fn func()) {
	if fn != nil {
		c.onStarted = append(c.onStarted, fn)
	}
}

// OnSegmentStarted records a newly opened recording segment in SQLite.
func (c *StoreCatalog) OnSegmentStarted(ctx context.Context, seg media.SegmentRecord) error {
	_, err := c.st.CreateRecordingSegment(ctx, store.Recording{
		ID:         seg.ID,
		CameraID:   seg.CameraID,
		Path:       seg.Path,
		Trigger:    seg.Trigger,
		Status:     store.RecordingActive,
		VideoCodec: seg.VideoCodec,
		AudioCodec: seg.AudioCodec,
		Width:      seg.Width,
		Height:     seg.Height,
		StartedAt:  seg.StartedAt,
	})
	if err != nil {
		return err
	}
	for _, fn := range c.onStarted {
		fn()
	}
	return nil
}

// OnSegmentCompleted finalizes a completed recording segment in SQLite and enqueues backups.
func (c *StoreCatalog) OnSegmentCompleted(ctx context.Context, seg media.SegmentRecord) error {
	_, err := c.st.FinalizeRecordingSegment(ctx, seg.ID, seg.EndedAt, seg.DurationMS, seg.SizeBytes, store.RecordingCompleted, seg.SeekIndex)
	if err != nil {
		return err
	}
	if c.backupMgr != nil {
		if _, bErr := c.backupMgr.EnqueueRecording(ctx, seg.ID); bErr != nil {
			slog.Warn("enqueue recording backup failed", "recording_id", seg.ID, "error", bErr)
		}
	} else if _, bErr := c.st.EnqueueRecordingBackups(ctx, seg.ID); bErr != nil {
		slog.Warn("enqueue recording backup failed", "recording_id", seg.ID, "error", bErr)
	}
	for _, fn := range c.onCompleted {
		fn()
	}
	return nil
}
