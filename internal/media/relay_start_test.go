package media

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

func TestHubRelayStartsWithinGOP(t *testing.T) {
	hub, err := NewHub(nil, HubOptions{RTSPRelayEnabled: true, RTSPListenAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	if err := hub.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hub.Close() })

	// An upstream relay can send a complete GOP as soon as PLAY succeeds.
	// Only emit one IDR so neither reader can recover from a missed packet.
	camera := rtsp.NewRelayServer(rtsp.RelayOptions{ListenAddr: "127.0.0.1:0"})
	if err := camera.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = camera.Close() })
	gen := rtsp.NewSyntheticGenerator(30, 60, true)
	camera.PublishStream("source", gen.SDP())
	emit := func() rtsp.SyntheticFrame {
		frame := gen.NextFrame()
		camera.PushVideo("source", frame.RTPPackets, frame.AccessUnit.IsKeyframe)
		return frame
	}
	prefix := []rtsp.SyntheticFrame{emit(), emit(), emit(), emit()}
	hub.SyncCamera(CameraSpec{ID: "porch", Mode: ModeWatchOnly, MainStreamURL: "rtsp://" + camera.Addr() + "/source"})

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	checkFrame := func(name string, packets <-chan rtsp.RTPPacket, frame rtsp.SyntheticFrame) {
		t.Helper()
		for _, want := range frame.RTPPackets {
			select {
			case got, ok := <-packets:
				if !ok {
					t.Fatalf("%s: stream closed before RTP seq=%d", name, want.SequenceNumber)
				}
				if got.SequenceNumber != want.SequenceNumber || got.Timestamp != want.Timestamp ||
					got.Marker != want.Marker || !bytes.Equal(got.Payload, want.Payload) {
					t.Fatalf("%s: got RTP seq=%d ts=%d marker=%t payload=%x, want seq=%d ts=%d marker=%t payload=%x",
						name, got.SequenceNumber, got.Timestamp, got.Marker, got.Payload,
						want.SequenceNumber, want.Timestamp, want.Marker, want.Payload)
				}
			case <-ctx.Done():
				t.Fatalf("%s: timed out waiting for RTP seq=%d", name, want.SequenceNumber)
			}
		}
	}

	url := "rtsp://" + hub.RTSPRelayAddr() + "/porch/main"
	cold := subscribeRelayVideo(t, url)
	for _, frame := range prefix {
		checkFrame("cold", cold, frame)
	}
	warm := subscribeRelayVideo(t, url)
	for _, frame := range prefix {
		checkFrame("warm", warm, frame)
	}
	for range 3 {
		frame := emit()
		checkFrame("cold live", cold, frame)
		checkFrame("warm live", warm, frame)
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
