// Package fmp4 builds ISO BMFF fragmented MP4 initialization and media segments
// using github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4.
package fmp4

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	mfmp4 "github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4/seekablebuffer"
	mp4codecs "github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
)

const (
	// VideoTimescale is the standard 90 kHz video clock rate used by RTP and fMP4.
	VideoTimescale = 90000

	// CodecH264 identifies an H.264 / AVC video track.
	CodecH264 = "h264"
	// CodecH265 identifies an H.265 / HEVC video track.
	CodecH265 = "h265"
	// CodecAAC identifies an AAC audio track.
	CodecAAC = "aac"
)

var (
	// ErrInvalidTrack indicates an incomplete or unsupported track configuration.
	ErrInvalidTrack = errors.New("fmp4: invalid track configuration")
	// ErrNoSamples indicates that BuildVideoFragment or BuildAudioFragment was called without samples.
	ErrNoSamples = errors.New("fmp4: no samples provided")
)

// TrackConfig describes an elementary stream track for an fMP4 initialization segment.
type TrackConfig struct {
	TrackID     uint32
	Codec       string // "h264", "h265", or "aac"
	Timescale   uint32 // Defaults to 90000 for video, SampleRate (or 48000) for AAC
	Width       uint16
	Height      uint16
	SPS         []byte // Raw H.264 or H.265 SPS NALU (without Annex-B start code)
	PPS         []byte // Raw H.264 or H.265 PPS NALU
	VPS         []byte // Raw H.265 VPS NALU
	SampleRate  uint32 // AAC audio sample rate (e.g. 48000)
	Channels    uint16 // AAC channel count (e.g. 1 or 2)
	AudioConfig []byte // Raw MPEG-4 AudioSpecificConfig; auto-built if empty
}

// VideoSample is a single video access unit encoded as 4-byte length-prefixed NALUs.
type VideoSample struct {
	PTS90k      uint64
	PTSOffset   int32
	Duration90k uint32
	DataAVCC    []byte
	IsKeyframe  bool
}

// AudioSample is a single raw AAC audio frame (without ADTS header).
// PTS and Duration are expressed in the audio track timescale (sample rate, typically 1024 samples per frame).
type AudioSample struct {
	PTS      uint64
	Duration uint32
	Data     []byte
}

// CanonicalCodec normalizes codec names across SDP, fMP4, and ffprobe into lowercase identifiers.
func CanonicalCodec(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "h264", "avc", "avc1":
		return CodecH264
	case "h265", "hevc", "hvc1", "hev1":
		return CodecH265
	case "mjpeg", "jpeg":
		return "mjpeg"
	case "mpeg4", "mp4v-es":
		return "mpeg4"
	case "aac", "mpeg4-generic", "mp4a", "mp4a-latm":
		return CodecAAC
	case "pcma", "pcm_alaw":
		return "pcma"
	case "pcmu", "pcm_mulaw":
		return "pcmu"
	case "opus":
		return "opus"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

// MimeCodec returns the RFC 6381 codec string (e.g. "avc1.640028", "hvc1.1.6.L93.B0", "mp4a.40.2").
func MimeCodec(tc TrackConfig) string {
	switch CanonicalCodec(tc.Codec) {
	case CodecH264:
		if len(tc.SPS) >= 4 {
			return fmt.Sprintf("avc1.%02X%02X%02X", tc.SPS[1], tc.SPS[2], tc.SPS[3])
		}
		return "avc1.42E01E"
	case CodecH265:
		return hevcMimeCodec(tc.SPS)
	case CodecAAC:
		return "mp4a.40.2"
	default:
		return ""
	}
}

// CombinedMimeCodec joins RFC 6381 codec strings for all tracks in MIME parameter order.
func CombinedMimeCodec(tracks []TrackConfig) string {
	parts := make([]string, 0, len(tracks))
	for _, tc := range tracks {
		if c := MimeCodec(tc); c != "" {
			parts = append(parts, c)
		}
	}
	return strings.Join(parts, ", ")
}

// BuildInitSegment constructs a complete ISO BMFF fMP4 initialization segment (ftyp + moov).
func BuildInitSegment(tracks []TrackConfig) ([]byte, error) {
	if len(tracks) == 0 {
		return nil, fmt.Errorf("%w: at least one track is required", ErrInvalidTrack)
	}

	initTracks := make([]*mfmp4.InitTrack, 0, len(tracks))
	for i, tc := range tracks {
		it, err := toInitTrack(tc, uint32(i+1))
		if err != nil {
			return nil, err
		}
		initTracks = append(initTracks, it)
	}

	var buf seekablebuffer.Buffer
	if err := (mfmp4.Init{Tracks: initTracks}).Marshal(&buf); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidTrack, err)
	}
	return buf.Bytes(), nil
}

// BuildVideoFragment constructs a complete fMP4 media fragment (moof + mdat) for one video track.
func BuildVideoFragment(seq uint32, trackID uint32, baseDecodeTime90k uint64, samples []VideoSample) ([]byte, error) {
	if len(samples) == 0 {
		return nil, ErrNoSamples
	}
	if trackID == 0 {
		trackID = 1
	}
	partSamples := make([]*mfmp4.Sample, len(samples))
	for i, s := range samples {
		dur := s.Duration90k
		if dur == 0 {
			dur = VideoTimescale / 30
		}
		partSamples[i] = &mfmp4.Sample{
			Duration:        dur,
			PTSOffset:       s.PTSOffset,
			IsNonSyncSample: !s.IsKeyframe,
			Payload:         s.DataAVCC,
		}
	}
	return marshalPart(seq, trackID, baseDecodeTime90k, partSamples)
}

// BuildAudioFragment constructs a complete fMP4 media fragment (moof + mdat) for one AAC audio track.
func BuildAudioFragment(seq uint32, trackID uint32, baseDecodeTime uint64, samples []AudioSample) ([]byte, error) {
	if len(samples) == 0 {
		return nil, ErrNoSamples
	}
	if trackID == 0 {
		trackID = 2
	}
	partSamples := make([]*mfmp4.Sample, len(samples))
	for i, s := range samples {
		dur := s.Duration
		if dur == 0 {
			dur = 1024
		}
		partSamples[i] = &mfmp4.Sample{
			Duration: dur,
			Payload:  s.Data,
		}
	}
	return marshalPart(seq, trackID, baseDecodeTime, partSamples)
}

func marshalPart(seq, trackID uint32, baseTime uint64, samples []*mfmp4.Sample) ([]byte, error) {
	if seq == 0 {
		seq = 1
	}
	var buf seekablebuffer.Buffer
	part := mfmp4.Part{
		SequenceNumber: seq,
		Tracks: []*mfmp4.PartTrack{
			{
				ID:       int(trackID),
				BaseTime: baseTime,
				Samples:  samples,
			},
		},
	}
	if err := part.Marshal(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func toInitTrack(tc TrackConfig, defaultID uint32) (*mfmp4.InitTrack, error) {
	id := tc.TrackID
	if id == 0 {
		id = defaultID
	}
	switch CanonicalCodec(tc.Codec) {
	case CodecH264:
		if len(tc.SPS) < 4 || len(tc.PPS) == 0 {
			return nil, fmt.Errorf("%w: h264 track requires valid SPS and PPS", ErrInvalidTrack)
		}
		ts := tc.Timescale
		if ts == 0 {
			ts = VideoTimescale
		}
		return &mfmp4.InitTrack{
			ID:        int(id),
			TimeScale: ts,
			Codec: &mp4codecs.H264{
				SPS: tc.SPS,
				PPS: tc.PPS,
			},
		}, nil
	case CodecH265:
		if len(tc.VPS) == 0 || len(tc.SPS) < 2 || len(tc.PPS) == 0 {
			return nil, fmt.Errorf("%w: h265 track requires valid VPS, SPS, and PPS", ErrInvalidTrack)
		}
		ts := tc.Timescale
		if ts == 0 {
			ts = VideoTimescale
		}
		return &mfmp4.InitTrack{
			ID:        int(id),
			TimeScale: ts,
			Codec: &mp4codecs.H265{
				VPS: tc.VPS,
				SPS: tc.SPS,
				PPS: tc.PPS,
			},
		}, nil
	case CodecAAC:
		var asc mpeg4audio.AudioSpecificConfig
		if len(tc.AudioConfig) > 0 {
			if err := asc.Unmarshal(tc.AudioConfig); err != nil {
				return nil, fmt.Errorf("%w: invalid AAC AudioSpecificConfig: %w", ErrInvalidTrack, err)
			}
		} else {
			sr := int(tc.SampleRate)
			if sr == 0 {
				sr = 48000
			}
			ch := tc.Channels
			if ch == 0 {
				ch = 2
			}
			asc = mpeg4audio.AudioSpecificConfig{
				Type:          mpeg4audio.ObjectTypeAACLC,
				SampleRate:    sr,
				ChannelConfig: uint8(min(ch, 7)),
			}
		}
		ts := tc.Timescale
		if ts == 0 {
			ts = uint32(asc.SampleRate)
		}
		return &mfmp4.InitTrack{
			ID:        int(id),
			TimeScale: ts,
			Codec: &mp4codecs.MPEG4Audio{
				Config: asc,
			},
		}, nil
	default:
		return nil, fmt.Errorf("%w: unsupported codec %q", ErrInvalidTrack, tc.Codec)
	}
}

func hevcMimeCodec(sps []byte) string {
	var parsed h265.SPS
	if err := parsed.Unmarshal(sps); err != nil {
		return "hvc1.1.6.L93.B0"
	}
	ptl := parsed.ProfileTierLevel
	tierChar := "L"
	if ptl.GeneralTierFlag != 0 {
		tierChar = "H"
	}
	var compatRev uint32
	for i, flag := range ptl.GeneralProfileCompatibilityFlag {
		if flag {
			compatRev |= 1 << i
		}
	}
	var c0, c1 byte
	if ptl.GeneralProgressiveSourceFlag {
		c0 |= 1 << 7
	}
	if ptl.GeneralInterlacedSourceFlag {
		c0 |= 1 << 6
	}
	if ptl.GeneralNonPackedConstraintFlag {
		c0 |= 1 << 5
	}
	if ptl.GeneralFrameOnlyConstraintFlag {
		c0 |= 1 << 4
	}
	if ptl.GeneralMax12bitConstraintFlag {
		c0 |= 1 << 3
	}
	if ptl.GeneralMax10bitConstraintFlag {
		c0 |= 1 << 2
	}
	if ptl.GeneralMax8bitConstraintFlag {
		c0 |= 1 << 1
	}
	if ptl.GeneralMax422ChromeConstraintFlag {
		c0 |= 1 << 0
	}
	if ptl.GeneralMax420ChromaConstraintFlag {
		c1 |= 1 << 7
	}
	if ptl.GeneralMaxMonochromeConstraintFlag {
		c1 |= 1 << 6
	}
	if ptl.GeneralIntraConstraintFlag {
		c1 |= 1 << 5
	}
	if ptl.GeneralOnePictureOnlyConstraintFlag {
		c1 |= 1 << 4
	}
	if ptl.GeneralLowerBitRateConstraintFlag {
		c1 |= 1 << 3
	}
	if ptl.GeneralMax14BitConstraintFlag {
		c1 |= 1 << 2
	}
	if c1 != 0 {
		return fmt.Sprintf("hvc1.%d.%X.%s%d.%02X.%02X", ptl.GeneralProfileIdc, compatRev, tierChar, ptl.GeneralLevelIdc, c0, c1)
	}
	return fmt.Sprintf("hvc1.%d.%X.%s%d.%02X", ptl.GeneralProfileIdc, compatRev, tierChar, ptl.GeneralLevelIdc, c0)
}

// BoxHeader describes a single ISO BMFF box header parsed from a byte slice.
type BoxHeader struct {
	Type   string
	Offset int
	Size   int
	Header int
}

// ParseBoxes scans top-level ISO BMFF boxes in data and returns their headers.
func ParseBoxes(data []byte) ([]BoxHeader, error) {
	var boxes []BoxHeader
	for offset := 0; offset < len(data); {
		if len(data)-offset < 8 {
			return nil, fmt.Errorf("fmp4: truncated box header at offset %d", offset)
		}
		size32 := binary.BigEndian.Uint32(data[offset : offset+4])
		boxType := string(data[offset+4 : offset+8])
		headerLen, size := 8, int(size32)
		switch size32 {
		case 0:
			size = len(data) - offset
		case 1:
			if len(data)-offset < 16 {
				return nil, fmt.Errorf("fmp4: truncated extended size for %q at offset %d", boxType, offset)
			}
			size64 := binary.BigEndian.Uint64(data[offset+8 : offset+16])
			if size64 < 16 || size64 > uint64(len(data)-offset) {
				return nil, fmt.Errorf("fmp4: invalid extended box size %d for %q", size64, boxType)
			}
			headerLen, size = 16, int(size64)
		default:
			if size < 8 || size > len(data)-offset {
				return nil, fmt.Errorf("fmp4: invalid box size %d for %q at offset %d", size32, boxType, offset)
			}
		}
		boxes = append(boxes, BoxHeader{Type: boxType, Offset: offset, Size: size, Header: headerLen})
		offset += size
	}
	return boxes, nil
}

// FindBox returns the payload slice of the first top-level box matching boxType.
func FindBox(data []byte, boxType string) ([]byte, error) {
	boxes, err := ParseBoxes(data)
	if err != nil {
		return nil, err
	}
	for _, b := range boxes {
		if b.Type == boxType {
			return data[b.Offset+b.Header : b.Offset+b.Size], nil
		}
	}
	return nil, fmt.Errorf("fmp4: box %q not found", boxType)
}
