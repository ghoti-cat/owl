package media

import (
	"bytes"
	"os"
	"slices"
	"testing"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	mfmp4 "github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"

	"github.com/ghoti-cat/owl/internal/media/fmp4"
	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

func TestRecordingAcrossTrailingSEIChanges(t *testing.T) {
	_, p, catalog := newRecordingTestHub(t)
	track := &rtsp.MediaTrack{
		Type: "video", Codec: fmp4.CodecH264, ClockRate: fmp4.VideoTimescale,
		PayloadType: 96, SPS: rtsp.SyntheticH264SPS, PPS: rtsp.SyntheticH264PPS,
	}
	p.beginSession()
	session := newRTSPVideoSession(p, "synthetic", track, nil)
	encoder := rtsp.NewH264Packetizer(track.PayloadType, 1, 1124)
	const frames = 40
	const step = fmp4.VideoTimescale / 20
	send := func(frame int, nalus [][]byte) {
		for _, pkt := range encoder.Packetize(nalus, uint64(frame*step)) {
			session.onPacket(t.Context(), pkt)
		}
	}

	// Repeat identical pictures on one connection. Only the middle GOP
	// carries extra, independently marked SEI packets like a Tapo stream.
	sei := []byte("\x06\x05\x10synthetic-camera\x80")
	var pictures [frames]h264.AVCC
	pictures[0] = h264.AVCC{sei, rtsp.SyntheticH264IDR}
	for i := 1; i < frames; i++ {
		slice := append(bytes.Clone(rtsp.SyntheticH264PSlice), byte(i))
		if i == 9 || i == 29 {
			// The single-packet picture immediately before a fragmented
			// picture must survive with its original timestamp and payload.
			slice = append(slice, bytes.Repeat([]byte{0x55}, 1200)...)
		}
		pictures[i] = h264.AVCC{slice}
	}
	for gop := range 3 {
		for i, picture := range pictures {
			send(gop*frames+i, picture)
			if gop == 1 && i%3 == 0 {
				send(gop*frames+i, [][]byte{sei})
			}
		}
	}
	_ = p.endSession()
	p.recorder.Finalize()

	segments := catalog.completedCopy()
	if len(segments) != 1 || segments[0].DurationMS != 6000 {
		t.Fatalf("expected one six-second recording, got %+v", segments)
	}
	raw, err := os.ReadFile(segments[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	header, ok := fmp4.ParseRecordingInit(raw)
	if !ok {
		t.Fatal("invalid recording header")
	}
	var parts mfmp4.Parts
	if err := parts.Unmarshal(raw[len(header.Data):]); err != nil {
		t.Fatal(err)
	}
	if len(parts) != 3 {
		t.Fatalf("got %d fragments, want 3", len(parts))
	}
	for gop, part := range parts {
		if len(part.Tracks) != 1 || part.Tracks[0].BaseTime != uint64(gop*frames*step) || len(part.Tracks[0].Samples) != frames {
			t.Fatalf("unexpected fragment layout for GOP %d: %+v", gop, part.Tracks)
		}
		for i, sample := range part.Tracks[0].Samples {
			if sample.Duration != step || sample.PTSOffset != 0 || sample.IsNonSyncSample != (i != 0) {
				t.Fatalf("GOP %d frame %d: duration=%d offset=%d non-sync=%t", gop, i, sample.Duration, sample.PTSOffset, sample.IsNonSyncSample)
			}
			var got h264.AVCC
			if err := got.Unmarshal(sample.Payload); err != nil || !slices.EqualFunc(got, pictures[i], bytes.Equal) {
				t.Fatalf("GOP %d frame %d: got %x, want %x, error %v", gop, i, got, pictures[i], err)
			}
		}
	}
}
