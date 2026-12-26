package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"

	"github.com/ghoti-cat/owl/internal/cryptoutil"
	"github.com/ghoti-cat/owl/internal/media/fmp4"
)

const (
	defaultSegmentDuration         = 15 * time.Minute
	maxPendingSamples              = 60
	maxPendingAudioSamples         = 64
	finalizeTimeout                = 5 * time.Second
	defaultStoragePressureDebounce = 5 * time.Second
)

type segmentFile interface {
	Write(p []byte) (int, error)
	Truncate(size int64) error
	Seek(offset int64, whence int) (int64, error)
	Sync() error
	Close() error
}

type streamMeta struct {
	videoCodec string
	audioCodec string
	mimeCodec  string
	width      int
	height     int
}

type recordingKeyframe struct {
	timeMS int64
	offset int64
}

// segmentRecorder writes crash-safe fragmented MP4 segments and rotates on keyframes.
type segmentRecorder struct {
	recordingsDir     string
	cameraID          string
	segmentDuration   time.Duration
	catalog           Catalog
	onChange          func()
	onStoragePressure func()
	pressureDebounce  time.Duration
	openFile          func(path string) (segmentFile, error)
	logger            *slog.Logger

	mu             sync.Mutex
	active         bool
	seg            SegmentRecord
	startedMono    time.Time
	file           segmentFile
	writtenBytes   int64
	initData       []byte
	mimeCodec      string
	keyframes      []recordingKeyframe
	seq            uint32
	hasBasePTS     bool
	basePTS        uint64
	lastPTS        uint64
	lastDuration   uint32
	flushedEndPTS  uint64
	pending        []fmp4.VideoSample
	pendingBase    uint64
	lastPressureAt time.Time

	hasAudioBasePTS   bool
	audioBasePTS      uint64
	lastAudioPTS      uint64
	lastAudioDuration uint32
	pendingAudio      []fmp4.AudioSample
	pendingAudioBase  uint64
}

func newSegmentRecorder(recordingsDir, cameraID string, duration time.Duration, catalog Catalog, logger *slog.Logger) *segmentRecorder {
	if duration <= 0 {
		duration = defaultSegmentDuration
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &segmentRecorder{
		recordingsDir:    recordingsDir,
		cameraID:         cameraID,
		segmentDuration:  duration,
		catalog:          catalog,
		pressureDebounce: defaultStoragePressureDebounce,
		logger:           logger,
	}
}

// WriteSample buffers a video sample, flushing per GOP and rotating cleanly on keyframes.
func (r *segmentRecorder) WriteSample(ctx context.Context, sample fmp4.VideoSample, initSeg []byte, meta streamMeta, trigger string) error {
	if len(initSeg) == 0 || len(sample.DataAVCC) == 0 {
		return nil
	}
	if trigger == "" {
		trigger = TriggerContinuous
	}

	r.mu.Lock()
	var (
		changed      bool
		writeErr     error
		firePressure func()
	)

	now := time.Now().UTC()

	// Wait for a keyframe before opening a new segment so every file starts with an IDR.
	if !r.active && !sample.IsKeyframe {
		r.mu.Unlock()
		return nil
	}

	if r.active && sample.IsKeyframe {
		if r.rotateOnKeyframeLocked(now, initSeg, trigger, &firePressure) {
			changed = true
		}
	}

	if !r.active {
		if err := r.openSegmentLocked(ctx, now, initSeg, meta, trigger, &firePressure); err != nil {
			r.mu.Unlock()
			if firePressure != nil {
				firePressure()
			}
			if changed {
				r.notifyChange()
			}
			return err
		}
		changed = true
	}

	r.appendVideoSampleLocked(sample)

	if len(r.pending) >= maxPendingSamples {
		writeErr = r.flushPendingLocked(&firePressure)
		if writeErr != nil && !r.active {
			changed = true
		}
	}
	r.mu.Unlock()

	if firePressure != nil {
		firePressure()
	}
	if changed {
		r.notifyChange()
	}
	return writeErr
}

func (r *segmentRecorder) rotateOnKeyframeLocked(now time.Time, initSeg []byte, trigger string, firePressure *func()) (changed bool) {
	if err := r.flushPendingLocked(firePressure); err != nil {
		r.logger.Warn("flush pending samples failed", "camera_id", r.cameraID, "err", err)
		if !r.active {
			return true
		}
	}
	if !r.active {
		return false
	}
	initChanged := !bytes.Equal(r.initData, initSeg)
	durationReached := time.Since(r.startedMono) >= r.segmentDuration
	triggerChanged := r.seg.Trigger != trigger
	if initChanged || durationReached || triggerChanged {
		// Both segments share the keyframe boundary, regardless of sync latency.
		r.finalizeLocked(now, firePressure)
		return true
	}
	return false
}

func (r *segmentRecorder) appendVideoSampleLocked(sample fmp4.VideoSample) {
	var relPTS uint64
	switch {
	case !r.hasBasePTS:
		r.hasBasePTS = true
		r.basePTS = sample.PTS90k
		relPTS = 0
	case sample.PTS90k >= r.basePTS && (sample.PTS90k-r.basePTS) > r.lastPTS:
		relPTS = sample.PTS90k - r.basePTS
	default:
		step := max(r.lastDuration, fmp4.VideoTimescale/30)
		relPTS = r.lastPTS + uint64(step)
	}
	if len(r.pending) == 0 {
		r.pendingBase = relPTS
	} else if prev := &r.pending[len(r.pending)-1]; relPTS > prev.PTS90k {
		if delta := relPTS - prev.PTS90k; delta <= math.MaxUint32 {
			prev.Duration90k = uint32(delta)
		}
	}
	sampleCopy := sample
	sampleCopy.PTS90k = relPTS
	r.pending = append(r.pending, sampleCopy)
	r.lastPTS = relPTS
	r.lastDuration = sample.Duration90k
}

// WriteAudioSample buffers a raw AAC audio sample for track 2 of the active recording segment.
func (r *segmentRecorder) WriteAudioSample(sample fmp4.AudioSample) error {
	if len(sample.Data) == 0 {
		return nil
	}
	r.mu.Lock()
	if !r.active || r.file == nil || r.seg.AudioCodec == "" {
		r.mu.Unlock()
		return nil
	}

	dur := sample.Duration
	if dur == 0 {
		dur = 1024
	}
	var relPTS uint64
	switch {
	case !r.hasAudioBasePTS:
		r.hasAudioBasePTS = true
		r.audioBasePTS = sample.PTS
		relPTS = 0
	case sample.PTS >= r.audioBasePTS && (sample.PTS-r.audioBasePTS) > r.lastAudioPTS:
		relPTS = sample.PTS - r.audioBasePTS
	default:
		step := max(r.lastAudioDuration, uint32(1024))
		relPTS = r.lastAudioPTS + uint64(step)
	}
	if len(r.pendingAudio) == 0 {
		r.pendingAudioBase = relPTS
	}
	sampleCopy := sample
	sampleCopy.PTS = relPTS
	sampleCopy.Duration = dur
	r.pendingAudio = append(r.pendingAudio, sampleCopy)
	r.lastAudioPTS = relPTS
	r.lastAudioDuration = dur

	var (
		writeErr     error
		changed      bool
		firePressure func()
	)
	if len(r.pendingAudio) >= maxPendingAudioSamples {
		writeErr = r.flushPendingAudioLocked(&firePressure)
		if writeErr != nil && !r.active {
			changed = true
		}
	}
	r.mu.Unlock()

	if firePressure != nil {
		firePressure()
	}
	if changed {
		r.notifyChange()
	}
	return writeErr
}

// Finalize immediately flushes buffered samples, syncs and closes the file, and catalogs completion.
func (r *segmentRecorder) Finalize() {
	r.mu.Lock()
	var firePressure func()
	wasActive := r.active
	if wasActive {
		r.finalizeLocked(time.Now().UTC(), &firePressure)
	}
	r.mu.Unlock()
	if firePressure != nil {
		firePressure()
	}
	if wasActive {
		r.notifyChange()
	}
}

func (r *segmentRecorder) notifyChange() {
	if r.onChange != nil {
		r.onChange()
	}
}

// Active reports whether a segment file is currently open for writing.
func (r *segmentRecorder) Active() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active
}

func (r *segmentRecorder) playback(recordingID string, atMS int64) (RecordingPlaybackInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.active || r.seg.ID != recordingID {
		return RecordingPlaybackInfo{}, false
	}
	initBytes := int64(len(r.initData))
	offset := initBytes
	if atMS > 0 {
		i := sort.Search(len(r.keyframes), func(i int) bool { return r.keyframes[i].timeMS > atMS }) - 1
		// AAC covering the seek point can precede its video fragment in the file.
		if r.seg.AudioCodec != "" {
			i--
		}
		if i >= 0 {
			offset = r.keyframes[i].offset
		}
	}
	return RecordingPlaybackInfo{
		InitBytes:  initBytes,
		Offset:     offset,
		DurationMS: videoDurationMS(r.flushedEndPTS),
		SizeBytes:  r.writtenBytes,
		MimeCodec:  r.mimeCodec,
	}, true
}

func videoDurationMS(endPTS uint64) int64 {
	return int64(convertScale(endPTS, 1000, fmp4.VideoTimescale))
}

func (r *segmentRecorder) openSegmentFile(fullPath string) (segmentFile, error) {
	if r.openFile != nil {
		return r.openFile(fullPath)
	}
	return os.OpenFile(fullPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
}

func (r *segmentRecorder) openSegmentLocked(ctx context.Context, now time.Time, initSeg []byte, meta streamMeta, trigger string, firePressure *func()) error {
	if r.recordingsDir == "" {
		return fmt.Errorf("media: recordings dir is empty")
	}
	dayDir := filepath.Join(r.recordingsDir, r.cameraID, now.Format("2006-01-02"))
	if err := os.MkdirAll(dayDir, 0o755); err != nil {
		if errors.Is(err, syscall.ENOSPC) {
			r.maybeSchedulePressureLocked(firePressure)
		}
		return fmt.Errorf("media: mkdir %s: %w", dayDir, err)
	}

	segID := cryptoutil.RandomHex(16)
	shortID := segID
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}
	fileName := fmt.Sprintf("%s_%s.mp4", now.Format("150405"), shortID)
	fullPath := filepath.Join(dayDir, fileName)

	f, err := r.openSegmentFile(fullPath)
	if err != nil {
		if errors.Is(err, syscall.ENOSPC) {
			r.maybeSchedulePressureLocked(firePressure)
		}
		return fmt.Errorf("media: create segment %s: %w", fullPath, err)
	}
	n, err := f.Write(initSeg)
	if err == nil && n < len(initSeg) {
		err = io.ErrShortWrite
	}
	if err != nil {
		_ = f.Close()
		_ = os.Remove(fullPath)
		if errors.Is(err, syscall.ENOSPC) {
			r.maybeSchedulePressureLocked(firePressure)
		}
		return fmt.Errorf("media: write init segment: %w", err)
	}

	r.file = f
	r.writtenBytes = int64(n)
	r.startedMono = time.Now()
	r.initData = bytes.Clone(initSeg)
	r.mimeCodec = meta.mimeCodec
	r.keyframes = r.keyframes[:0]
	r.seq = 0
	r.hasBasePTS = false
	r.basePTS = 0
	r.lastPTS = 0
	r.lastDuration = 0
	r.flushedEndPTS = 0
	r.pending = r.pending[:0]
	r.pendingBase = 0
	r.hasAudioBasePTS = false
	r.audioBasePTS = 0
	r.lastAudioPTS = 0
	r.lastAudioDuration = 0
	r.pendingAudio = r.pendingAudio[:0]
	r.pendingAudioBase = 0
	r.active = true
	r.seg = SegmentRecord{
		ID:         segID,
		CameraID:   r.cameraID,
		Path:       fullPath,
		Trigger:    trigger,
		VideoCodec: meta.videoCodec,
		AudioCodec: meta.audioCodec,
		Width:      meta.width,
		Height:     meta.height,
		StartedAt:  now,
	}

	if r.catalog != nil {
		if err := r.catalog.OnSegmentStarted(ctx, r.seg); err != nil {
			r.logger.Warn("catalog OnSegmentStarted failed", "camera_id", r.cameraID, "segment_id", r.seg.ID, "err", err)
		}
	}
	return nil
}

func (r *segmentRecorder) maybeSchedulePressureLocked(firePressure *func()) {
	if r.onStoragePressure == nil || firePressure == nil {
		return
	}
	debounce := r.pressureDebounce
	if debounce <= 0 {
		debounce = defaultStoragePressureDebounce
	}
	if !r.lastPressureAt.IsZero() && time.Since(r.lastPressureAt) < debounce {
		return
	}
	r.lastPressureAt = time.Now()
	*firePressure = r.onStoragePressure
}

func (r *segmentRecorder) writeFragmentLocked(frag []byte, firePressure *func()) error {
	preOffset := r.writtenBytes
	n, err := r.file.Write(frag)
	if err == nil && n < len(frag) {
		err = io.ErrShortWrite
	}
	if err == nil {
		r.writtenBytes += int64(n)
		return nil
	}

	if truncErr := r.file.Truncate(preOffset); truncErr != nil {
		r.logger.Warn("segment truncate after write error failed",
			"camera_id", r.cameraID, "path", r.seg.Path, "offset", preOffset, "err", truncErr)
	}
	if _, seekErr := r.file.Seek(preOffset, io.SeekStart); seekErr != nil {
		r.logger.Warn("segment seek after write error failed",
			"camera_id", r.cameraID, "path", r.seg.Path, "offset", preOffset, "err", seekErr)
	}
	if errors.Is(err, syscall.ENOSPC) {
		r.maybeSchedulePressureLocked(firePressure)
	}
	r.closeAfterWriteFailureLocked(preOffset)
	return err
}

func (r *segmentRecorder) flushPendingLocked(firePressure *func()) error {
	if !r.active || r.file == nil {
		return nil
	}
	if len(r.pending) > 0 {
		r.seq++
		last := r.pending[len(r.pending)-1]
		candidateEndPTS := last.PTS90k + uint64(last.Duration90k)
		frag, err := fmp4.BuildVideoFragment(r.seq, 1, r.pendingBase, r.pending)
		if err != nil {
			return err
		}
		keyframe := r.pending[0].IsKeyframe
		offset := r.writtenBytes
		r.pending = r.pending[:0]
		if err := r.writeFragmentLocked(frag, firePressure); err != nil {
			return err
		}
		if keyframe {
			r.keyframes = append(r.keyframes, recordingKeyframe{timeMS: videoDurationMS(r.pendingBase), offset: offset})
		}
		r.flushedEndPTS = candidateEndPTS
	}
	return r.flushPendingAudioLocked(firePressure)
}

func (r *segmentRecorder) flushPendingAudioLocked(firePressure *func()) error {
	if !r.active || r.file == nil || len(r.pendingAudio) == 0 {
		return nil
	}
	r.seq++
	frag, err := fmp4.BuildAudioFragment(r.seq, 2, r.pendingAudioBase, r.pendingAudio)
	if err != nil {
		return err
	}
	r.pendingAudio = r.pendingAudio[:0]
	return r.writeFragmentLocked(frag, firePressure)
}

func (r *segmentRecorder) closeAfterWriteFailureLocked(preOffset int64) {
	endedAt := time.Now().UTC()
	initLen := int64(len(r.initData))
	hasMedia := preOffset > initLen

	if r.file != nil {
		if hasMedia {
			if err := r.file.Sync(); err != nil {
				r.logger.Warn("segment file sync after write failure failed", "camera_id", r.cameraID, "path", r.seg.Path, "err", err)
			}
		}
		if err := r.file.Close(); err != nil {
			r.logger.Warn("segment file close after write failure failed", "camera_id", r.cameraID, "path", r.seg.Path, "err", err)
		}
		r.file = nil
	}

	seg := r.seg
	flushedEndPTS := r.flushedEndPTS

	r.active = false
	r.writtenBytes = 0
	r.flushedEndPTS = 0
	r.pending = r.pending[:0]
	r.pendingAudio = r.pendingAudio[:0]
	r.initData = nil

	if !hasMedia {
		_ = os.Remove(seg.Path)
		return
	}

	r.catalogCompletedLocked(seg, preOffset, flushedEndPTS, endedAt)
}

func (r *segmentRecorder) finalizeLocked(endedAt time.Time, firePressure *func()) {
	if !r.active {
		return
	}
	if err := r.flushPendingLocked(firePressure); err != nil {
		r.logger.Warn("final fragment flush failed", "camera_id", r.cameraID, "segment_id", r.seg.ID, "err", err)
		if !r.active {
			return
		}
	}
	initLen := int64(len(r.initData))
	writtenBytes := r.writtenBytes
	hasMedia := writtenBytes > initLen

	if r.file != nil {
		if hasMedia {
			if err := r.file.Sync(); err != nil {
				r.logger.Warn("segment file sync failed", "camera_id", r.cameraID, "path", r.seg.Path, "err", err)
			}
		}
		if err := r.file.Close(); err != nil {
			r.logger.Warn("segment file close failed", "camera_id", r.cameraID, "path", r.seg.Path, "err", err)
		}
		r.file = nil
	}

	seg := r.seg
	flushedEndPTS := r.flushedEndPTS

	r.active = false
	r.writtenBytes = 0
	r.flushedEndPTS = 0
	r.pending = r.pending[:0]
	r.pendingAudio = r.pendingAudio[:0]
	r.initData = nil

	if !hasMedia {
		_ = os.Remove(seg.Path)
		return
	}

	sizeBytes := writtenBytes
	if info, err := os.Stat(seg.Path); err == nil {
		sizeBytes = info.Size()
	}
	r.catalogCompletedLocked(seg, sizeBytes, flushedEndPTS, endedAt)
}

func (r *segmentRecorder) catalogCompletedLocked(seg SegmentRecord, sizeBytes int64, flushedEndPTS uint64, endedAt time.Time) {
	if endedAt.Before(seg.StartedAt) {
		endedAt = seg.StartedAt
	}

	durationMS := videoDurationMS(flushedEndPTS)
	if durationMS <= 0 {
		durationMS = max(endedAt.Sub(seg.StartedAt).Milliseconds(), time.Since(r.startedMono).Milliseconds())
	} else {
		// Keep ordinary frame jitter at stop/rotation boundaries, but exclude
		// time spent waiting for a stalled source to disconnect.
		mediaEnd := seg.StartedAt.Add(time.Duration(durationMS) * time.Millisecond)
		if endedAt.Sub(mediaEnd) > time.Second {
			endedAt = mediaEnd
		}
	}

	completed := seg
	completed.EndedAt = endedAt
	completed.DurationMS = durationMS
	completed.SizeBytes = sizeBytes

	if r.catalog != nil {
		// Use a detached bounded context so graceful shutdown always finalizes SQLite rows.
		finCtx, cancel := context.WithTimeout(context.Background(), finalizeTimeout)
		defer cancel()
		if err := r.catalog.OnSegmentCompleted(finCtx, completed); err != nil {
			r.logger.Warn("catalog OnSegmentCompleted failed", "camera_id", r.cameraID, "segment_id", completed.ID, "err", err)
		}
	}
}
