package fmp4

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"

	mfmp4 "github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	mp4codecs "github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
)

const (
	seekHeadBytes        = 32 << 10
	seekMaxWindow        = 2 << 20
	seekProbes           = 5
	seekOverlap          = 2048 // Covers a moof with all 60 video samples plus the mdat header.
	maxUnverifiedGOPMS   = 4000
	maxVerifiedGOPMS     = 15000
	maxUnverifiedAudioMS = 10000
	maxVerifiedAudioMS   = 30000
)

// RecordingInit holds the parsed fMP4 initialization segment and RFC 6381 codecs.
type RecordingInit struct {
	Data      []byte
	MimeCodec string
	HasAudio  bool
}

// SeekResult describes a located random-access start and optional GOP end offset.
type SeekResult struct {
	Init      RecordingInit
	Offset    int64
	EndOffset int64
}

func readFullAt(r io.ReaderAt, buf []byte, off int64) bool {
	n, err := r.ReadAt(buf, off)
	return n == len(buf) && (err == nil || errors.Is(err, io.EOF))
}

// ParseRecordingInit parses and validates an Owl fMP4 ftyp+moov initialization header.
func ParseRecordingInit(head []byte) (RecordingInit, bool) {
	ftyp := boxSize(head, "ftyp")
	moov := boxSize(head[ftyp:], "moov")
	if ftyp == 0 || moov == 0 {
		return RecordingInit{}, false
	}
	raw := head[:ftyp+moov]
	var decoded mfmp4.Init
	if err := decoded.Unmarshal(bytes.NewReader(raw)); err != nil || len(decoded.Tracks) < 1 || len(decoded.Tracks) > 2 {
		return RecordingInit{}, false
	}
	video := decoded.Tracks[0]
	if video.ID != 1 || video.TimeScale != VideoTimescale {
		return RecordingInit{}, false
	}
	var mime string
	switch c := video.Codec.(type) {
	case *mp4codecs.H264:
		mime = MimeCodec(TrackConfig{Codec: CodecH264, SPS: c.SPS})
	case *mp4codecs.H265:
		mime = MimeCodec(TrackConfig{Codec: CodecH265, SPS: c.SPS})
	default:
		return RecordingInit{}, false
	}
	// Clone so callers and caches do not retain the 32 KiB probe buffer.
	data := bytes.Clone(raw)
	if len(decoded.Tracks) == 1 {
		return RecordingInit{Data: data, MimeCodec: mime, HasAudio: false}, true
	}
	audio := decoded.Tracks[1]
	if _, ok := audio.Codec.(*mp4codecs.MPEG4Audio); !ok || audio.ID != 2 {
		return RecordingInit{}, false
	}
	return RecordingInit{Data: data, MimeCodec: mime + ", mp4a.40.2", HasAudio: true}, true
}

// SeekRecording locates a nearby random-access point in an unindexed Owl
// recording. Limit both seeks and bytes read, even on corrupt or very skewed
// files. A miss leaves playback to the browser's native MP4 reader.
func SeekRecording(ctx context.Context, r io.ReaderAt, size, durationMS, atMS int64) (SeekResult, bool) {
	if size <= 0 || durationMS <= 0 || atMS < 0 || ctx.Err() != nil {
		return SeekResult{}, false
	}
	head := make([]byte, min(size, seekHeadBytes))
	if !readFullAt(r, head, 0) || ctx.Err() != nil {
		return SeekResult{}, false
	}
	init, ok := ParseRecordingInit(head)
	if !ok {
		return SeekResult{}, false
	}
	begin := int64(len(init.Data))
	if begin == 0 || begin >= size {
		return SeekResult{}, false
	}
	s := newSeekBounds(atMS, begin, size, durationMS)
	s.probe(head[begin:], begin, size)
	return s.finish(ctx, r, init, begin, size, durationMS, int64(len(head)))
}

// SeekRecordingWithInit locates a nearby random-access point using a cached
// RecordingInit from a prior successful seek on the same immutable file,
// avoiding an extra seek back to byte zero on HDDs.
func SeekRecordingWithInit(ctx context.Context, r io.ReaderAt, size, durationMS, atMS int64, init RecordingInit) (SeekResult, bool) {
	begin := int64(len(init.Data))
	if begin == 0 || begin >= size || durationMS <= 0 || atMS < 0 || init.MimeCodec == "" || ctx.Err() != nil {
		return SeekResult{}, false
	}
	if atMS == 0 {
		return SeekResult{Init: init, Offset: begin}, true
	}
	s := newSeekBounds(atMS, begin, size, durationMS)
	return s.finish(ctx, r, init, begin, size, durationMS, begin)
}

func (s *seekBounds) finish(ctx context.Context, r io.ReaderAt, init RecordingInit, begin, size, durationMS, probedEnd int64) (SeekResult, bool) {
	offset := s.ready(begin, size, init.HasAudio)
	if offset == 0 && size > probedEnd {
		offset = s.search(ctx, r, begin, size, durationMS, init.HasAudio)
	}
	if offset == 0 {
		return SeekResult{}, false
	}
	return SeekResult{Init: init, Offset: offset, EndOffset: s.endOffset(size)}, true
}

func newSeekBounds(atMS, begin, size, durationMS int64) seekBounds {
	return seekBounds{
		target: min(atMS, durationMS-1),
		low:    seekPoint{begin, 0},
		high:   seekPoint{size, durationMS},
	}
}

func (s seekBounds) haveLatest(size int64) bool {
	if s.latest.offset == 0 {
		return false
	}
	gap := s.target - s.latest.ms
	if gap <= maxUnverifiedGOPMS {
		return true
	}
	if gap > maxVerifiedGOPMS {
		return false
	}
	if s.low.offset >= s.latest.offset && s.target-s.low.ms <= maxUnverifiedGOPMS && s.covered(s.latest.offset, s.low.offset) {
		return true
	}
	return (s.highReal && s.covered(s.latest.offset, s.high.offset)) || s.covered(s.latest.offset, size)
}

func (s seekBounds) ready(begin, size int64, audio bool) int64 {
	if !s.haveLatest(size) {
		return 0
	}
	if s.latest.ms == 0 {
		return begin
	}
	if !audio {
		return s.latest.offset
	}
	// AAC covering the target can precede its video fragment.
	if s.previous.offset == 0 {
		return 0
	}
	gap := s.target - s.previous.ms
	if gap <= maxUnverifiedAudioMS {
		return s.previous.offset
	}
	if gap <= maxVerifiedAudioMS && s.covered(s.previous.offset, s.latest.offset) {
		return s.previous.offset
	}
	return 0
}

func (s seekBounds) endOffset(size int64) int64 {
	if s.nextSync.offset > s.latest.offset && s.covered(s.latest.offset, s.nextSync.offset) {
		return s.nextSync.offset
	}
	if s.latest.offset > 0 && s.nextSync.offset == 0 && s.covered(s.latest.offset, size) {
		return size
	}
	return 0
}

func (s *seekBounds) search(ctx context.Context, r io.ReaderAt, begin, size, durationMS int64, audio bool) int64 {
	// Aim for two seconds per read. The 1 MiB floor keeps several GOPs
	// in view during motion bursts on otherwise low-bitrate recordings.
	width := min(size-begin, seekMaxWindow, max(1<<20, (size-begin)/durationMS*2000))
	buf := make([]byte, width)
	end := s.estimate(*s) + seekOverlap
	for range seekProbes {
		start := max(begin, min(size, end)-width)
		if ctx.Err() != nil {
			break
		}
		if !readFullAt(r, buf, start) || ctx.Err() != nil {
			break
		}
		before := *s
		s.probe(buf, start, size)
		if offset := s.ready(begin, size, audio); offset != 0 {
			return offset
		}
		switch {
		case s.haveLatest(size):
			// Target sync fragment is known; step backward for AAC preroll.
			anchor := min(start, s.latest.offset)
			if anchor <= begin {
				return 0
			}
			end = anchor + seekOverlap
		case before.samePoints(*s) || s.target-s.low.ms <= 1000:
			// Inside a large mdat or a delta fragment.
			if start == begin {
				return 0
			}
			end = start + seekOverlap
		default:
			end = s.estimate(before) + seekOverlap
		}
	}
	return 0
}

func boxSize(b []byte, kind string) int {
	if len(b) < 8 || string(b[4:8]) != kind {
		return 0
	}
	n := int(binary.BigEndian.Uint32(b))
	if n < 8 || n > len(b) {
		return 0
	}
	return n
}

type seekPoint struct{ offset, ms int64 }

type byteRange struct{ start, end int64 }

type seekBounds struct {
	target           int64
	low, high        seekPoint // Video fragments bracketing the target, including non-sync fragments.
	highReal         bool      // True once high comes from a real video fragment rather than EOF.
	latest, previous seekPoint // Last two sync fragments at or before the target.
	nextSync         seekPoint // Earliest sync fragment strictly after the target.
	scanned          []byteRange
}

func (s seekBounds) samePoints(other seekBounds) bool {
	return s.low == other.low && s.high == other.high && s.latest == other.latest && s.previous == other.previous
}

func (s *seekBounds) recordScanned(start, end int64) {
	if end <= start {
		return
	}
	merged := byteRange{start, end}
	out := make([]byteRange, 0, len(s.scanned)+1)
	inserted := false
	for _, cur := range s.scanned {
		if cur.end < merged.start {
			out = append(out, cur)
			continue
		}
		if merged.end < cur.start {
			if !inserted {
				out = append(out, merged)
				inserted = true
			}
			out = append(out, cur)
			continue
		}
		merged.start = min(merged.start, cur.start)
		merged.end = max(merged.end, cur.end)
	}
	if !inserted {
		out = append(out, merged)
	}
	s.scanned = out
}

func (s seekBounds) covered(a, b int64) bool {
	for _, r := range s.scanned {
		if r.start <= a && b <= r.end {
			return true
		}
	}
	return false
}

func (s seekBounds) estimate(before seekBounds) int64 {
	project := func(a, b seekPoint) int64 {
		fraction := float64(s.target-a.ms) / float64(b.ms-a.ms)
		return a.offset + int64(fraction*float64(b.offset-a.offset))
	}
	// Use the most recent local bitrate when it predicts an offset inside
	// the known bounds. Otherwise interpolate across the entire interval.
	var guess int64
	if s.low.ms > before.low.ms {
		guess = project(before.low, s.low)
	} else if s.high.ms < before.high.ms {
		guess = project(s.high, before.high)
	}
	if guess > s.low.offset && guess < s.high.offset {
		return guess
	}
	return project(s.low, s.high)
}

func (s *seekBounds) probe(b []byte, start, size int64) {
	bufEnd := start + int64(len(b))
	covEnd := bufEnd - seekOverlap
	if bufEnd == size {
		covEnd = size
	}
	s.recordScanned(start, covEnd)

	for pos := 0; pos+8 <= len(b); pos += 8 {
		i := bytes.Index(b[pos+4:], []byte("moof"))
		if i < 0 {
			break
		}
		pos += i
		offset := start + int64(pos)
		ms, sync, ok := videoFragment(b[pos:], size-offset)
		if !ok {
			continue
		}
		p := seekPoint{offset, ms}
		if ms > s.target {
			if offset < s.high.offset {
				s.high = p
				s.highReal = true
			}
			if sync && (s.nextSync.offset == 0 || offset < s.nextSync.offset) {
				s.nextSync = p
			}
			continue
		}
		if offset > s.low.offset {
			s.low = p
		}
		if sync && offset > s.latest.offset {
			s.previous, s.latest = s.latest, p
		} else if sync && offset < s.latest.offset && offset > s.previous.offset {
			s.previous = p
		}
	}
}

// A moof string may appear inside compressed data. Require the track, timing,
// run and following mdat to agree with the single-track Owl muxer layout.
func videoFragment(b []byte, remaining int64) (ms int64, sync, ok bool) {
	n := boxSize(b, "moof")
	if n == 0 || n+8 > seekOverlap || n+8 > len(b) || string(b[n+4:n+8]) != "mdat" {
		return 0, false, false
	}
	mdat := int64(binary.BigEndian.Uint32(b[n:]))
	if mdat <= 8 || int64(n)+mdat > remaining {
		return 0, false, false
	}
	traf, _ := FindBox(b[8:n], "traf")
	tfhd, _ := FindBox(traf, "tfhd")
	tfdt, _ := FindBox(traf, "tfdt")
	trun, _ := FindBox(traf, "trun")
	be := binary.BigEndian
	if len(tfhd) != 8 || be.Uint32(tfhd[4:]) != 1 || len(tfdt) != 12 || tfdt[0] != 1 || len(trun) < 20 {
		return 0, false, false
	}
	// Owl writes trun v1 with data offset, sample duration and size.
	flags := be.Uint32(trun)
	if flags&^0xc00 != 0x01000301 || int(be.Uint32(trun[8:])) != n+8 {
		return 0, false, false
	}
	stride := 8 // duration, size, optional flags and composition offset
	if flags&0x400 != 0 {
		stride += 4
	}
	if flags&0x800 != 0 {
		stride += 4
	}
	if int64(be.Uint32(trun[4:]))*int64(stride) != int64(len(trun)-12) {
		return 0, false, false
	}
	for i := 12; i < len(trun); i += stride {
		mdat -= int64(be.Uint32(trun[i+4:]))
	}
	ms = int64(be.Uint64(tfdt[4:]) / (VideoTimescale / 1000))
	sync = flags&0x400 == 0 || be.Uint32(trun[20:])&0x10000 == 0
	return ms, sync, mdat == 8
}
