package rtsp

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/conn"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/headers"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

func TestRelayGOPBoundaries(t *testing.T) {
	var g relayGOP
	video := &description.Media{Type: description.MediaTypeVideo}
	now := time.Now()
	push := func(seq uint16, key bool) {
		g.append(relayPacket{media: video, packet: rtp.Packet{Header: rtp.Header{SequenceNumber: seq}}, ntp: now}, key)
	}
	check := func(n int) {
		t.Helper()
		if len(g.packets) != n {
			t.Fatalf("cached %d packets, want %d", len(g.packets), n)
		}
	}

	push(65534, false)
	check(0)
	push(65535, true)
	push(0, false)
	check(2)
	push(2, false)
	push(3, false)
	check(0)

	for i := range maxRelayGOPPackets {
		push(uint16(i), i == 0)
	}
	check(maxRelayGOPPackets)
	push(maxRelayGOPPackets, false)
	check(0)

	push(5, true)
	now = now.Add(maxRelayGOPAge + time.Millisecond)
	push(6, false)
	check(0)
	push(7, true)
	push(8, true)
	check(1)
	if g.packets[0].packet.SequenceNumber != 8 {
		t.Fatal("expected the newest keyframe")
	}
}

func TestRelaySubscriberChannelRemappingAndFiltering(t *testing.T) {
	relay := NewRelayServer(RelayOptions{ListenAddr: "127.0.0.1:0"})
	if err := relay.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = relay.Close() }()

	const path = "remap/main"
	relay.PublishStream(path, BuildSDP("Remap Test", []MediaTrack{
		{Type: "video", Codec: "h264", PayloadType: 96, ClockRate: 90000, ControlURL: "trackID=0", SPS: SyntheticH264SPS, PPS: SyntheticH264PPS},
		{Type: "audio", Codec: "aac", PayloadType: 97, ClockRate: 16000, Channels: 1, ControlURL: "trackID=1", AudioConfig: []byte{0x14, 0x08}},
	}))
	idr := RTPPacket{Version: 2, PayloadType: 96, SequenceNumber: 10, Timestamp: 9000, Marker: true, Payload: SyntheticH264IDR}
	idr.Raw = MarshalRTP(idr)
	audio := NewAACPacketizer(97, 1).Packetize(SyntheticAACFrame, 1600)
	next := RTPPacket{Version: 2, PayloadType: 96, SequenceNumber: 11, Timestamp: 12000, Marker: true, Payload: SyntheticH264PSlice}
	for _, withAudio := range []bool{false, true} {
		t.Run(fmt.Sprintf("audio=%t", withAudio), func(t *testing.T) {
			relay.PushVideo(path, []RTPPacket{idr}, true)
			relay.PushRTP(path, 2, audio.Raw)
			c, info := playRelay(t, relay, path, withAudio)
			wantInfo := []RTPPacket{idr}
			if withAudio {
				wantInfo = []RTPPacket{audio, idr}
			}
			if len(info) != len(wantInfo) {
				t.Fatalf("unexpected tracks in RTP-Info: %v", info.Marshal())
			}
			for i, want := range wantInfo {
				if info[i].SequenceNumber == nil || *info[i].SequenceNumber != want.SequenceNumber ||
					info[i].Timestamp == nil || *info[i].Timestamp != want.Timestamp {
					t.Fatalf("wrong playback start for track %d: %v", i, info.Marshal())
				}
			}
			relay.PushRTP(path, 0, MarshalRTP(next))

			videoCNAME := readRelayPacket(t, c, 4, idr, true)
			if withAudio && readRelayPacket(t, c, 0, audio, true) != videoCNAME {
				t.Fatal("audio and video RTCP reports have different CNAMEs")
			}
			readRelayPacket(t, c, 4, next, false)
		})
	}
}

func playRelay(t *testing.T, relay *RelayServer, path string, withAudio bool) (*conn.Conn, headers.RTPInfo) {
	t.Helper()
	nc, err := net.DialTimeout("tcp", relay.Addr(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = nc.Close() })
	_ = nc.SetDeadline(time.Now().Add(3 * time.Second))
	c := conn.NewConn(bufio.NewReader(nc), nc)
	session := ""
	seq := 0
	request := func(method, suffix, transport string) *base.Response {
		t.Helper()
		seq++
		if _, err := fmt.Fprintf(nc, "%s rtsp://%s/%s%s RTSP/1.0\r\nCSeq: %d\r\n%s%s\r\n",
			method, relay.Addr(), path, suffix, seq, session, transport); err != nil {
			t.Fatal(err)
		}
		res, err := c.ReadResponse()
		if err != nil || res.StatusCode != base.StatusOK {
			t.Fatalf("%s: response=%+v err=%v", method, res, err)
		}
		id, _, _ := strings.Cut(res.Header["Session"][0], ";")
		session = "Session: " + id + "\r\n"
		return res
	}
	// SETUP order need not match SDP order or packet arrival order.
	if withAudio {
		request("SETUP", "/trackID=1", "Transport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n")
	}
	request("SETUP", "/trackID=0", "Transport: RTP/AVP/TCP;unicast;interleaved=4-5\r\n")
	res := request("PLAY", "", "")
	var info headers.RTPInfo
	if err := info.Unmarshal(res.Header["RTP-Info"]); err != nil {
		t.Fatalf("RTP-Info=%v err=%v", info, err)
	}
	return c, info
}

func readRelayPacket(t *testing.T, c *conn.Conn, channel int, want RTPPacket, first bool) string {
	t.Helper()
	var report rtcp.CompoundPacket
	for {
		f, err := c.ReadInterleavedFrame()
		if err != nil {
			t.Fatal(err)
		}
		if f.Channel%2 == 1 {
			// gortsplib also sends periodic reports on each track.
			if first && f.Channel == channel+1 && report == nil {
				if err := report.Unmarshal(f.Payload); err != nil {
					t.Fatal(err)
				}
			}
			continue
		}
		var pkt rtp.Packet
		if err := pkt.Unmarshal(f.Payload); err != nil {
			t.Fatal(err)
		}
		if f.Channel != channel || pkt.SequenceNumber != want.SequenceNumber || pkt.Timestamp != want.Timestamp ||
			pkt.PayloadType != want.PayloadType || !bytes.Equal(pkt.Payload, want.Payload) {
			t.Fatalf("unexpected RTP on channel %d: %+v", f.Channel, pkt)
		}
		if !first {
			return ""
		}
		cname, err := report.CNAME()
		if err != nil || cname == "" {
			t.Fatalf("missing initial RTCP CNAME on channel %d: %v", channel, err)
		}
		sr, ok := report[0].(*rtcp.SenderReport)
		if !ok || sr.SSRC != pkt.SSRC || sr.NTPTime == 0 || sr.RTPTime != pkt.Timestamp {
			t.Fatalf("incorrect startup sender report on channel %d: %+v", channel, sr)
		}
		return cname
	}
}
