package media

import (
	"bytes"
	"encoding/binary"
	"sort"

	"github.com/ghoti-cat/owl/internal/media/fmp4"
)

type recordingIndex struct {
	initData  []byte
	mimeCodec string
	keyframes []fmp4.SeekKeyframe
}

func (idx *recordingIndex) playback(atMS, durationMS, sizeBytes int64, audio bool) RecordingPlaybackInfo {
	// Bound the first read by the next GOP. AAC covering the target can
	// precede its video fragment, so start one keyframe earlier for audio.
	next := sort.Search(len(idx.keyframes), func(i int) bool { return idx.keyframes[i].TimeMS > atMS })
	first := next - 1
	if audio {
		first--
	}
	offset, end := int64(len(idx.initData)), sizeBytes
	if atMS > 0 && first >= 0 {
		offset = idx.keyframes[first].Offset
	}
	if next > 0 && next < len(idx.keyframes) {
		end = idx.keyframes[next].Offset
	}
	return RecordingPlaybackInfo{
		InitData: idx.initData, MimeCodec: idx.mimeCodec, Offset: offset, EndOffset: end,
		DurationMS: durationMS, SizeBytes: sizeBytes,
	}
}

// Store one small blob per segment. Unsigned deltas usually take five bytes
// per keyframe. Keeping the init segment here avoids seeking back to byte zero.
func (idx *recordingIndex) marshal() []byte {
	return fmp4.MarshalSeekIndex(idx.initData, idx.mimeCodec, idx.keyframes)
}

// PlaybackFromIndex resolves a completed recording without opening its MP4.
func PlaybackFromIndex(data []byte, atMS, durationMS, sizeBytes int64, audio bool) (RecordingPlaybackInfo, bool) {
	if len(data) == 0 || data[0] != 1 || sizeBytes <= 0 || durationMS < 0 {
		return RecordingPlaybackInfo{}, false
	}
	r := bytes.NewBuffer(data[1:])
	readField := func() []byte {
		n, err := binary.ReadUvarint(r)
		if err != nil || n > uint64(r.Len()) {
			return nil
		}
		return r.Next(int(n))
	}
	idx := recordingIndex{initData: readField(), mimeCodec: string(readField())}
	count, err := binary.ReadUvarint(r)
	if err != nil || count == 0 || count > uint64(r.Len()/2) || len(idx.initData) == 0 || idx.mimeCodec == "" {
		return RecordingPlaybackInfo{}, false
	}
	idx.keyframes = make([]fmp4.SeekKeyframe, count)
	var k fmp4.SeekKeyframe
	for i := range idx.keyframes {
		dt, errT := binary.ReadUvarint(r)
		dx, errX := binary.ReadUvarint(r)
		if errT != nil || errX != nil || dx == 0 || dt > uint64(durationMS-k.TimeMS) || dx >= uint64(sizeBytes-k.Offset) {
			return RecordingPlaybackInfo{}, false
		}
		k.TimeMS += int64(dt)
		k.Offset += int64(dx)
		if k.Offset < int64(len(idx.initData)) {
			return RecordingPlaybackInfo{}, false
		}
		idx.keyframes[i] = k
	}
	if r.Len() != 0 {
		return RecordingPlaybackInfo{}, false
	}
	return idx.playback(atMS, durationMS, sizeBytes, audio), true
}
