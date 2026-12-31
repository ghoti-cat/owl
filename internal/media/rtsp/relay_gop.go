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
	// MaxRelayGOPPackets bounds both pending frame assembly and startup replay.
	MaxRelayGOPPackets = relayWriteQueueSize / 2
	maxRelayGOPAge     = 4 * time.Second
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
	lastSent, lastNTP  time.Time
	lastTS, tsOffset   uint32
	lastSeq, seqOffset uint16
	restart            bool
}

func (t *relayTimeline) translate(pkt *rtp.Packet, now time.Time, rate int) time.Time {
	if t.restart {
		if !t.lastSent.IsZero() {
			elapsed := max(int64(now.Sub(t.lastSent).Seconds()*float64(rate)), 1)
			t.seqOffset = t.lastSeq + 1 - pkt.SequenceNumber
			t.tsOffset = t.lastTS + uint32(elapsed) - pkt.Timestamp
		}
		t.lastNTP = time.Time{}
		t.restart = false
	}
	pkt.SequenceNumber += t.seqOffset
	pkt.Timestamp += t.tsOffset
	t.lastNTP = t.reportTime(pkt.Timestamp, now, rate)
	t.lastSent, t.lastSeq, t.lastTS = now, pkt.SequenceNumber, pkt.Timestamp
	return t.lastNTP
}

// reportTime maps the media clock to the wall clock for RTCP sender reports.
// Packet arrival jitter and AAC encoder bursts otherwise appear as sudden
// clock changes, making receivers assign a previous DTS to the next sample.
func (t *relayTimeline) reportTime(ts uint32, now time.Time, rate int) time.Time {
	if t.lastNTP.IsZero() || rate <= 0 {
		return now
	}
	// A signed delta preserves both timestamp wraps and B-frame reordering.
	step := time.Duration(int32(ts-t.lastTS)) * time.Second / time.Duration(rate)
	if step == 0 {
		return t.lastNTP
	}
	elapsed := now.Sub(t.lastSent)
	if step.Abs() > 2*time.Second && (step-elapsed).Abs() > 2*time.Second {
		// The source reset its clock without opening a new connection.
		return now
	}
	// Follow slow clock drift by at most 1 ms/s of wall time. Even a burst
	// after a pause must not undo a sample's progress in a single report.
	predicted := t.lastNTP.Add(step)
	limit := min(max(elapsed, 0), time.Second) / 1000
	return predicted.Add(min(max(now.Sub(predicted), -limit), limit))
}

type relayGOP struct {
	startedAt    time.Time
	packets      []relayPacket
	nextVideoSeq uint16
}

func (g *relayGOP) reset() {
	clear(g.packets)
	g.packets = g.packets[:0]
}

func (g *relayGOP) expired(now time.Time) bool {
	return len(g.packets) > 0 && now.Sub(g.startedAt) > maxRelayGOPAge
}

func (g *relayGOP) append(p relayPacket, keyframe bool, now time.Time) {
	if keyframe {
		g.reset()
		g.startedAt = now
	} else if len(g.packets) == 0 {
		return
	}
	video := p.media.Type == description.MediaTypeVideo
	if len(g.packets) == MaxRelayGOPPackets || g.expired(now) ||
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
	reportTime := next.translate(&pkt, now, media.Formats[0].ClockRate())
	if err := e.stream.WritePacketRTPWithNTP(media, &pkt, reportTime); err != nil {
		e.gop.reset()
		return
	}
	*timeline = next
	e.gop.append(relayPacket{media, pkt, reportTime}, keyframe, now)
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
