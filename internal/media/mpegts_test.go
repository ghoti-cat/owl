package media

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts"
	tscodecs "github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts/codecs"

	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

const pts33Wrap = uint64(1) << 33

func buildSyntheticMPEGTS(t *testing.T) []byte {
	t.Helper()

	videoTrack := &mpegts.Track{Codec: &tscodecs.H264{}}
	audioTrack := &mpegts.Track{
		Codec: &tscodecs.MPEG4Audio{
			Type:          mpeg4audio.ObjectTypeAACLC,
			SampleRate:    16000,
			ChannelConfig: 1,
		},
	}

	var buf bytes.Buffer
	w := &mpegts.Writer{W: &buf, Tracks: []*mpegts.Track{videoTrack, audioTrack}}
	if err := w.Initialize(); err != nil {
		t.Fatalf("mpegts.Writer.Initialize: %v", err)
	}

	// Video frame 1 (IDR) spanning >1 TS packet to test multi-packet PES reassembly.
	bigIDR := make([]byte, 300)
	copy(bigIDR, rtsp.SyntheticH264IDR)
	if err := w.WriteH264(videoTrack, 9000, 9000, [][]byte{rtsp.SyntheticH264SPS, rtsp.SyntheticH264PPS, bigIDR}); err != nil {
		t.Fatalf("WriteH264 IDR: %v", err)
	}

	// Audio PES with 2 ADTS AAC-LC 16kHz mono frames.
	if err := w.WriteMPEG4Audio(audioTrack, 9000, [][]byte{rtsp.SyntheticAACFrame, rtsp.SyntheticAACFrame}); err != nil {
		t.Fatalf("WriteMPEG4Audio: %v", err)
	}

	// Video frame 2 (P-slice).
	if err := w.WriteH264(videoTrack, 12600, 12600, [][]byte{rtsp.SyntheticH264PSlice}); err != nil {
		t.Fatalf("WriteH264 P-slice: %v", err)
	}

	return buf.Bytes()
}

func buildSyntheticVideoOnlyMPEGTS(t *testing.T) []byte {
	t.Helper()
	videoTrack := &mpegts.Track{Codec: &tscodecs.H264{}}
	var buf bytes.Buffer
	w := &mpegts.Writer{W: &buf, Tracks: []*mpegts.Track{videoTrack}}
	if err := w.Initialize(); err != nil {
		t.Fatalf("mpegts.Writer.Initialize video-only: %v", err)
	}
	if err := w.WriteH264(videoTrack, 9000, 9000, [][]byte{rtsp.SyntheticH264SPS, rtsp.SyntheticH264PPS, rtsp.SyntheticH264IDR}); err != nil {
		t.Fatalf("WriteH264 video-only: %v", err)
	}
	return buf.Bytes()
}

func TestMPEGTSDemuxerH264AndADTSAAC(t *testing.T) {
	tsData := buildSyntheticMPEGTS(t)

	var videos []rtsp.AccessUnit
	var audios []rtsp.AACAccessUnit
	var pmtSeen bool
	var pmtHasAudio bool

	demux := newMPEGTSDemuxer(
		func(hasAudio bool) {
			pmtSeen = true
			pmtHasAudio = hasAudio
		},
		func(au rtsp.AccessUnit, _ [][]byte) {
			videos = append(videos, au)
		},
		func(au rtsp.AACAccessUnit) {
			audios = append(audios, au)
		},
	)
	if err := demux.Demux(bytes.NewReader(tsData)); err != nil {
		t.Fatalf("Demux: %v", err)
	}
	if !pmtSeen || !pmtHasAudio {
		t.Fatalf("expected onPMT(true), got seen=%v hasAudio=%v", pmtSeen, pmtHasAudio)
	}

	if len(videos) != 2 {
		t.Fatalf("expected 2 video AUs, got %d", len(videos))
	}
	if !videos[0].IsKeyframe || videos[0].Codec != "h264" || videos[0].Width != 320 || videos[0].Height != 180 || videos[0].PTS90k != 9000 {
		t.Errorf("unexpected video[0]: %+v", videos[0])
	}
	if videos[1].IsKeyframe || videos[1].PTS90k != 12600 {
		t.Errorf("unexpected video[1]: %+v", videos[1])
	}
	wantP := binary.BigEndian.AppendUint32(nil, uint32(len(rtsp.SyntheticH264PSlice)))
	wantP = append(wantP, rtsp.SyntheticH264PSlice...)
	if !bytes.Equal(videos[1].DataAVCC, wantP) {
		t.Errorf("video[1] AVCC mismatch")
	}

	if len(audios) != 2 {
		t.Fatalf("expected 2 ADTS AAC frames, got %d", len(audios))
	}
	for i, a := range audios {
		if a.SampleRate != 16000 || a.Channels != 1 || !bytes.Equal(a.AudioConfig, []byte{0x14, 0x08}) {
			t.Errorf("audio[%d] header mismatch: rate=%d ch=%d cfg=%x", i, a.SampleRate, a.Channels, a.AudioConfig)
		}
		if !bytes.Equal(a.Data, rtsp.SyntheticAACFrame) {
			t.Errorf("audio[%d] raw AAC payload mismatch", i)
		}
	}
	// Base PTS 9000 / 90000 * 16000 = 1600; second frame = 1600 + 1024 = 2624.
	if audios[0].PTS != 1600 || audios[1].PTS != 2624 {
		t.Errorf("audio PTS = (%d, %d), want (1600, 2624)", audios[0].PTS, audios[1].PTS)
	}
}

func TestMPEGTSDemuxerH265AndPTSWrap(t *testing.T) {
	vps := []byte{0x40, 0x01, 0x0C, 0x01}
	sps := []byte{
		0x42, 0x01, 0x01, 0x01, 0x60, 0x00, 0x00, 0x03,
		0x00, 0x90, 0x00, 0x00, 0x03, 0x00, 0x00, 0x03,
		0x00, 0x78, 0xa0, 0x03, 0xc0, 0x80, 0x10, 0xe5,
		0x96, 0x66, 0x69, 0x24, 0xca, 0xe0, 0x10, 0x00,
		0x00, 0x03, 0x00, 0x10, 0x00, 0x00, 0x03, 0x01,
		0xe0, 0x80,
	}
	pps := []byte{0x44, 0x01, 0xC1, 0x72}
	idr := []byte{0x26, 0x01, 0xAF, 0x01, 0x02, 0x03}
	trail := []byte{0x02, 0x01, 0xAA}

	nearWrap := int64(pts33Wrap - 1000)
	afterWrap := int64(2000)

	videoTrack := &mpegts.Track{Codec: &tscodecs.H265{}}
	var buf bytes.Buffer
	w := &mpegts.Writer{W: &buf, Tracks: []*mpegts.Track{videoTrack}}
	if err := w.Initialize(); err != nil {
		t.Fatalf("mpegts.Writer.Initialize H265: %v", err)
	}
	if err := w.WriteH265(videoTrack, nearWrap, nearWrap, [][]byte{vps, sps, pps, idr}); err != nil {
		t.Fatalf("WriteH265 IDR: %v", err)
	}
	if err := w.WriteH265(videoTrack, afterWrap, afterWrap, [][]byte{trail}); err != nil {
		t.Fatalf("WriteH265 trail: %v", err)
	}

	var videos []rtsp.AccessUnit
	pmtHasAudio := true
	demux := newMPEGTSDemuxer(
		func(hasAudio bool) {
			pmtHasAudio = hasAudio
		},
		func(au rtsp.AccessUnit, _ [][]byte) {
			videos = append(videos, au)
		},
		nil,
	)
	if err := demux.Demux(bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatalf("Demux H265: %v", err)
	}
	if pmtHasAudio {
		t.Errorf("expected onPMT(false) for video-only HEVC TS")
	}
	if len(videos) != 2 {
		t.Fatalf("expected 2 HEVC AUs, got %d", len(videos))
	}
	if videos[0].Codec != "h265" || !videos[0].IsKeyframe || !bytes.Equal(videos[0].VPS, vps) {
		t.Errorf("unexpected HEVC video[0]: %+v", videos[0])
	}
	if videos[1].PTS90k != pts33Wrap+uint64(afterWrap) {
		t.Errorf("33-bit PTS wrap = %d, want %d", videos[1].PTS90k, pts33Wrap+uint64(afterWrap))
	}
}

func TestMPEGTSDemuxerSharedTimeDecoder(t *testing.T) {
	videoTrack := &mpegts.Track{Codec: &tscodecs.H264{}}
	audioTrack := &mpegts.Track{
		Codec: &tscodecs.MPEG4Audio{
			Type:          mpeg4audio.ObjectTypeAACLC,
			SampleRate:    16000,
			ChannelConfig: 1,
		},
	}

	nearWrap := int64(pts33Wrap - 4000)
	nearWrap2 := int64(pts33Wrap - 1000)
	afterWrap := int64(2000)

	var buf bytes.Buffer
	w := &mpegts.Writer{W: &buf, Tracks: []*mpegts.Track{videoTrack, audioTrack}}
	if err := w.Initialize(); err != nil {
		t.Fatalf("mpegts.Writer.Initialize: %v", err)
	}
	if err := w.WriteH264(videoTrack, nearWrap, nearWrap, [][]byte{rtsp.SyntheticH264SPS, rtsp.SyntheticH264PPS, rtsp.SyntheticH264IDR}); err != nil {
		t.Fatalf("WriteH264 IDR: %v", err)
	}
	if err := w.WriteH264(videoTrack, nearWrap2, nearWrap2, [][]byte{rtsp.SyntheticH264PSlice}); err != nil {
		t.Fatalf("WriteH264 P-slice 1: %v", err)
	}
	if err := w.WriteMPEG4Audio(audioTrack, afterWrap, [][]byte{rtsp.SyntheticAACFrame}); err != nil {
		t.Fatalf("WriteMPEG4Audio: %v", err)
	}
	if err := w.WriteH264(videoTrack, afterWrap+3600, afterWrap+3600, [][]byte{rtsp.SyntheticH264PSlice}); err != nil {
		t.Fatalf("WriteH264 P-slice 2: %v", err)
	}

	var videos []rtsp.AccessUnit
	var audios []rtsp.AACAccessUnit
	demux := newMPEGTSDemuxer(
		nil,
		func(au rtsp.AccessUnit, _ [][]byte) { videos = append(videos, au) },
		func(au rtsp.AACAccessUnit) { audios = append(audios, au) },
	)
	if err := demux.Demux(bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatalf("Demux: %v", err)
	}
	if len(videos) != 3 || len(audios) != 1 {
		t.Fatalf("got %d videos, %d audios; want 3, 1", len(videos), len(audios))
	}
	// Shared TimeDecoder ensures audio's first timestamp after wrap shares video's 33-bit unwrap epoch.
	wantAudioPTS := (pts33Wrap + uint64(afterWrap)) * 16000 / 90000
	if audios[0].PTS != wantAudioPTS {
		t.Errorf("shared TimeDecoder audio PTS = %d, want %d", audios[0].PTS, wantAudioPTS)
	}
	wantVideo2PTS := pts33Wrap + uint64(afterWrap+3600)
	if videos[2].PTS90k != wantVideo2PTS {
		t.Errorf("shared TimeDecoder video[2] PTS = %d, want %d", videos[2].PTS90k, wantVideo2PTS)
	}
}
