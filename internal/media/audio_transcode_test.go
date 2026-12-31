package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	mfmp4 "github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"

	"github.com/ghoti-cat/owl/internal/media/fmp4"
	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

func TestDecodeG711ToPCM16BE(t *testing.T) {
	// A-law silence byte 0xD5 decodes to near-zero 16-bit big-endian signed PCM (+8 = 0x0008).
	alawPCM := decodeG711ToPCM16BE([]byte{0xD5, 0x2A, 0x55}, false)
	if len(alawPCM) != 6 {
		t.Fatalf("alaw PCM len = %d, want 6", len(alawPCM))
	}
	s0 := int16(binary.BigEndian.Uint16(alawPCM[0:2]))
	if s0 < -16 || s0 > 16 {
		t.Errorf("A-law silence decoded to %d, want near 0", s0)
	}
	s1 := int16(binary.BigEndian.Uint16(alawPCM[2:4]))
	if s1 == 0 {
		t.Errorf("A-law non-silence byte 0x2A unexpectedly decoded to 0")
	}

	// Mu-law silence byte 0xFF decodes to exact 0 (0x0000).
	mulawPCM := decodeG711ToPCM16BE([]byte{0xFF, 0x80, 0x00}, true)
	if len(mulawPCM) != 6 {
		t.Fatalf("mulaw PCM len = %d, want 6", len(mulawPCM))
	}
	if m0 := int16(binary.BigEndian.Uint16(mulawPCM[0:2])); m0 != 0 {
		t.Errorf("mu-law 0xFF decoded to %d, want 0", m0)
	}
	// Verify opposite-sign full-scale mu-law bytes (0x80 positive vs 0x00 negative) decode big-endian.
	mPos := int16(binary.BigEndian.Uint16(mulawPCM[2:4]))
	mNeg := int16(binary.BigEndian.Uint16(mulawPCM[4:6]))
	if mPos <= 0 || mNeg >= 0 || mPos != -mNeg {
		t.Errorf("mu-law full-scale big-endian mismatch: pos=%d neg=%d", mPos, mNeg)
	}
}

func TestReadADTSStream(t *testing.T) {
	// Build two 7-byte header ADTS packets (16 kHz mono AAC-LC) via mediacommon.
	au1 := rtsp.SyntheticAACFrame
	au2 := append(bytes.Clone(rtsp.SyntheticAACFrame), 0x55)
	adts7, err := mpeg4audio.ADTSPackets{
		{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 16000, ChannelConfig: 1, AU: au1},
		{Type: mpeg4audio.ObjectTypeAACLC, SampleRate: 16000, ChannelConfig: 1, AU: au2},
	}.Marshal()
	if err != nil {
		t.Fatalf("ADTSPackets.Marshal: %v", err)
	}

	// Also build a 9-byte CRC-protected ADTS packet (protection_absent=0, 2-byte CRC inserted).
	au3 := []byte{0xDE, 0xAD, 0xBE, 0xEF, 0x01, 0x02, 0x03, 0x04}
	frameLen9 := 9 + len(au3)
	adts9 := make([]byte, frameLen9)
	adts9[0] = 0xFF
	adts9[1] = 0xF0                                         // syncword + MPEG-4 + layer 0 + protection_absent=0 (CRC present)
	adts9[2] = byte(mpeg4audio.ObjectTypeAACLC-1)<<6 | 8<<2 // index 8 = 16000 Hz, ch=1
	adts9[3] = (1&0x03)<<6 | byte(frameLen9>>11)
	adts9[4] = byte(frameLen9 >> 3)
	adts9[5] = byte(frameLen9&0x07)<<5 | 0x1F
	adts9[6] = 0xFC
	adts9[7] = 0x12 // CRC high
	adts9[8] = 0x34 // CRC low
	copy(adts9[9:], au3)

	// Prepend noise bytes (including stray 0xFF) and feed through a 1-byte-at-a-time chunked reader.
	var stream bytes.Buffer
	stream.Write([]byte{0x00, 0xFF, 0x01, 0x42})
	stream.Write(adts7)
	stream.Write(adts9)

	pr, pw := io.Pipe()
	go func() {
		raw := stream.Bytes()
		for i := 0; i < len(raw); i += 3 {
			end := min(i+3, len(raw))
			_, _ = pw.Write(raw[i:end])
		}
		_ = pw.Close()
	}()

	var got []rtsp.AACAccessUnit
	if err := readADTSStream(pr, func(au rtsp.AACAccessUnit) {
		got = append(got, au)
	}); err != nil {
		t.Fatalf("readADTSStream: %v", err)
	}

	if len(got) != 3 {
		t.Fatalf("readADTSStream emitted %d frames, want 3", len(got))
	}
	wantPayloads := [][]byte{au1, au2, au3}
	wantASC := rtsp.BuildAudioSpecificConfig(16000, 1)
	for i, au := range got {
		if au.SampleRate != 16000 || au.Channels != 1 || au.Duration != 1024 {
			t.Errorf("frame[%d] metadata mismatch: sr=%d ch=%d dur=%d", i, au.SampleRate, au.Channels, au.Duration)
		}
		if au.PTS != uint64(i)*1024 {
			t.Errorf("frame[%d] PTS = %d, want %d", i, au.PTS, uint64(i)*1024)
		}
		if !bytes.Equal(au.AudioConfig, wantASC) {
			t.Errorf("frame[%d] AudioConfig = %x, want %x", i, au.AudioConfig, wantASC)
		}
		if !bytes.Equal(au.Data, wantPayloads[i]) {
			t.Errorf("frame[%d] Data = %x, want %x", i, au.Data, wantPayloads[i])
		}
	}
}

func TestAudioOnlyAACPreservesOpeningTone(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed on PATH")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run := func(input []byte, args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, ffmpeg, args...)
		cmd.Stdin = bytes.NewReader(input)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("ffmpeg %v: %v", args, err)
		}
		return out
	}

	// One 20 ms PCMU packet at 1 kHz, followed by silence for the rest of the second.
	pcmu := bytes.Repeat([]byte{0xff}, 8000)
	copy(pcmu, bytes.Repeat([]byte{0x9c, 0x9c, 0x9c, 0x9c, 0x1c, 0x1c, 0x1c, 0x1c}, 20))
	aac := run(decodeG711ToPCM16BE(pcmu, true), buildAudioOnlyFFmpegArgs(8000, 1)...)
	// Allow for AAC priming. Unsigned 8-bit PCM silence is 128.
	opening := run(aac, "-v", "error", "-f", "aac", "-i", "pipe:0", "-t", "0.2", "-f", "u8", "pipe:1")
	if len(opening) == 0 || slices.Max(opening) < 144 {
		t.Fatal("opening tone lost during G.711 to AAC transcoding")
	}
}

func TestAudioOnlyG711ToAACDirectRTPVideo(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed on PATH")
	}

	const (
		fps          = 20
		wantStep90k  = uint64(fmp4.VideoTimescale / fps) // exact 4500 ticks (50.00ms)
		gopSize      = 10
		minVideoFrag = 16
		minAudioFrag = 4
	)

	camSrv, err := rtsp.NewTestServer(rtsp.TestServerOptions{
		FPS:        fps,
		GOPSize:    gopSize,
		AudioCodec: "pcma",
	})
	if err != nil {
		t.Fatalf("NewTestServer: %v", err)
	}
	defer func() { _ = camSrv.Close() }()

	cat := &memoryCatalog{}
	hub, err := NewHub(cat, HubOptions{
		RecordingsDir:   t.TempDir(),
		SegmentDuration: 15 * time.Minute,
		FFmpegBinary:    ffmpegPath,
		HWAccel:         HWAccelNone,
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	ctx := t.Context()
	if err := hub.Start(ctx); err != nil {
		t.Fatalf("hub.Start: %v", err)
	}
	defer func() { _ = hub.Close() }()

	hub.SyncCamera(CameraSpec{
		ID:             "cam-pcma-direct",
		Name:           "Tapo Direct RTP",
		Slug:           "tapo-direct-rtp",
		Mode:           ModeContinuous,
		MainStreamURL:  camSrv.URL(),
		VideoTranscode: VideoTranscodeCopy,
		AudioTranscode: AudioTranscodeAAC,
	})

	mime, vCodec, aCodec, err := hub.StreamCodecInfo("cam-pcma-direct", "main")
	if err != nil {
		t.Fatalf("StreamCodecInfo: %v", err)
	}
	if mime != "avc1.42E01E, mp4a.40.2" || vCodec != "h264" || aCodec != "AAC" {
		t.Fatalf("StreamCodecInfo = (%q, %q, %q), want (avc1.42E01E, mp4a.40.2, h264, AAC)", mime, vCodec, aCodec)
	}

	st := hub.Stats("cam-pcma-direct")
	if st.SourceVideoCodec != "H264" || st.SourceAudioCodec != "PCMA" || !st.TranscodeActive {
		t.Errorf("unexpected stats for direct RTP + audio-only G.711->AAC: %+v", st)
	}

	// Stream live.mp4 until we collect both video and audio fragments.
	var liveBuf bytes.Buffer
	streamCtx, streamCancel := context.WithTimeout(ctx, 5*time.Second)
	defer streamCancel()

	type fragInfo struct {
		tfdt uint64
		dur  uint64
	}
	parseCollected := func(raw []byte) (videoFrags, audioFrags []fragInfo) {
		boxes, err := fmp4.ParseBoxes(raw)
		if err != nil {
			return nil, nil
		}
		for i := 0; i+1 < len(boxes); i++ {
			if boxes[i].Type != "moof" || boxes[i+1].Type != "mdat" {
				continue
			}
			frag := raw[boxes[i].Offset : boxes[i+1].Offset+boxes[i+1].Size]
			var parts mfmp4.Parts
			if err := parts.Unmarshal(frag); err != nil || len(parts) != 1 || len(parts[0].Tracks) != 1 {
				continue
			}
			tr := parts[0].Tracks[0]
			var totalDur uint64
			for _, s := range tr.Samples {
				totalDur += uint64(s.Duration)
			}
			switch tr.ID {
			case 1:
				videoFrags = append(videoFrags, fragInfo{tfdt: tr.BaseTime, dur: totalDur})
			case 2:
				audioFrags = append(audioFrags, fragInfo{tfdt: tr.BaseTime, dur: totalDur})
			}
		}
		return videoFrags, audioFrags
	}

	if err := hub.StreamLiveFMP4(streamCtx, "cam-pcma-direct", "main", &liveBuf, func() {
		vf, af := parseCollected(liveBuf.Bytes())
		if len(vf) >= minVideoFrag && len(af) >= minAudioFrag {
			streamCancel()
		}
	}); err != nil {
		t.Fatalf("StreamLiveFMP4: %v", err)
	}

	videoFrags, audioFrags := parseCollected(liveBuf.Bytes())
	if len(videoFrags) < minVideoFrag {
		t.Fatalf("expected >= %d live video fragments, got %d", minVideoFrag, len(videoFrags))
	}
	if len(audioFrags) < minAudioFrag {
		t.Fatalf("expected >= %d live audio fragments from G.711->PCM->AAC pipe, got %d", minAudioFrag, len(audioFrags))
	}

	// Verify EVERY live video fragment has exact Duration90k == 4500 (pure-Go RTP fast path,
	// zero FFmpeg RTSP/MPEG-TS timestamp warping) and 0-tick gaps on Track 1.
	for i, vf := range videoFrags {
		if vf.dur != wantStep90k {
			t.Errorf("video frag[%d] Duration90k = %d, want exact %d (50.00ms)", i, vf.dur, wantStep90k)
		}
		if i > 0 && videoFrags[i-1].tfdt+videoFrags[i-1].dur != vf.tfdt {
			t.Errorf("video frag[%d]->[%d] gap/overlap: prev(%d+%d=%d) != cur(%d)",
				i-1, i, videoFrags[i-1].tfdt, videoFrags[i-1].dur, videoFrags[i-1].tfdt+videoFrags[i-1].dur, vf.tfdt)
		}
	}

	// Verify 0-tick gaps on EVERY consecutive Track 2 audio fragment.
	for i := 1; i < len(audioFrags); i++ {
		prev := audioFrags[i-1]
		cur := audioFrags[i]
		if prev.tfdt+prev.dur != cur.tfdt {
			t.Errorf("audio frag[%d]->[%d] gap/overlap: prev(%d+%d=%d) != cur(%d)",
				i-1, i, prev.tfdt, prev.dur, prev.tfdt+prev.dur, cur.tfdt)
		}
	}
}
