package rtsp

import (
	"slices"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/headers"
	"github.com/bluenviron/gortsplib/v5/pkg/ntp"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"

	"github.com/ghoti-cat/owl/internal/cryptoutil"
)

// TCP writers drain only after the PLAY response. Leave room for RTCP and
// incoming live packets, even when the entire cached GOP is queued at once.
const (
	relayWriteQueueSize = 4096
	maxRelayGOPPackets  = relayWriteQueueSize / 2
	maxRelayGOPAge      = 4 * time.Second
)

type relayPacket struct {
	media  *description.Media
	packet rtp.Packet
	ntp    time.Time
}

// gortsplib keeps the downstream SSRC across same-SDP reconnects. Translate
// the new source's first packet, then preserve all source deltas, including
// missing packets, reordered presentation timestamps and natural wraps.
type relayTimeline struct {
	lastSent           time.Time
	lastTS, tsOffset   uint32
	lastSeq, seqOffset uint16
	restart            bool
}

func (t *relayTimeline) translate(pkt *rtp.Packet, now time.Time, rate int) {
	if t.restart {
		if !t.lastSent.IsZero() {
			elapsed := max(int64(now.Sub(t.lastSent).Seconds()*float64(rate)), 1)
			t.seqOffset = t.lastSeq + 1 - pkt.SequenceNumber
			t.tsOffset = t.lastTS + uint32(elapsed) - pkt.Timestamp
		}
		t.restart = false
	}
	pkt.SequenceNumber += t.seqOffset
	pkt.Timestamp += t.tsOffset
	t.lastSent, t.lastSeq, t.lastTS = now, pkt.SequenceNumber, pkt.Timestamp
}

type relayGOP struct {
	packets      []relayPacket
	nextVideoSeq uint16
}

func (g *relayGOP) reset() {
	clear(g.packets)
	g.packets = g.packets[:0]
}

func (g *relayGOP) expired(now time.Time) bool {
	return len(g.packets) > 0 && now.Sub(g.packets[0].ntp) > maxRelayGOPAge
}

func (g *relayGOP) append(p relayPacket, keyframe bool) {
	if keyframe {
		g.reset()
	} else if len(g.packets) == 0 {
		return
	}
	video := p.media.Type == description.MediaTypeVideo
	if len(g.packets) == maxRelayGOPPackets || g.expired(p.ntp) ||
		(video && !keyframe && p.packet.SequenceNumber != g.nextVideoSeq) {
		// A partial GOP cannot seed a decoder. Resume at the next keyframe.
		g.reset()
		return
	}
	if video {
		g.nextVideoSeq = p.packet.SequenceNumber + 1
	}
	g.packets = append(g.packets, p)
}

func (e *relayStreamEntry) writeRTP(media *description.Media, raw []byte, now time.Time, keyframe bool) {
	if media == nil || len(media.Formats) == 0 {
		return
	}
	var pkt rtp.Packet
	if err := pkt.Unmarshal(raw); err != nil {
		e.gop.reset()
		return
	}
	// gortsplib indexes tracks by payload type. Normalize camera-specific IDs.
	matched := false
	for _, f := range media.Formats {
		if f.PayloadType() == pkt.PayloadType {
			matched = true
			break
		}
	}
	if !matched {
		pkt.PayloadType = media.Formats[0].PayloadType()
	}
	timeline := &e.video
	if media == e.audioMedia {
		timeline = &e.audio
	}
	next := *timeline
	next.translate(&pkt, now, media.Formats[0].ClockRate())
	if err := e.stream.WritePacketRTPWithNTP(media, &pkt, now); err != nil {
		e.gop.reset()
		return
	}
	*timeline = next
	e.gop.append(relayPacket{media, pkt, now}, keyframe)
}

// finishPlay releases the lock taken in OnPlay. Only enqueue into the joining
// session; the shared ServerStream continues to handle all live fan-out.
func (e *relayStreamEntry) finishPlay(session *gortsplib.ServerSession, res *base.Response) {
	defer e.mu.Unlock()
	if res.StatusCode != base.StatusOK || session == nil || len(e.gop.packets) == 0 || e.gop.expired(time.Now()) {
		return
	}
	medias := session.Medias()
	if !slices.Contains(medias, e.videoMedia) {
		return
	}
	var info headers.RTPInfo
	if err := info.Unmarshal(res.Header["RTP-Info"]); err != nil || len(info) != len(medias) {
		return
	}
	if err := e.gop.replay(session, medias, info); err != nil {
		// A partial burst cannot safely transition into the live stream.
		session.Close()
		return
	}
	res.Header["RTP-Info"] = info.Marshal()
}

func (g *relayGOP) replay(session *gortsplib.ServerSession, medias []*description.Media, info headers.RTPInfo) error {
	// RTP-Info describes the live edge in SETUP order. Announce the first
	// queued packet for each subscribed track instead.
	seen := make([]bool, len(medias))
	cname := cryptoutil.RandomBase64URL(12)
	for _, p := range g.packets {
		i := slices.Index(medias, p.media)
		if i < 0 {
			continue
		}
		if !seen[i] {
			seen[i] = true
			info[i].SequenceNumber = new(p.packet.SequenceNumber)
			info[i].Timestamp = new(p.packet.Timestamp)
			// Associate both clocks at startup (RFC 6051 section 2.1.1). VLC
			// can discard the burst if the first report arrives too late.
			if err := session.WritePacketRTCP(p.media, &rtcp.CompoundPacket{
				&rtcp.SenderReport{SSRC: p.packet.SSRC, NTPTime: ntp.Encode(p.ntp), RTPTime: p.packet.Timestamp},
				rtcp.NewCNAMESourceDescription(p.packet.SSRC, cname),
			}); err != nil {
				return err
			}
		}
		if err := session.WritePacketRTPWithNTP(p.media, &p.packet, p.ntp); err != nil {
			return err
		}
	}
	return nil
}
