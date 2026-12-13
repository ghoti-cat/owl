package fmp4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"

	mfmp4 "github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	mp4codecs "github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
)

var (
	// Valid Baseline H.264 320x180 SPS & PPS NALUs.
	testH264SPS = []byte{0x67, 0x42, 0xC0, 0x1E, 0xD9, 0x01, 0x41, 0xFB, 0x01, 0x10, 0x00, 0x00, 0x03, 0x00, 0x10, 0x00, 0x00, 0x03, 0x01, 0x40, 0xF1, 0x62, 0xE4, 0x80}
	testH264PPS = []byte{0x68, 0xCE, 0x3C, 0x80}

	// Valid HEVC Main Profile Level 4.0 (1920x1080) VPS, SPS, PPS NALUs.
	testH265VPS = []byte{0x40, 0x01, 0x0C, 0x01, 0xFF, 0xFF, 0x01, 0x60, 0x00, 0x00, 0x03, 0x00, 0x90, 0x00, 0x00, 0x03, 0x00, 0x00, 0x03, 0x00, 0x78, 0xAC, 0x09}
	testH265SPS = []byte{
		0x42, 0x01, 0x01, 0x01, 0x60, 0x00, 0x00, 0x03,
		0x00, 0x90, 0x00, 0x00, 0x03, 0x00, 0x00, 0x03,
		0x00, 0x78, 0xa0, 0x03, 0xc0, 0x80, 0x10, 0xe5,
		0x96, 0x66, 0x69, 0x24, 0xca, 0xe0, 0x10, 0x00,
		0x00, 0x03, 0x00, 0x10, 0x00, 0x00, 0x03, 0x01,
		0xe0, 0x80,
	}
	testH265PPS = []byte{0x44, 0x01, 0xC1, 0x72, 0xB4, 0x62, 0x40}
)

func TestBuildInitSegmentH264AndAAC(t *testing.T) {
	tracks := []TrackConfig{
		{
			TrackID: 1,
			Codec:   CodecH264,
			Width:   1280,
			Height:  720,
			SPS:     testH264SPS,
			PPS:     testH264PPS,
		},
		{
			TrackID:    2,
			Codec:      CodecAAC,
			SampleRate: 48000,
			Channels:   2,
		},
	}

	initSeg, err := BuildInitSegment(tracks)
	if err != nil {
		t.Fatalf("BuildInitSegment failed: %v", err)
	}

	topBoxes, err := ParseBoxes(initSeg)
	if err != nil {
		t.Fatalf("ParseBoxes failed: %v", err)
	}
	if len(topBoxes) != 2 || topBoxes[0].Type != "ftyp" || topBoxes[1].Type != "moov" {
		t.Fatalf("unexpected top boxes: %+v", topBoxes)
	}

	// Round-trip through mediacommon fmp4.Init.Unmarshal to guarantee ISO BMFF validity.
	var decoded mfmp4.Init
	if err := decoded.Unmarshal(bytes.NewReader(initSeg)); err != nil {
		t.Fatalf("mediacommon Init.Unmarshal failed: %v", err)
	}
	if len(decoded.Tracks) != 2 {
		t.Fatalf("decoded tracks = %d, want 2", len(decoded.Tracks))
	}
	if h264Codec, ok := decoded.Tracks[0].Codec.(*mp4codecs.H264); !ok || !bytes.Equal(h264Codec.SPS, testH264SPS) {
		t.Errorf("track 0 codec mismatch: %T", decoded.Tracks[0].Codec)
	}
	if aacCodec, ok := decoded.Tracks[1].Codec.(*mp4codecs.MPEG4Audio); !ok || aacCodec.Config.SampleRate != 48000 || aacCodec.Config.ChannelConfig != 2 {
		t.Errorf("track 1 codec mismatch: %+v", decoded.Tracks[1].Codec)
	}

	if got := CombinedMimeCodec(tracks); got != "avc1.42C01E, mp4a.40.2" {
		t.Errorf("CombinedMimeCodec = %q, want %q", got, "avc1.42C01E, mp4a.40.2")
	}
}

func TestBuildInitSegmentH265(t *testing.T) {
	tc := TrackConfig{
		TrackID: 1,
		Codec:   CodecH265,
		Width:   1920,
		Height:  1080,
		VPS:     testH265VPS,
		SPS:     testH265SPS,
		PPS:     testH265PPS,
	}

	initSeg, err := BuildInitSegment([]TrackConfig{tc})
	if err != nil {
		t.Fatalf("BuildInitSegment h265 failed: %v", err)
	}
	if !bytes.Contains(initSeg, []byte("hvc1")) || !bytes.Contains(initSeg, []byte("hvcC")) {
		t.Fatalf("h265 init segment missing hvc1/hvcC")
	}
	var decoded mfmp4.Init
	if err := decoded.Unmarshal(bytes.NewReader(initSeg)); err != nil {
		t.Fatalf("mediacommon Init.Unmarshal h265 failed: %v", err)
	}
	if len(decoded.Tracks) != 1 {
		t.Fatalf("decoded tracks = %d, want 1", len(decoded.Tracks))
	}
	if got := MimeCodec(tc); got != "hvc1.1.6.L120.90" {
		t.Errorf("MimeCodec(h265) = %q, want %q", got, "hvc1.1.6.L120.90")
	}
}

func TestBuildVideoFragmentDataOffsetFlagsAndPTSOffset(t *testing.T) {
	sample1 := []byte{0x00, 0x00, 0x00, 0x04, 0x65, 0x88, 0x84, 0x21}
	sample2 := []byte{0x00, 0x00, 0x00, 0x03, 0x41, 0x9A, 0x22}

	frag, err := BuildVideoFragment(7, 1, 900000, []VideoSample{
		{PTS90k: 900000, PTSOffset: 3000, Duration90k: 9000, DataAVCC: sample1, IsKeyframe: true},
		{PTS90k: 909000, PTSOffset: -1500, Duration90k: 9000, DataAVCC: sample2, IsKeyframe: false},
	})
	if err != nil {
		t.Fatalf("BuildVideoFragment failed: %v", err)
	}

	boxes, err := ParseBoxes(frag)
	if err != nil {
		t.Fatalf("ParseBoxes fragment: %v", err)
	}
	if len(boxes) != 2 || boxes[0].Type != "moof" || boxes[1].Type != "mdat" {
		t.Fatalf("unexpected fragment boxes: %+v", boxes)
	}

	var parts mfmp4.Parts
	if err := parts.Unmarshal(frag); err != nil {
		t.Fatalf("mediacommon Parts.Unmarshal failed: %v", err)
	}
	if len(parts) != 1 || parts[0].SequenceNumber != 7 || len(parts[0].Tracks) != 1 {
		t.Fatalf("unexpected decoded parts: %+v", parts)
	}
	tr := parts[0].Tracks[0]
	if tr.ID != 1 || tr.BaseTime != 900000 || len(tr.Samples) != 2 {
		t.Fatalf("unexpected decoded part track: %+v", tr)
	}
	if tr.Samples[0].IsNonSyncSample || !tr.Samples[1].IsNonSyncSample {
		t.Errorf("unexpected sync flags: s0=%v s1=%v", tr.Samples[0].IsNonSyncSample, tr.Samples[1].IsNonSyncSample)
	}
	if tr.Samples[0].PTSOffset != 3000 || tr.Samples[1].PTSOffset != -1500 {
		t.Errorf("PTSOffset = (%d, %d), want (3000, -1500)", tr.Samples[0].PTSOffset, tr.Samples[1].PTSOffset)
	}
	if !bytes.Equal(tr.Samples[0].Payload, sample1) || !bytes.Equal(tr.Samples[1].Payload, sample2) {
		t.Errorf("sample payload mismatch after round-trip")
	}
}

func TestBuildValidationErrors(t *testing.T) {
	if _, err := BuildInitSegment(nil); !errors.Is(err, ErrInvalidTrack) {
		t.Errorf("expected ErrInvalidTrack for empty tracks, got %v", err)
	}
	if _, err := BuildInitSegment([]TrackConfig{{Codec: CodecH264}}); !errors.Is(err, ErrInvalidTrack) {
		t.Errorf("expected ErrInvalidTrack for missing SPS/PPS, got %v", err)
	}
	if _, err := BuildVideoFragment(1, 1, 0, nil); !errors.Is(err, ErrNoSamples) {
		t.Errorf("expected ErrNoSamples, got %v", err)
	}
	if _, err := BuildAudioFragment(1, 2, 0, nil); !errors.Is(err, ErrNoSamples) {
		t.Errorf("expected ErrNoSamples for audio, got %v", err)
	}
}

func TestBuildAudioFragmentTrackIDAndSyncFlags(t *testing.T) {
	frame1 := []byte{0x21, 0x10, 0x04, 0x60, 0x8C, 0x1C}
	frame2 := []byte{0x21, 0x10, 0x04, 0x61, 0x8D, 0x1D, 0x00}

	frag, err := BuildAudioFragment(4, 2, 2048, []AudioSample{
		{PTS: 2048, Duration: 1024, Data: frame1},
		{PTS: 3072, Duration: 0, Data: frame2}, // default duration 1024
	})
	if err != nil {
		t.Fatalf("BuildAudioFragment failed: %v", err)
	}

	boxes, err := ParseBoxes(frag)
	if err != nil {
		t.Fatalf("ParseBoxes audio fragment: %v", err)
	}
	if len(boxes) != 2 || boxes[0].Type != "moof" || boxes[1].Type != "mdat" {
		t.Fatalf("unexpected audio fragment boxes: %+v", boxes)
	}

	var parts mfmp4.Parts
	if err := parts.Unmarshal(frag); err != nil {
		t.Fatalf("mediacommon Parts.Unmarshal audio failed: %v", err)
	}
	if len(parts) != 1 || parts[0].SequenceNumber != 4 || len(parts[0].Tracks) != 1 {
		t.Fatalf("unexpected audio part: %+v", parts)
	}
	tr := parts[0].Tracks[0]
	if tr.ID != 2 || tr.BaseTime != 2048 || len(tr.Samples) != 2 {
		t.Fatalf("unexpected audio track: %+v", tr)
	}
	if tr.Samples[0].Duration != 1024 || tr.Samples[1].Duration != 1024 {
		t.Errorf("audio durations = (%d, %d), want (1024, 1024)", tr.Samples[0].Duration, tr.Samples[1].Duration)
	}
	if tr.Samples[0].IsNonSyncSample || tr.Samples[1].IsNonSyncSample {
		t.Errorf("audio samples should be sync samples")
	}
	if !bytes.Equal(tr.Samples[0].Payload, frame1) || !bytes.Equal(tr.Samples[1].Payload, frame2) {
		t.Errorf("audio sample payloads mismatch")
	}

	// Verify tfhd track ID is directly inspectable via FindBox.
	moof, err := FindBox(frag, "moof")
	if err != nil {
		t.Fatalf("FindBox moof: %v", err)
	}
	traf, err := FindBox(moof, "traf")
	if err != nil {
		t.Fatalf("FindBox traf: %v", err)
	}
	tfhd, err := FindBox(traf, "tfhd")
	if err != nil {
		t.Fatalf("FindBox tfhd: %v", err)
	}
	if got := binary.BigEndian.Uint32(tfhd[4:8]); got != 2 {
		t.Errorf("tfhd trackID = %d, want 2", got)
	}
}
