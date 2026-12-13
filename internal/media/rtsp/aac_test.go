package rtsp

import (
	"bytes"
	"context"
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

func TestAACDepacketizerSingleAndMultiAU(t *testing.T) {
	dep := NewAACDepacketizer(0, 0, nil, "streamtype=5;profile-level-id=1;mode=AAC-hbr;sizelength=13;indexlength=3;indexdeltalength=3;config=1408")
	if dep.SampleRate() != 16000 || dep.Channels() != 1 {
		t.Fatalf("resolved audio params = (%d, %d), want (16000, 1)", dep.SampleRate(), dep.Channels())
	}
	if !bytes.Equal(dep.AudioConfig(), []byte{0x14, 0x08}) {
		t.Fatalf("AudioConfig = %x, want 1408", dep.AudioConfig())
	}

	// Build a single RFC 3640 packet containing 2 raw AAC AUs.
	au1 := []byte{0x01, 0x02, 0x03, 0x04, 0x05}
	au2 := []byte{0xAA, 0xBB, 0xCC}
	payload := make([]byte, 0, 2+4+len(au1)+len(au2))
	payload = binary.BigEndian.AppendUint16(payload, 32) // 2 AU headers * 16 bits
	payload = binary.BigEndian.AppendUint16(payload, uint16(len(au1)<<3))
	payload = binary.BigEndian.AppendUint16(payload, uint16(len(au2)<<3))
	payload = append(payload, au1...)
	payload = append(payload, au2...)

	aus := dep.Push(RTPPacket{
		Version:     2,
		Marker:      true,
		PayloadType: 97,
		Timestamp:   1000,
		Payload:     payload,
	})
	if len(aus) != 2 {
		t.Fatalf("expected 2 AAC AUs, got %d", len(aus))
	}
	if !bytes.Equal(aus[0].Data, au1) || aus[0].PTS != 0 || aus[0].Duration != 1024 {
		t.Errorf("unexpected AU[0]: %+v", aus[0])
	}
	if !bytes.Equal(aus[1].Data, au2) || aus[1].PTS != 1024 || aus[1].Duration != 1024 {
		t.Errorf("unexpected AU[1]: %+v", aus[1])
	}

	// Next RTP packet advances timestamp cleanly.
	pkt2 := NewAACPacketizer(97, 0x1234).Packetize(SyntheticAACFrame, 3048)
	aus2 := dep.Push(pkt2)
	if len(aus2) != 1 || !bytes.Equal(aus2[0].Data, SyntheticAACFrame) || aus2[0].PTS != 2048 {
		t.Fatalf("unexpected round-trip AAC AU: %+v", aus2)
	}
}

func TestH264AndH265PacketizerRoundTrip(t *testing.T) {
	// H.264: large IDR fragmented into FU-A + small P-slice single NALU.
	bigIDR := make([]byte, 1500)
	bigIDR[0] = 0x65
	for i := 1; i < len(bigIDR); i++ {
		bigIDR[i] = byte(i)
	}
	h264Pkt := NewH264Packetizer(96, 0x1111, 500)
	pkts := h264Pkt.Packetize([][]byte{SyntheticH264SPS, SyntheticH264PPS, bigIDR}, 9000)
	if len(pkts) < 5 {
		t.Fatalf("expected fragmented FU-A packets, got %d", len(pkts))
	}
	if !pkts[len(pkts)-1].Marker {
		t.Errorf("last packet of access unit must have Marker=true")
	}

	h264Dep := NewH264Depacketizer(nil, nil)
	var got []AccessUnit
	for _, pkt := range pkts {
		got = append(got, h264Dep.Push(pkt)...)
	}
	if len(got) != 1 || !got[0].IsKeyframe || got[0].Width != 320 || got[0].Height != 180 {
		t.Fatalf("H264 round-trip failed: %+v", got)
	}
	if want := mustAVCC(t, bigIDR); !bytes.Equal(got[0].DataAVCC, want) {
		t.Errorf("H264 round-trip AVCC payload mismatch")
	}

	// H.265: large IDR fragmented into RFC 7798 FU.
	bigHEVC := make([]byte, 1200)
	bigHEVC[0] = 0x26 // type 19 IDR_W_RADL
	bigHEVC[1] = 0x01
	for i := 2; i < len(bigHEVC); i++ {
		bigHEVC[i] = byte(i * 3)
	}
	h265Pkt := NewH265Packetizer(96, 0x2222, 400)
	hevcPkts := h265Pkt.Packetize([][]byte{bigHEVC}, 18000)
	if len(hevcPkts) < 3 {
		t.Fatalf("expected fragmented HEVC FU packets, got %d", len(hevcPkts))
	}
	h265Dep := NewH265Depacketizer(nil, nil, nil)
	var gotH265 []AccessUnit
	for _, pkt := range hevcPkts {
		gotH265 = append(gotH265, h265Dep.Push(pkt)...)
	}
	if len(gotH265) != 1 || !gotH265[0].IsKeyframe {
		t.Fatalf("H265 round-trip failed: %+v", gotH265)
	}
	if want := mustAVCC(t, bigHEVC); !bytes.Equal(gotH265[0].DataAVCC, want) {
		t.Errorf("H265 round-trip AVCC payload mismatch")
	}
}

func TestParseSDPBandwidthFramerateAndStaticPT(t *testing.T) {
	raw := strings.Join([]string{
		"v=0",
		"o=- 0 0 IN IP4 127.0.0.1",
		"s=ProbeTest",
		"b=AS:1024",
		"t=0 0",
		"m=video 0 RTP/AVP 26",
		"b=AS:2048",
		"a=framerate:25.0",
		"a=control:track1",
		"m=audio 0 RTP/AVP 8",
		"a=control:track2",
	}, "\r\n") + "\r\n"

	sdp, err := ParseSDP(raw, "rtsp://127.0.0.1:554/stream")
	if err != nil {
		t.Fatalf("ParseSDP: %v", err)
	}
	if sdp.VideoTrack() != nil {
		t.Errorf("expected VideoTrack() nil for MJPEG")
	}
	vt := sdp.AnyVideoTrack()
	if vt == nil || vt.Codec != "mjpeg" || vt.BandwidthKbps != 2048 || vt.Framerate != 25.0 {
		t.Fatalf("unexpected AnyVideoTrack: %+v", vt)
	}
	at := sdp.AnyAudioTrack()
	if at == nil || at.Codec != "pcma" || at.ClockRate != 8000 || at.Channels != 1 {
		t.Fatalf("unexpected AnyAudioTrack: %+v", at)
	}
}

func TestParseH264AndH265ProfileAndDescribe(t *testing.T) {
	if p := ParseH264Profile(SyntheticH264SPS); p != "Baseline" {
		t.Errorf("ParseH264Profile = %q, want Baseline", p)
	}
	h265SPS := []byte{0x42, 0x01, 0x01, 0x01, 0x60, 0x00, 0x00, 0x03, 0x00, 0xB0, 0x00, 0x00, 0x03, 0x00, 0x00, 0x03, 0x00, 0x5D, 0xA0}
	if p := ParseH265Profile(h265SPS); p != "Main" {
		t.Errorf("ParseH265Profile = %q, want Main", p)
	}

	srv, err := NewTestServer(TestServerOptions{
		FPS:           20,
		GOPSize:       5,
		AudioCodec:    "pcma",
		BandwidthKbps: 1500,
	})
	if err != nil {
		t.Fatalf("NewTestServer: %v", err)
	}
	defer func() { _ = srv.Close() }()

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	sdp, err := Describe(ctx, srv.URL(), ClientOptions{})
	if err != nil {
		t.Fatalf("Describe: %v", err)
	}
	if vt := sdp.VideoTrack(); vt == nil || vt.BandwidthKbps != 1500 || vt.Framerate != 20 {
		t.Fatalf("unexpected Describe video track: %+v", vt)
	}
	if at := sdp.AnyAudioTrack(); at == nil || at.Codec != "pcma" || at.ClockRate != 8000 {
		t.Fatalf("unexpected Describe audio track: %+v", at)
	}
}
