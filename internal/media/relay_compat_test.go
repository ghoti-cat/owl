package media

import (
	"bytes"
	"slices"
	"testing"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"

	"github.com/ghoti-cat/owl/internal/media/fmp4"
	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

func TestRTSPVideoRecoversAfterLostFUTail(t *testing.T) {
	p := newStreamPipeline(streamConfig{}, nil, nil, nil, nil)
	track := &rtsp.MediaTrack{
		Type: "video", Codec: fmp4.CodecH264, ClockRate: fmp4.VideoTimescale,
		PayloadType: 96, SPS: rtsp.SyntheticH264SPS, PPS: rtsp.SyntheticH264PPS,
	}
	session := newRTSPVideoSession(p, "source", track, nil)
	encoder := rtsp.NewH264Packetizer(track.PayloadType, 1, 16)
	send := func(packets []rtsp.RTPPacket) {
		for _, pkt := range packets {
			session.onPacket(t.Context(), pkt)
		}
	}
	send(encoder.Packetize([][]byte{rtsp.SyntheticH264IDR}, 0))

	// Lose the final FU-A. The buffered AUD must not delay the next
	// complete picture or move it to the following picture's timestamp.
	damaged := encoder.Packetize([][]byte{{0x09, 0xf0}, largePSlice()}, 3000)
	send(damaged[:len(damaged)-1])
	for _, frame := range []struct {
		ts   uint64
		nalu []byte
		key  bool
	}{
		{6000, rtsp.SyntheticH264IDR, true},
		{9000, rtsp.SyntheticH264PSlice, false},
		{12000, rtsp.SyntheticH264IDR, true},
	} {
		send(encoder.Packetize([][]byte{frame.nalu}, frame.ts))
		want, err := h264.AVCC{frame.nalu}.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		got := p.pendingLiveVideo
		if got == nil || got.PTS90k != frame.ts || got.PTSOffset != 0 ||
			got.IsKeyframe != frame.key || !bytes.Equal(got.DataAVCC, want) {
			t.Fatalf("expected picture %x at %d, got %+v", frame.nalu, frame.ts, got)
		}
	}
}

func TestHubRelayCachesLargeIDR(t *testing.T) {
	camera, url := newHubRelaySource(t)
	camera.PublishStream("source", rtsp.NewSyntheticGenerator(30, 60, false).SDP())
	const payloadSize = 1200
	encoder := rtsp.NewH264Packetizer(96, 1, payloadSize)
	send := func(ts uint64, nalu []byte, key bool) []rtsp.RTPPacket {
		packets := encoder.Packetize([][]byte{nalu}, ts)
		camera.PushVideo("source", packets, key)
		return packets
	}
	prefix := send(0, rtsp.SyntheticH264IDR, true)
	prefix = append(prefix, send(3000, rtsp.SyntheticH264PSlice, false)...)
	live := subscribeRelayVideo(t, url)
	checkRelayPackets(t, "prefix", live, prefix)

	// A C120 IDR can span 352 FU-A packets. Wait for the following P
	// picture on the live connection before joining from the cache.
	idr := append(bytes.Clone(rtsp.SyntheticH264IDR), bytes.Repeat([]byte{0x55}, 351*(payloadSize-2))...)
	key := send(6000, idr, true)
	if len(key) != 352 {
		t.Fatalf("got %d IDR packets, want 352", len(key))
	}
	gop := slices.Concat(key, send(9000, rtsp.SyntheticH264PSlice, false))
	checkRelayPackets(t, "live", live, gop)
	checkRelayPackets(t, "cached", subscribeRelayVideo(t, url), gop)
}

func TestHubRelayStandaloneH264Metadata(t *testing.T) {
	camera, url := newHubRelaySource(t)
	camera.PublishStream("source", rtsp.NewSyntheticGenerator(30, 60, false).SDP())
	encoder := rtsp.NewH264Packetizer(96, 1, 20)
	send := func(ts uint64, key bool, nalus ...[]byte) []rtsp.RTPPacket {
		packets := encoder.Packetize(nalus, ts)
		camera.PushVideo("source", packets, key)
		return packets
	}
	prefix := send(0, true, rtsp.SyntheticH264IDR)
	prefix = append(prefix, send(3000, false, rtsp.SyntheticH264PSlice)...)
	live := subscribeRelayVideo(t, url)
	checkRelayPackets(t, "prefix", live, prefix)

	// The same separately marked SEI is redundant after a completed IDR
	// but valid before the next picture, even after a marked STAP-A.
	sei := []byte("\x06\x05\x20synthetic-camera0123456789abcdef\x80")
	key := send(6000, true, rtsp.SyntheticH264IDR)
	trailing := send(6000, false, sei)
	params := send(9000, false, rtsp.SyntheticH264SPS, rtsp.SyntheticH264PPS)
	leading := send(9000, false, sei)
	next := send(9000, false, rtsp.SyntheticH264PSlice)
	if len(trailing) < 2 || len(params) != 1 || params[0].Payload[0]&0x1f != byte(h264.NALUTypeSTAPA) {
		t.Fatal("expected fragmented SEI and aggregated SPS/PPS")
	}
	gop := slices.Concat(key, params, leading, next)
	for i := len(key); i < len(gop); i++ {
		gop[i].SequenceNumber -= uint16(len(trailing))
	}
	checkRelayPackets(t, "live", live, gop)
	checkRelayPackets(t, "cached", subscribeRelayVideo(t, url), gop)
}
