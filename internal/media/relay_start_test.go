package media

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

func newHubRelaySource(t *testing.T) (*rtsp.RelayServer, string) {
	t.Helper()
	hub, err := NewHub(nil, HubOptions{RTSPRelayEnabled: true, RTSPListenAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	if err := hub.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hub.Close() })

	camera := rtsp.NewRelayServer(rtsp.RelayOptions{ListenAddr: "127.0.0.1:0"})
	if err := camera.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = camera.Close() })
	hub.SyncCamera(CameraSpec{ID: "porch", Mode: ModeWatchOnly, MainStreamURL: "rtsp://" + camera.Addr() + "/source"})
	return camera, "rtsp://" + hub.RTSPRelayAddr() + "/porch/main"
}

func TestHubRelayStartsWithinGOP(t *testing.T) {
	// An upstream relay can send a complete GOP as soon as PLAY succeeds.
	// Only emit one IDR so neither reader can recover from a missed packet.
	camera, url := newHubRelaySource(t)
	gen := rtsp.NewSyntheticGenerator(30, 60, true)
	camera.PublishStream("source", gen.SDP())
	emit := func() rtsp.SyntheticFrame {
		frame := gen.NextFrame()
		camera.PushVideo("source", frame.RTPPackets, frame.AccessUnit.IsKeyframe)
		return frame
	}
	prefix := []rtsp.SyntheticFrame{emit(), emit(), emit(), emit()}

	cold := subscribeRelayVideo(t, url)
	for _, frame := range prefix {
		checkRelayPackets(t, "cold", cold, frame.RTPPackets)
	}
	warm := subscribeRelayVideo(t, url)
	for _, frame := range prefix {
		checkRelayPackets(t, "warm", warm, frame.RTPPackets)
	}
	for range 3 {
		frame := emit()
		checkRelayPackets(t, "cold live", cold, frame.RTPPackets)
		checkRelayPackets(t, "warm live", warm, frame.RTPPackets)
	}
}

func TestHubRelayTrailingSEI(t *testing.T) {
	camera, url := newHubRelaySource(t)
	camera.PublishStream("source", rtsp.NewSyntheticGenerator(30, 60, false).SDP())
	encoder := rtsp.NewH264Packetizer(96, 1, 16)
	send := func(ts uint64, nalu []byte, key bool) []rtsp.RTPPacket {
		packets := encoder.Packetize([][]byte{nalu}, ts)
		camera.PushVideo("source", packets, key)
		return packets
	}
	prefix := send(0, rtsp.SyntheticH264IDR, true)
	prefix = append(prefix, send(3000, rtsp.SyntheticH264PSlice, false)...)
	live := subscribeRelayVideo(t, url)
	checkRelayPackets(t, "prefix", live, prefix)

	// Tapo sends a separately marked SEI after a marked IDR with the same
	// timestamp. The next picture fits one packet, then a FU-A follows.
	gop := send(6000, rtsp.SyntheticH264IDR, true)
	sei := []byte{0x06, 0x05, 0x01, 0xAA, 0x80}
	send(6000, sei, false)
	send(6000, sei, false)
	gop = append(gop, send(9000, rtsp.SyntheticH264PSlice, false)...)
	gop = append(gop, send(12000, largePSlice(), false)...)
	// No more extra packets. Regular pictures must keep their timing.
	gop = append(gop, send(15000, rtsp.SyntheticH264PSlice, false)...)
	for i := range gop {
		gop[i].SequenceNumber = gop[0].SequenceNumber + uint16(i)
	}
	checkRelayPackets(t, "live", live, gop)
	checkRelayPackets(t, "cached", subscribeRelayVideo(t, url), gop)
}

func TestHubRelayMarkerlessBeforeFragment(t *testing.T) {
	camera, url := newHubRelaySource(t)
	camera.PublishStream("source", rtsp.NewSyntheticGenerator(30, 60, false).SDP())
	encoder := rtsp.NewH264Packetizer(96, 1, 16)
	key := encoder.Packetize([][]byte{rtsp.SyntheticH264IDR}, 0)
	single := encoder.Packetize([][]byte{rtsp.SyntheticH264PSlice}, 3000)
	fragmented := encoder.Packetize([][]byte{largePSlice()}, 6000)

	// Only the first FU-A packet tells the relay that the previous
	// timestamp ended. It must supply the marker on that single slice.
	unmarked := single[0]
	unmarked.Marker = false
	unmarked.Raw = rtsp.MarshalRTP(unmarked)
	camera.PushVideo("source", key, true)
	camera.PushVideo("source", []rtsp.RTPPacket{unmarked}, false)
	// A marker on a non-final fragment cannot close the picture either.
	early := slices.Clone(fragmented)
	early[0].Raw = bytes.Clone(early[0].Raw)
	early[0].SetMarker(true)
	camera.PushVideo("source", early, false)
	checkRelayPackets(t, "inferred marker", subscribeRelayVideo(t, url), slices.Concat(key, single, fragmented))
}

func largePSlice() []byte {
	return append(bytes.Clone(rtsp.SyntheticH264PSlice), bytes.Repeat([]byte{0x55}, 24)...)
}

func TestHubRelayRepacketizedKeyframe(t *testing.T) {
	camera, url := newHubRelaySource(t)
	camera.PublishStream("source", rtsp.NewSyntheticGenerator(30, 60, false).SDP())
	encoder := rtsp.NewH264Packetizer(96, 1, 32)
	camera.PushVideo("source", encoder.Packetize([][]byte{rtsp.SyntheticH264IDR}, 0), true)
	camera.PushVideo("source", encoder.Packetize([][]byte{rtsp.SyntheticH264PSlice}, 3000), false)
	live := subscribeRelayVideo(t, url)
	nextRelayPacket(t, live)
	before := nextRelayPacket(t, live)

	// An embedded Annex-B start code requires repair. The SPS and IDR
	// packets become one aggregate packet between two untouched frames.
	broken := append(bytes.Clone(rtsp.SyntheticH264IDR), 0, 0, 1, 0x06, 0x05, 0x01, 0xAA, 0x80)
	source := encoder.Packetize([][]byte{rtsp.SyntheticH264SPS, broken}, 6000)
	if len(source) != 2 {
		t.Fatalf("expected two source packets, got %d", len(source))
	}
	camera.PushVideo("source", source, true)
	camera.PushVideo("source", encoder.Packetize([][]byte{rtsp.SyntheticH264PSlice}, 9000), false)
	key := nextRelayPacket(t, live)
	predicted := nextRelayPacket(t, live)
	if key.Timestamp-before.Timestamp != 3000 {
		t.Fatalf("repair changed frame timing from %d to %d", before.Timestamp, key.Timestamp)
	}
	if !key.Marker || !bytes.Contains(key.Payload, rtsp.SyntheticH264SPS) ||
		!bytes.Contains(key.Payload, rtsp.SyntheticH264IDR) || !bytes.Equal(predicted.Payload, rtsp.SyntheticH264PSlice) {
		t.Fatalf("unexpected repaired keyframe %x or following slice %x", key.Payload, predicted.Payload)
	}
	checkRelayContinuity(t, before, key, predicted)
	checkRelayReplay(t, url, key, predicted)
}

func TestHubRelayUpstreamReconnect(t *testing.T) {
	camera, url := newHubRelaySource(t)
	// Republishing the same SDP resets camera counters while the viewer
	// stays connected to the same relay stream.
	publish := func() {
		gen := rtsp.NewSyntheticGenerator(30, 60, false)
		camera.PublishStream("source", gen.SDP())
		for range 2 {
			frame := gen.NextFrame()
			camera.PushVideo("source", frame.RTPPackets, frame.AccessUnit.IsKeyframe)
		}
	}
	publish()
	live := subscribeRelayVideo(t, url)
	first := nextRelayPacket(t, live)
	before := nextRelayPacket(t, live)
	camera.UnpublishStream("source")
	publish()
	key := nextRelayPacket(t, live)
	predicted := nextRelayPacket(t, live)
	if !bytes.Equal(first.Payload, key.Payload) || !bytes.Equal(before.Payload, predicted.Payload) {
		t.Fatal("unexpected video payloads after reconnect")
	}
	checkRelayContinuity(t, before, key, predicted)
	checkRelayReplay(t, url, key, predicted)
}

func checkRelayPackets(t *testing.T, name string, packets <-chan rtsp.RTPPacket, source []rtsp.RTPPacket) {
	t.Helper()
	for _, want := range source {
		got := nextRelayPacket(t, packets)
		if got.SequenceNumber != want.SequenceNumber || got.Timestamp != want.Timestamp ||
			got.Marker != want.Marker || !bytes.Equal(got.Payload, want.Payload) {
			t.Fatalf("%s: got RTP seq=%d ts=%d marker=%t payload=%x, want seq=%d ts=%d marker=%t payload=%x",
				name, got.SequenceNumber, got.Timestamp, got.Marker, got.Payload,
				want.SequenceNumber, want.Timestamp, want.Marker, want.Payload)
		}
	}
}

func checkRelayContinuity(t *testing.T, before, key, predicted rtsp.RTPPacket) {
	t.Helper()
	if key.SSRC != before.SSRC || predicted.SSRC != before.SSRC ||
		key.SequenceNumber != before.SequenceNumber+1 || predicted.SequenceNumber != key.SequenceNumber+1 ||
		int32(key.Timestamp-before.Timestamp) <= 0 || predicted.Timestamp-key.Timestamp != 3000 {
		t.Fatalf("RTP discontinuity: SSRC %d→%d→%d, sequence %d→%d→%d, timestamp %d→%d→%d",
			before.SSRC, key.SSRC, predicted.SSRC,
			before.SequenceNumber, key.SequenceNumber, predicted.SequenceNumber,
			before.Timestamp, key.Timestamp, predicted.Timestamp)
	}
}

func checkRelayReplay(t *testing.T, url string, frames ...rtsp.RTPPacket) {
	t.Helper()
	joined := subscribeRelayVideo(t, url)
	for _, want := range frames {
		if got := nextRelayPacket(t, joined); !bytes.Equal(got.Raw, want.Raw) {
			t.Fatalf("replayed packet %x, want live packet %x", got.Raw, want.Raw)
		}
	}
}

func nextRelayPacket(t *testing.T, packets <-chan rtsp.RTPPacket) rtsp.RTPPacket {
	t.Helper()
	select {
	case pkt, ok := <-packets:
		if !ok {
			t.Fatal("relay closed the viewer session")
		}
		return pkt
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for relay packet")
		return rtsp.RTPPacket{}
	}
}

func subscribeRelayVideo(t *testing.T, rawURL string) <-chan rtsp.RTPPacket {
	t.Helper()
	c, err := rtsp.Dial(t.Context(), rawURL, rtsp.ClientOptions{Transport: "tcp"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	packets := make(chan rtsp.RTPPacket, 64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(packets)
		_ = c.Run(ctx, func(_ uint8, pkt rtsp.RTPPacket) {
			select {
			case packets <- pkt:
			case <-ctx.Done():
			}
		})
	}()
	t.Cleanup(func() {
		_ = c.Close()
		<-done
	})
	return packets
}
