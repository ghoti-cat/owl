package rtsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/conn"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/pion/rtp"
)

func mustAVCC(t *testing.T, nalus ...[]byte) []byte {
	t.Helper()
	out, err := h264.AVCC(nalus).Marshal()
	if err != nil {
		t.Fatalf("AVCC marshal: %v", err)
	}
	return out
}

func TestParseSDPH264H265AAC(t *testing.T) {
	raw := strings.Join([]string{
		"v=0",
		"o=- 0 0 IN IP4 127.0.0.1",
		"s=TestCam",
		"t=0 0",
		"a=control:*",
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		"a=fmtp:96 packetization-mode=1;sprop-parameter-sets=" +
			base64.StdEncoding.EncodeToString(SyntheticH264SPS) + "," +
			base64.StdEncoding.EncodeToString(SyntheticH264PPS),
		"a=control:trackID=0",
		"m=audio 0 RTP/AVP 97",
		"a=rtpmap:97 mpeg4-generic/48000/2",
		"a=fmtp:97 mode=AAC-hbr;sizelength=13;indexlength=3;indexdeltalength=3;config=1190",
		"a=control:trackID=1",
	}, "\r\n") + "\r\n"

	sdp, err := ParseSDP(raw, "rtsp://127.0.0.1:554/stream1")
	if err != nil {
		t.Fatalf("ParseSDP: %v", err)
	}
	vt := sdp.VideoTrack()
	if vt == nil || vt.Codec != "h264" || vt.PayloadType != 96 || vt.ClockRate != 90000 {
		t.Fatalf("unexpected video track: %+v", vt)
	}
	if !bytes.Equal(vt.SPS, SyntheticH264SPS) || !bytes.Equal(vt.PPS, SyntheticH264PPS) {
		t.Errorf("SPS/PPS mismatch from sprop-parameter-sets")
	}
	if vt.ControlURL != "rtsp://127.0.0.1:554/stream1/trackID=0" {
		t.Errorf("video ControlURL = %q", vt.ControlURL)
	}

	at := sdp.AudioTrack()
	if at == nil || at.Codec != "aac" || at.ClockRate != 48000 || at.Channels != 2 {
		t.Fatalf("unexpected audio track: %+v", at)
	}
	if !bytes.Equal(at.AudioConfig, []byte{0x11, 0x90}) {
		t.Errorf("audio config = %x, want 1190", at.AudioConfig)
	}
}

func TestParseH264SPSDimensions(t *testing.T) {
	w, h, ok := ParseH264SPS(SyntheticH264SPS)
	if !ok {
		t.Fatalf("ParseH264SPS failed on SyntheticH264SPS")
	}
	if w != 320 || h != 180 {
		t.Errorf("ParseH264SPS = %dx%d, want 320x180", w, h)
	}
}

func TestH264DepacketizerSingleSTAPAFUA(t *testing.T) {
	dep := NewH264Depacketizer(nil, nil)

	// 1. STAP-A containing SPS + PPS + IDR
	var stap []byte
	stap = append(stap, 24) // STAP-A
	for _, nalu := range [][]byte{SyntheticH264SPS, SyntheticH264PPS, SyntheticH264IDR} {
		stap = binary.BigEndian.AppendUint16(stap, uint16(len(nalu)))
		stap = append(stap, nalu...)
	}
	aus := dep.Push(RTPPacket{Version: 2, Marker: true, PayloadType: 96, SequenceNumber: 1, Timestamp: 1000, Payload: stap})
	if len(aus) != 1 {
		t.Fatalf("STAP-A expected 1 AU, got %d", len(aus))
	}
	if !aus[0].IsKeyframe || aus[0].Width != 320 || aus[0].Height != 180 {
		t.Fatalf("unexpected STAP-A AU: %+v", aus[0])
	}
	if want := mustAVCC(t, SyntheticH264IDR); !bytes.Equal(aus[0].DataAVCC, want) {
		t.Errorf("STAP-A AVCC mismatch")
	}

	// 2. FU-A split across 2 packets for P-slice
	pBody := SyntheticH264PSlice[1:]
	mid := len(pBody) / 2
	nri := SyntheticH264PSlice[0] & 0xE0
	nalType := SyntheticH264PSlice[0] & 0x1F

	fu1 := append([]byte{nri | 28, 0x80 | nalType}, pBody[:mid]...)
	fu2 := append([]byte{nri | 28, 0x40 | nalType}, pBody[mid:]...)
	if got := dep.Push(RTPPacket{Version: 2, Marker: false, SequenceNumber: 2, Timestamp: 4000, Payload: fu1}); len(got) != 0 {
		t.Fatalf("FU-A start should not emit AU yet")
	}
	aus = dep.Push(RTPPacket{Version: 2, Marker: true, SequenceNumber: 3, Timestamp: 4000, Payload: fu2})
	if len(aus) != 1 || aus[0].IsKeyframe {
		t.Fatalf("FU-A end expected 1 non-keyframe AU, got %+v", aus)
	}
	if want := mustAVCC(t, SyntheticH264PSlice); !bytes.Equal(aus[0].DataAVCC, want) {
		t.Errorf("FU-A AVCC mismatch: got %x want %x", aus[0].DataAVCC, want)
	}
	if aus[0].PTS90k != 3000 {
		t.Errorf("FU-A PTS90k = %d, want 3000", aus[0].PTS90k)
	}
}

func TestH265DepacketizerAPAndFU(t *testing.T) {
	vps := []byte{0x40, 0x01, 0x0C, 0x01}          // type 32
	sps := []byte{0x42, 0x01, 0x01, 0x01}          // type 33
	pps := []byte{0x44, 0x01, 0xC1, 0x72}          // type 34
	idr := []byte{0x26, 0x01, 0xAF, 0x01, 0x02, 3} // type 19 (IDR_W_RADL)
	trail := []byte{0x02, 0x01, 0xAA, 0xBB, 0xCC}  // type 1 (TRAIL_R)

	dep := NewH265Depacketizer(nil, nil, nil)

	// AP (type 48 -> header byte0 = 48<<1 = 0x60, byte1 = 0x01)
	ap := []byte{0x60, 0x01}
	for _, n := range [][]byte{vps, sps, pps, idr} {
		ap = binary.BigEndian.AppendUint16(ap, uint16(len(n)))
		ap = append(ap, n...)
	}
	aus := dep.Push(RTPPacket{Version: 2, Marker: true, SequenceNumber: 1, Timestamp: 9000, Payload: ap})
	if len(aus) != 1 || !aus[0].IsKeyframe || aus[0].Codec != "h265" {
		t.Fatalf("AP expected 1 keyframe h265 AU, got %+v", aus)
	}
	if !bytes.Equal(dep.VPS(), vps) || !bytes.Equal(dep.SPS(), sps) || !bytes.Equal(dep.PPS(), pps) {
		t.Errorf("VPS/SPS/PPS not extracted from AP")
	}

	// FU (type 49 -> byte0 = 49<<1 = 0x62, byte1 = 0x01)
	fu1 := []byte{0x62, 0x01, 0x80 | 1, 0xAA}
	fu2 := []byte{0x62, 0x01, 0x40 | 1, 0xBB, 0xCC}
	if got := dep.Push(RTPPacket{Version: 2, SequenceNumber: 2, Timestamp: 12000, Payload: fu1}); len(got) != 0 {
		t.Fatalf("H265 FU start should not flush AU")
	}
	aus = dep.Push(RTPPacket{Version: 2, Marker: true, SequenceNumber: 3, Timestamp: 12000, Payload: fu2})
	if len(aus) != 1 || aus[0].IsKeyframe {
		t.Fatalf("H265 FU end expected 1 non-keyframe AU, got %+v", aus)
	}
	if want := mustAVCC(t, trail); !bytes.Equal(aus[0].DataAVCC, want) {
		t.Errorf("H265 FU AVCC mismatch: got %x want %x", aus[0].DataAVCC, want)
	}
}

func TestBasicAuthHeaderParsing(t *testing.T) {
	raw := "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:secret:pass"))
	u, p, ok := parseBasicAuthHeader(raw)
	if !ok || u != "admin" || p != "secret:pass" {
		t.Fatalf("parseBasicAuthHeader failed: %q %q %v", u, p, ok)
	}
	if _, _, ok := parseBasicAuthHeader("Digest realm=\"cam\""); ok {
		t.Fatalf("expected non-Basic header to fail")
	}
}

func TestClientAndRelayServerEndToEnd(t *testing.T) {
	srv, err := NewTestServer(TestServerOptions{
		FPS:        30,
		GOPSize:    5,
		FragmentFU: true,
		Username:   "camuser",
		Password:   "campass",
		UseDigest:  true,
		StreamPath: "stream1",
	})
	if err != nil {
		t.Fatalf("NewTestServer: %v", err)
	}
	defer func() { _ = srv.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Verify wrong credentials fail.
	if _, err := Dial(ctx, srv.URL(), ClientOptions{Username: "camuser", Password: "wrong"}); err == nil {
		t.Fatalf("expected Dial with wrong password to fail")
	}

	// Start RelayServer with authenticator.
	relay := NewRelayServer(RelayOptions{
		ListenAddr: "127.0.0.1:0",
		Authenticator: func(username, password, streamPath string) bool {
			return username == "relayuser" && password == "relaypass" && streamPath == "front/main"
		},
	})
	if err := relay.Start(ctx); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer func() { _ = relay.Close() }()

	// Connect upstream client to TestServer with Digest auth.
	upClient, err := Dial(ctx, srv.URL(), ClientOptions{
		Username: "camuser",
		Password: "campass",
	})
	if err != nil {
		t.Fatalf("upstream Dial: %v", err)
	}
	defer func() { _ = upClient.Close() }()

	relay.PublishStream("front/main", upClient.SDP().Raw)

	upCtx, upCancel := context.WithCancel(ctx)
	defer upCancel()
	go func() {
		_ = upClient.Run(upCtx, func(ch uint8, pkt RTPPacket) {
			relay.PushRTP("front/main", ch, pkt.Raw)
		})
	}()

	relayURL := "rtsp://" + relay.Addr() + "/front/main"

	// Unauthorized relay client must be rejected.
	if _, err := Dial(ctx, relayURL, ClientOptions{Username: "relayuser", Password: "bad"}); err == nil {
		t.Fatalf("expected unauthorized relay client to fail")
	}

	// Authorized downstream client receives fanned-out RTP packets and depacketizes valid AUs.
	downClient, err := Dial(ctx, relayURL, ClientOptions{
		Username: "relayuser",
		Password: "relaypass",
	})
	if err != nil {
		t.Fatalf("downstream Dial: %v", err)
	}
	defer func() { _ = downClient.Close() }()

	vt := downClient.SDP().VideoTrack()
	dep := NewH264Depacketizer(vt.SPS, vt.PPS)

	downCtx, downCancel := context.WithCancel(ctx)
	defer downCancel()

	var keyframes, frames int
	err = downClient.Run(downCtx, func(_ uint8, pkt RTPPacket) {
		for _, au := range dep.Push(pkt) {
			frames++
			if au.IsKeyframe {
				keyframes++
			}
			if frames >= 6 && keyframes >= 1 {
				downCancel()
			}
		}
	})
	if err != nil && downCtx.Err() == nil {
		t.Fatalf("downstream Run error: %v", err)
	}
	if frames < 6 || keyframes < 1 {
		t.Fatalf("expected >=6 frames and >=1 keyframe through relay, got frames=%d keyframes=%d", frames, keyframes)
	}
}

func TestRelayTrackControlPathAndCleanShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	relay := NewRelayServer(RelayOptions{
		ListenAddr: "127.0.0.1:0",
	})
	if err := relay.Start(ctx); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}

	// Simulate real camera SDP using relative "a=control:track1" and PCMA/8000 audio "a=control:track2".
	sdp := strings.Join([]string{
		"v=0",
		"o=- 1 1 IN IP4 127.0.0.1",
		"s=Synthetic Tapo Shape",
		"t=0 0",
		"m=video 0 RTP/AVP 96",
		"a=control:track1",
		"a=rtpmap:96 H264/90000",
		"a=fmtp:96 packetization-mode=1; sprop-parameter-sets=" +
			base64.StdEncoding.EncodeToString(SyntheticH264SPS) + "," +
			base64.StdEncoding.EncodeToString(SyntheticH264PPS),
		"m=audio 0 RTP/AVP 8",
		"a=rtpmap:8 PCMA/8000",
		"a=control:track2",
	}, "\r\n") + "\r\n"

	relay.PublishStream("cam-a/main", sdp)

	// Push synthetic frames in background.
	gen := NewSyntheticGenerator(25, 5, false)
	stopPush := make(chan struct{})
	go func() {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPush:
				return
			case <-ticker.C:
				frame := gen.NextFrame()
				for _, pkt := range frame.RTPPackets {
					relay.PushRTP("cam-a/main", 0, pkt.Raw)
				}
			}
		}
	}()
	defer close(stopPush)

	dialCtx, dialCancel := context.WithTimeout(ctx, 4*time.Second)
	defer dialCancel()
	c, err := Dial(dialCtx, "rtsp://"+relay.Addr()+"/cam-a/main", ClientOptions{})
	if err != nil {
		t.Fatalf("Dial relay with track1 control URL: %v", err)
	}
	if vt := c.SDP().VideoTrack(); vt == nil || vt.Codec != "h264" {
		t.Fatalf("unexpected video track: %+v", vt)
	}
	if c.SDP().AudioTrack() != nil {
		t.Errorf("expected PCMA audio track to be ignored by AudioTrack()")
	}
	_ = c.Close()

	// Canceling context before Close() must NOT return net.ErrClosed.
	cancel()
	time.Sleep(20 * time.Millisecond)
	if err := relay.Close(); err != nil {
		t.Fatalf("relay.Close after ctx cancel returned error: %v", err)
	}
}

func TestRelaySubscriberChannelRemappingAndFiltering(t *testing.T) {
	ctx := t.Context()
	relay := NewRelayServer(RelayOptions{ListenAddr: "127.0.0.1:0"})
	if err := relay.Start(ctx); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer func() { _ = relay.Close() }()

	sdp := BuildSDP("Remap Test", []MediaTrack{
		{Type: "video", Codec: "h264", PayloadType: 96, ClockRate: 90000, ControlURL: "trackID=0", SPS: SyntheticH264SPS, PPS: SyntheticH264PPS},
		{Type: "audio", Codec: "aac", PayloadType: 97, ClockRate: 48000, Channels: 2, ControlURL: "trackID=1", AudioConfig: []byte{0x11, 0x90}},
	})
	relay.PublishStream("remap/main", sdp)

	netConn, err := net.DialTimeout("tcp", relay.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial relay: %v", err)
	}
	defer func() { _ = netConn.Close() }()
	rtspConn := conn.NewConn(bufio.NewReader(netConn), netConn)

	// SETUP only video trackID=0 requesting custom interleaved channels 4-5.
	setupReq := "SETUP rtsp://" + relay.Addr() + "/remap/main/trackID=0 RTSP/1.0\r\nCSeq: 1\r\nTransport: RTP/AVP/TCP;unicast;interleaved=4-5\r\n\r\n"
	if _, err := io.WriteString(netConn, setupReq); err != nil {
		t.Fatalf("write SETUP: %v", err)
	}
	resp, err := rtspConn.ReadResponse()
	if err != nil || resp.StatusCode != base.StatusOK {
		t.Fatalf("SETUP resp: err=%v resp=%+v", err, resp)
	}
	sess, _, _ := strings.Cut(resp.Header["Session"][0], ";")

	playReq := "PLAY rtsp://" + relay.Addr() + "/remap/main RTSP/1.0\r\nCSeq: 2\r\nSession: " + sess + "\r\n\r\n"
	if _, err := io.WriteString(netConn, playReq); err != nil {
		t.Fatalf("write PLAY: %v", err)
	}
	if resp, err = rtspConn.ReadResponse(); err != nil || resp.StatusCode != base.StatusOK {
		t.Fatalf("PLAY resp: err=%v resp=%+v", err, resp)
	}

	// Push an audio packet on upstream ch=2 (must be filtered out!) and a video packet on upstream ch=0 (must arrive remapped to ch=4!).
	audioPkt := MarshalRTP(RTPPacket{Version: 2, PayloadType: 97, SequenceNumber: 1, Timestamp: 100, Payload: []byte{0xAA}})
	videoPkt := MarshalRTP(RTPPacket{Version: 2, PayloadType: 96, SequenceNumber: 2, Timestamp: 200, Payload: SyntheticH264IDR})
	relay.PushRTP("remap/main", 2, audioPkt)
	relay.PushRTP("remap/main", 0, videoPkt)

	_ = netConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var gotCh int
	var gotPayload []byte
	for {
		what, err := rtspConn.Read()
		if err != nil {
			t.Fatalf("rtspConn.Read: %v", err)
		}
		if f, ok := what.(*base.InterleavedFrame); ok {
			gotCh = f.Channel
			gotPayload = f.Payload
			break
		}
	}
	if gotCh != 4 {
		t.Fatalf("remapped interleaved channel = %d, want 4", gotCh)
	}
	var gotRTP rtp.Packet
	if err := gotRTP.Unmarshal(gotPayload); err != nil {
		t.Fatalf("unmarshal relayed RTP: %v", err)
	}
	if gotRTP.PayloadType != 96 || gotRTP.Timestamp != 200 || !bytes.Equal(gotRTP.Payload, SyntheticH264IDR) {
		t.Errorf("received unexpected RTP packet (audio packet should have been filtered): pt=%d ts=%d payload=%x", gotRTP.PayloadType, gotRTP.Timestamp, gotRTP.Payload)
	}
}

func TestRelayFlexibleAPIKeyAuthAndUDP461Fallback(t *testing.T) {
	ctx := t.Context()
	const validKey = "owl_test_key_123"

	relay := NewRelayServer(RelayOptions{
		ListenAddr: "127.0.0.1:0",
		Authenticator: func(_, password, streamPath string) bool {
			return password == validKey && streamPath == "garage/main"
		},
	})
	if err := relay.Start(ctx); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer func() { _ = relay.Close() }()

	gen := NewSyntheticGenerator(30, 5, false)
	relay.PublishStream("garage/main", gen.SDP())

	stopPush := make(chan struct{})
	go func() {
		ticker := time.NewTicker(15 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPush:
				return
			case <-ticker.C:
				frame := gen.NextFrame()
				for _, pkt := range frame.RTPPackets {
					relay.PushRTP("garage/main", 0, pkt.Raw)
				}
			}
		}
	}()
	defer close(stopPush)

	addr := relay.Addr()

	// Verify DESCRIBE with ?api_key= returns clean Content-Base without query parameters.
	netConn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial raw relay: %v", err)
	}
	rtspConn := conn.NewConn(bufio.NewReader(netConn), netConn)
	descReq := "DESCRIBE rtsp://" + addr + "/garage/main?api_key=" + validKey + " RTSP/1.0\r\nCSeq: 1\r\nAccept: application/sdp\r\n\r\n"
	if _, err := io.WriteString(netConn, descReq); err != nil {
		t.Fatalf("write DESCRIBE: %v", err)
	}
	descResp, err := rtspConn.ReadResponse()
	_ = netConn.Close()
	if err != nil || descResp.StatusCode != base.StatusOK {
		t.Fatalf("DESCRIBE with ?api_key=: err=%v resp=%+v", err, descResp)
	}
	wantBase := "rtsp://" + addr + "/garage/main/"
	if got := descResp.Header["Content-Base"][0]; got != wantBase {
		t.Errorf("DESCRIBE Content-Base = %q, want %q", got, wantBase)
	}

	// Verify all 3 API-key URL formats succeed end-to-end and deliver RTP packets.
	validCases := []struct {
		name      string
		rawURL    string
		transport string
	}{
		{name: "password", rawURL: "rtsp://api:" + validKey + "@" + addr + "/garage/main", transport: "tcp"},
		{name: "username_only", rawURL: "rtsp://" + validKey + "@" + addr + "/garage/main", transport: "tcp"},
		{name: "username_empty_pass", rawURL: "rtsp://" + validKey + ":@" + addr + "/garage/main", transport: "tcp"},
		{name: "query_api_key", rawURL: "rtsp://" + addr + "/garage/main?api_key=" + validKey, transport: "tcp"},
		{name: "query_token", rawURL: "rtsp://" + addr + "/garage/main?token=" + validKey, transport: "tcp"},
		{name: "udp_461_fallback_to_tcp", rawURL: "rtsp://api:" + validKey + "@" + addr + "/garage/main", transport: "udp"},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			dialCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()

			c, err := Dial(dialCtx, tc.rawURL, ClientOptions{Transport: tc.transport})
			if err != nil {
				t.Fatalf("Dial(%s): %v", tc.name, err)
			}
			defer func() { _ = c.Close() }()

			if tc.transport == "udp" && c.IsUDP() {
				t.Fatalf("expected UDP 461 to fall back to TCP interleaved, but IsUDP()=true")
			}

			got := 0
			runCtx, runCancel := context.WithCancel(dialCtx)
			defer runCancel()
			_ = c.Run(runCtx, func(_ uint8, _ RTPPacket) {
				got++
				if got >= 3 {
					runCancel()
				}
			})
			if got < 3 {
				t.Fatalf("%s: expected >=3 RTP packets, got %d", tc.name, got)
			}
		})
	}

	// Verify invalid credentials in all 3 formats are rejected with 401.
	badURLs := []string{
		"rtsp://" + addr + "/garage/main",
		"rtsp://api:wrong@" + addr + "/garage/main",
		"rtsp://wrong@" + addr + "/garage/main",
		"rtsp://" + addr + "/garage/main?api_key=wrong",
		"rtsp://" + addr + "/garage/main?token=wrong",
	}
	for _, bad := range badURLs {
		dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		c, err := Dial(dialCtx, bad, ClientOptions{Transport: "tcp"})
		cancel()
		if err == nil {
			_ = c.Close()
			t.Errorf("expected Dial(%s) with invalid credentials to fail", bad)
		}
	}
}

func TestH265OutOfBandDTSAndNegativeRTPDelta(t *testing.T) {
	// 1. Verify rtpTimestampUnwrapper handles early negative B-frame RTP deltas without clamping to 0.
	var unwrapper rtpTimestampUnwrapper
	if got := unwrapper.unwrap(1000); got != 0 {
		t.Fatalf("first unwrap = %d, want 0", got)
	}
	if got := unwrapper.unwrap(900); got != -100 {
		t.Fatalf("early negative delta unwrap = %d, want -100", got)
	}
	if got := unwrapper.unwrap(4000); got != 3000 {
		t.Fatalf("recovery unwrap = %d, want 3000", got)
	}

	// 2. Real HEVC Main profile (MaxNumReorderPics=2) out-of-band SDP VPS/SPS/PPS with slice-only RTP packets.
	vps := []byte{
		0x40, 0x01, 0x0c, 0x01, 0xff, 0xff, 0x01, 0x60,
		0x00, 0x00, 0x03, 0x00, 0x90, 0x00, 0x00, 0x03,
		0x00, 0x00, 0x03, 0x00, 0x78, 0x99, 0x98, 0x09,
	}
	sps := []byte{
		0x42, 0x01, 0x01, 0x01, 0x60, 0x00, 0x00, 0x03,
		0x00, 0x90, 0x00, 0x00, 0x03, 0x00, 0x00, 0x03,
		0x00, 0x78, 0xa0, 0x03, 0xc0, 0x80, 0x10, 0xe5,
		0x96, 0x66, 0x69, 0x24, 0xca, 0xe0, 0x10, 0x00,
		0x00, 0x03, 0x00, 0x10, 0x00, 0x00, 0x03, 0x01,
		0xe0, 0x80,
	}
	pps := []byte{0x44, 0x01, 0xc1, 0x72, 0xb4, 0x62, 0x40}

	slices := []struct {
		nalu       []byte
		rtpTS      uint32
		wantDTS    uint64
		wantOffset int32
	}{
		{
			nalu:       []byte{0x26, 0x01, 0xaf, 0x08, 0x42, 0x23, 0x48, 0x8a, 0x43, 0xe2}, // IDR_W_RADL
			rtpTS:      1000,
			wantDTS:    0,
			wantOffset: 6000,
		},
		{
			nalu:       []byte{0x02, 0x01, 0xd0, 0x19, 0x5f, 0x8c, 0xb4, 0x42, 0x49, 0x20, 0x40, 0x11, 0x16, 0x92, 0x93, 0xea, 0x54, 0x57, 0x4e, 0x0a}, // TRAIL_R
			rtpTS:      10000,
			wantDTS:    90,
			wantOffset: 14910,
		},
		{
			nalu:       []byte{0x02, 0x01, 0xe0, 0x44, 0x97, 0xe0, 0x81, 0x20, 0x44, 0x52, 0x62, 0x7a, 0x1b, 0x88, 0x0b, 0x21, 0x26, 0x5f, 0x10, 0x9c}, // TRAIL_R
			rtpTS:      6999,
			wantDTS:    4059,
			wantOffset: 7940,
		},
		{
			nalu:       []byte{0x00, 0x01, 0xe0, 0x24, 0xff, 0xfa, 0x24, 0x0a, 0x42, 0x25, 0x8c, 0x18, 0xe6, 0x1c, 0xea, 0x5a, 0x5d, 0x07, 0xc1, 0x8f}, // TRAIL_N
			rtpTS:      3999,
			wantDTS:    8999,
			wantOffset: 0,
		},
		{
			nalu:       []byte{0x02, 0x01, 0xd0, 0x30, 0x97, 0xd7, 0xdc, 0xf9, 0x0c, 0x10, 0x11, 0x11, 0x20, 0x42, 0x11, 0x18, 0x63, 0xa5, 0x18, 0x55}, // TRAIL_R
			rtpTS:      19000,
			wantDTS:    11999,
			wantOffset: 12001,
		},
	}

	dep := NewH265Depacketizer(vps, sps, pps)
	for i, tc := range slices {
		aus := dep.Push(RTPPacket{
			Version:        2,
			Marker:         true,
			PayloadType:    96,
			SequenceNumber: uint16(i + 1),
			Timestamp:      tc.rtpTS,
			Payload:        tc.nalu,
		})
		if len(aus) != 1 {
			t.Fatalf("slice[%d]: expected 1 AU, got %d", i, len(aus))
		}
		if aus[0].DTS90k != tc.wantDTS || aus[0].PTSOffset != tc.wantOffset {
			t.Errorf("slice[%d]: got DTS=%d PTSOffset=%d, want DTS=%d PTSOffset=%d",
				i, aus[0].DTS90k, aus[0].PTSOffset, tc.wantDTS, tc.wantOffset)
		}
	}

	// 3. Verify prependMissingH265Params does not shadow in-band SPS/PPS updates.
	inBandSPS := []byte{0x42, 0x01, 0x99}
	inBandPPS := []byte{0x44, 0x01, 0x88}
	merged := prependMissingH265Params([][]byte{inBandSPS, inBandPPS, slices[0].nalu}, vps, sps, pps)
	if len(merged) != 4 || !bytes.Equal(merged[0], vps) || !bytes.Equal(merged[1], inBandSPS) || !bytes.Equal(merged[2], inBandPPS) {
		t.Errorf("prependMissingH265Params shadowed in-band SPS/PPS: got %d NALUs", len(merged))
	}
}

func TestAssembleVideoAUDropsSEIOnlyPackets(t *testing.T) {
	t.Run("h264_sei_and_params_only", func(t *testing.T) {
		var vps, sps, pps []byte
		var w, h int

		sei := []byte{0x06, 0x05, 0x04, 0xAA, 0xBB, 0xCC, 0xDD, 0x80}
		aud := []byte{0x09, 0x10}

		// Standalone SEI packet must NOT emit a video sample.
		if _, _, ok := AssembleVideoAU("h264", [][]byte{sei}, 4500, 4500, &vps, &sps, &pps, &w, &h); ok {
			t.Fatalf("expected SEI-only H.264 packet to be dropped")
		}

		// Parameter-set + SEI + AUD packet must capture SPS/PPS/dimensions, yet NOT emit a slice-less sample.
		if _, _, ok := AssembleVideoAU("h264", [][]byte{aud, SyntheticH264SPS, SyntheticH264PPS, sei}, 9000, 9000, &vps, &sps, &pps, &w, &h); ok {
			t.Fatalf("expected SPS+PPS+SEI-only H.264 packet to be dropped")
		}
		if !bytes.Equal(sps, SyntheticH264SPS) || !bytes.Equal(pps, SyntheticH264PPS) || w != 320 || h != 180 {
			t.Fatalf("parameter sets/dimensions not captured from SPS+PPS+SEI packet: sps=%d pps=%d %dx%d", len(sps), len(pps), w, h)
		}

		// SEI + VCL slice must emit a valid AU with previously captured SPS/PPS.
		au, _, ok := AssembleVideoAU("h264", [][]byte{sei, SyntheticH264IDR}, 13500, 13500, &vps, &sps, &pps, &w, &h)
		if !ok || !au.IsKeyframe || len(au.DataAVCC) == 0 || !bytes.Equal(au.SPS, SyntheticH264SPS) {
			t.Fatalf("expected SEI+IDR H.264 packet to emit valid keyframe AU, got ok=%v au=%+v", ok, au)
		}
	})

	t.Run("h265_sei_and_params_only", func(t *testing.T) {
		var vps, sps, pps []byte
		var w, h int

		h265VPS := []byte{0x40, 0x01, 0x0C, 0x01}      // type 32
		h265SPS := []byte{0x42, 0x01, 0x01, 0x01}      // type 33
		h265PPS := []byte{0x44, 0x01, 0xC1, 0x72}      // type 34
		prefixSEI := []byte{39 << 1, 0x01, 0x05, 0xAA} // type 39 (PREFIX_SEI_NUT)
		suffixSEI := []byte{40 << 1, 0x01, 0x05, 0xBB} // type 40 (SUFFIX_SEI_NUT)
		h265IDR := []byte{19 << 1, 0x01, 0xAF, 0x01}   // type 19 (IDR_W_RADL)

		if _, _, ok := AssembleVideoAU("h265", [][]byte{prefixSEI, suffixSEI}, 4500, 4500, &vps, &sps, &pps, &w, &h); ok {
			t.Fatalf("expected SEI-only H.265 packet to be dropped")
		}
		if _, _, ok := AssembleVideoAU("h265", [][]byte{h265VPS, h265SPS, h265PPS, prefixSEI}, 9000, 9000, &vps, &sps, &pps, &w, &h); ok {
			t.Fatalf("expected VPS+SPS+PPS+SEI-only H.265 packet to be dropped")
		}
		if !bytes.Equal(vps, h265VPS) || !bytes.Equal(sps, h265SPS) || !bytes.Equal(pps, h265PPS) {
			t.Fatalf("H.265 parameter sets not captured from non-VCL packet")
		}

		au, _, ok := AssembleVideoAU("h265", [][]byte{prefixSEI, h265IDR}, 13500, 13500, &vps, &sps, &pps, &w, &h)
		if !ok || !au.IsKeyframe || len(au.DataAVCC) == 0 {
			t.Fatalf("expected SEI+IDR H.265 packet to emit valid keyframe AU, got ok=%v au=%+v", ok, au)
		}
	})
}

func TestClientReceivesG711AudioWithUnwrappedRTPTS(t *testing.T) {
	srv, err := NewTestServer(TestServerOptions{
		FPS:        20,
		GOPSize:    5,
		AudioCodec: "pcma",
	})
	if err != nil {
		t.Fatalf("NewTestServer: %v", err)
	}
	defer func() { _ = srv.Close() }()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	cli, err := Dial(ctx, srv.URL(), ClientOptions{Transport: "tcp"})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = cli.Close() }()

	mulaw, sr, ch, ok := cli.G711Audio()
	if !ok || mulaw || sr != 8000 || ch != 1 {
		t.Fatalf("G711Audio() = (mulaw=%v, sr=%d, ch=%d, ok=%v), want (false, 8000, 1, true)", mulaw, sr, ch, ok)
	}

	runCtx, runCancel := context.WithCancel(ctx)
	var ptsList []uint64
	cli.OnG711Audio = func(pts uint64, isMulaw bool, sampleRate uint32, channels uint16, payload []byte) {
		if isMulaw || sampleRate != 8000 || channels != 1 || len(payload) == 0 {
			t.Errorf("unexpected G711 packet metadata: mulaw=%v sr=%d ch=%d len=%d", isMulaw, sampleRate, channels, len(payload))
		}
		ptsList = append(ptsList, pts)
		if len(ptsList) >= 4 {
			runCancel()
		}
	}

	_ = cli.Run(runCtx, func(_ uint8, _ RTPPacket) {})
	if len(ptsList) < 4 {
		t.Fatalf("expected >=4 G711 audio packets, got %d", len(ptsList))
	}
	for i := 1; i < len(ptsList); i++ {
		if ptsList[i]-ptsList[i-1] != 400 {
			t.Errorf("G711 pts[%d]-pts[%d] = %d, want 400 (50ms at 8kHz)", i, i-1, ptsList[i]-ptsList[i-1])
		}
	}
}

func TestAnnexBSanitizationAndSEIPreservation(t *testing.T) {
	t.Run("h265_leading_start_codes_and_sei_preserved", func(t *testing.T) {
		h265VPS := []byte{0x40, 0x01, 0x0C, 0x01}       // type 32
		h265SPS := []byte{0x42, 0x01, 0x01, 0x01}       // type 33
		h265PPS := []byte{0x44, 0x01, 0xC1, 0x72}       // type 34
		h265IDR := []byte{0x26, 0x01, 0xAF, 0x01, 0x02} // type 19
		// PREFIX_SEI_NUT (type 39) containing legal inner 00 00 01 and 00 00 00 01 binary payload (gortsplib #1156).
		prefixSEI := []byte{39 << 1, 0x01, 0x05, 0x00, 0x00, 0x01, 0xDE, 0xAD, 0x00, 0x00, 0x00, 0x01, 0xBE, 0xEF}
		suffixSEI := []byte{40 << 1, 0x01, 0x05, 0x00, 0x00, 0x01, 0xCA, 0xFE}

		prefixedVPS := append([]byte{0x00, 0x00, 0x00, 0x01}, h265VPS...)
		prefixedSPSAndPPS := append(append([]byte{0x00, 0x00, 0x01}, h265SPS...), append([]byte{0x00, 0x00, 0x00, 0x01}, h265PPS...)...)
		prefixedSEI := append([]byte{0x00, 0x00, 0x00, 0x01}, prefixSEI...)
		prefixedIDR := append([]byte{0x00, 0x00, 0x00, 0x01}, h265IDR...)
		emptyRemnant := []byte{0x00, 0x00, 0x00, 0x01}

		var vps, sps, pps []byte
		var w, h int
		au, relayNALUs, ok := AssembleVideoAU(
			"h265",
			[][]byte{emptyRemnant, prefixedVPS, prefixedSPSAndPPS, prefixedSEI, prefixedIDR, suffixSEI},
			9000, 9000, &vps, &sps, &pps, &w, &h,
		)
		if !ok {
			t.Fatalf("AssembleVideoAU H.265 with Annex-B prefixes failed")
		}
		if !au.Sanitized || !au.IsKeyframe {
			t.Fatalf("expected Sanitized=true IsKeyframe=true, got Sanitized=%v IsKeyframe=%v", au.Sanitized, au.IsKeyframe)
		}
		if !bytes.Equal(vps, h265VPS) || !bytes.Equal(sps, h265SPS) || !bytes.Equal(pps, h265PPS) {
			t.Fatalf("parameter sets corrupted after Annex-B strip: vps=%x sps=%x pps=%x", vps, sps, pps)
		}
		wantAVCC := mustAVCC(t, prefixSEI, h265IDR, suffixSEI)
		if !bytes.Equal(au.DataAVCC, wantAVCC) {
			t.Fatalf("H.265 AVCC mismatch (SEI inner start codes must stay intact):\ngot:  %x\nwant: %x", au.DataAVCC, wantAVCC)
		}
		if len(relayNALUs) != 6 {
			t.Fatalf("expected 6 sanitized relay NALUs (VPS,SPS,PPS,PREFIX_SEI,IDR,SUFFIX_SEI), got %d", len(relayNALUs))
		}
		if !bytes.Equal(relayNALUs[3], prefixSEI) || !bytes.Equal(relayNALUs[4], h265IDR) || !bytes.Equal(relayNALUs[5], suffixSEI) {
			t.Fatalf("relayNALUs did not preserve SEI or strip Annex-B cleanly")
		}
	})

	t.Run("h264_3byte_start_code_and_sei_preserved", func(t *testing.T) {
		h264SEI := []byte{0x06, 0x05, 0x00, 0x00, 0x01, 0x11, 0x22, 0x00, 0x00, 0x00, 0x01, 0x33}
		// Concatenated non-SEI packet (SPS + 3-byte start code + PPS + 4-byte start code + IDR).
		concat := append([]byte{0x00, 0x00, 0x01}, SyntheticH264SPS...)
		concat = append(concat, 0x00, 0x00, 0x01)
		concat = append(concat, SyntheticH264PPS...)
		concat = append(concat, 0x00, 0x00, 0x00, 0x01)
		concat = append(concat, SyntheticH264IDR...)

		var vps, sps, pps []byte
		var w, h int
		au, _, ok := AssembleVideoAU("h264", [][]byte{concat, h264SEI}, 18000, 18000, &vps, &sps, &pps, &w, &h)
		if !ok || !au.Sanitized || !au.IsKeyframe || w != 320 || h != 180 {
			t.Fatalf("unexpected H.264 sanitized AU: ok=%v sanitized=%v key=%v %dx%d", ok, au.Sanitized, au.IsKeyframe, w, h)
		}
		wantAVCC := mustAVCC(t, SyntheticH264IDR, h264SEI)
		if !bytes.Equal(au.DataAVCC, wantAVCC) {
			t.Fatalf("H.264 AVCC mismatch (SEI inner start codes must stay intact):\ngot:  %x\nwant: %x", au.DataAVCC, wantAVCC)
		}
	})
}

func TestH265OpenGOPCRADropsLeadingRASL(t *testing.T) {
	vps := []byte{0x40, 0x01, 0x0C, 0x01}          // type 32
	sps := []byte{0x42, 0x01, 0x01, 0x01}          // type 33
	pps := []byte{0x44, 0x01, 0xC1, 0x72}          // type 34
	cra := []byte{21 << 1, 0x01, 0xAF, 0x01, 0x02} // type 21 (CRA_NUT)
	raslN := []byte{8 << 1, 0x01, 0x11, 0x22}      // type 8 (RASL_N)
	raslR := []byte{9 << 1, 0x01, 0x33, 0x44}      // type 9 (RASL_R)
	trailR := []byte{1 << 1, 0x01, 0x55, 0x66}     // type 1 (TRAIL_R)

	dep := NewH265Depacketizer(vps, sps, pps)

	pushSingle := func(seq uint16, ts uint32, nalu []byte) []AccessUnit {
		return dep.Push(RTPPacket{
			Version:        2,
			Marker:         true,
			PayloadType:    96,
			SequenceNumber: seq,
			Timestamp:      ts,
			Payload:        nalu,
		})
	}

	// 1. Initial CRA_NUT must emit as a keyframe.
	if aus := pushSingle(1, 9000, cra); len(aus) != 1 || !aus[0].IsKeyframe {
		t.Fatalf("initial CRA_NUT expected 1 keyframe AU, got %+v", aus)
	}
	// 2. Leading RASL_N and RASL_R immediately after initial CRA must be dropped.
	if aus := pushSingle(2, 12000, raslN); len(aus) != 0 {
		t.Fatalf("expected leading RASL_N after initial CRA to be dropped, got %d AUs", len(aus))
	}
	if aus := pushSingle(3, 15000, raslR); len(aus) != 0 {
		t.Fatalf("expected leading RASL_R after initial CRA to be dropped, got %d AUs", len(aus))
	}
	// 3. First normal TRAIL_R picture clears initial CRA guard and emits.
	if aus := pushSingle(4, 18000, trailR); len(aus) != 1 || aus[0].IsKeyframe {
		t.Fatalf("expected TRAIL_R after CRA to emit non-keyframe AU, got %+v", aus)
	}
	// 4. Subsequent CRA_NUT in the same stream has prior GOP references; following RASL_R must pass through.
	if aus := pushSingle(5, 21000, cra); len(aus) != 1 || !aus[0].IsKeyframe {
		t.Fatalf("second CRA_NUT expected 1 keyframe AU, got %+v", aus)
	}
	if aus := pushSingle(6, 24000, raslR); len(aus) != 1 {
		t.Fatalf("RASL_R after non-initial CRA should emit (prior GOP decoded), got %d AUs", len(aus))
	}
}
