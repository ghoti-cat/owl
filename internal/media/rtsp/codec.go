// Package rtsp provides pure-Go RTSP/RTSPS client ingest, a downstream RTSP
// relay server, codec depacketizers/packetizers, and a localhost mock server
// built on github.com/bluenviron/gortsplib/v5 and github.com/bluenviron/mediacommon/v2.
package rtsp

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph265"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtpmpeg4audio"
	"github.com/bluenviron/gortsplib/v5/pkg/sdpunmarshaler"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"

	"github.com/ghoti-cat/owl/internal/media/fmp4"
)

// RTPPacket represents a parsed RTP packet together with its wire bytes.
type RTPPacket struct {
	Version        uint8
	Marker         bool
	PayloadType    uint8
	SequenceNumber uint16
	Timestamp      uint32
	SSRC           uint32
	Payload        []byte
	Raw            []byte
}

// SetSequenceNumber updates a privately owned packet before relay fan-out.
func (p *RTPPacket) SetSequenceNumber(seq uint16) {
	p.SequenceNumber = seq
	if len(p.Raw) >= 4 {
		binary.BigEndian.PutUint16(p.Raw[2:4], seq)
	}
}

// SetMarker keeps a corrected access-unit boundary in sync with the wire bytes.
func (p *RTPPacket) SetMarker(marker bool) {
	p.Marker = marker
	if len(p.Raw) >= 2 {
		p.Raw[1] &^= 0x80
		if marker {
			p.Raw[1] |= 0x80
		}
	}
}

// FragmentContinues checks the FU end bit, independent of the RTP marker.
func (p RTPPacket) FragmentContinues(isH265 bool) bool {
	b := p.Payload
	if isH265 {
		return len(b) >= 3 && h265.NALUType(b[0]>>1&63) == h265.NALUType_FragmentationUnit && b[2]&0x40 == 0
	}
	return len(b) >= 2 && h264.NALUType(b[0]&31) == h264.NALUTypeFUA && b[1]&0x40 == 0
}

func fromPionRTP(pkt *rtp.Packet) RTPPacket {
	raw, _ := pkt.Marshal()
	return RTPPacket{
		Version:        pkt.Version,
		Marker:         pkt.Marker,
		PayloadType:    pkt.PayloadType,
		SequenceNumber: pkt.SequenceNumber,
		Timestamp:      pkt.Timestamp,
		SSRC:           pkt.SSRC,
		Payload:        pkt.Payload,
		Raw:            raw,
	}
}

func toPionRTP(pkt RTPPacket) *rtp.Packet {
	v := pkt.Version
	if v == 0 {
		v = 2
	}
	return &rtp.Packet{
		Version:        v,
		Marker:         pkt.Marker,
		PayloadType:    pkt.PayloadType,
		SequenceNumber: pkt.SequenceNumber,
		Timestamp:      pkt.Timestamp,
		SSRC:           pkt.SSRC,
		Payload:        pkt.Payload,
	}
}

// MarshalRTP serializes an RTPPacket to RFC 3550 wire bytes using pion/rtp.
func MarshalRTP(pkt RTPPacket) []byte {
	raw, _ := toPionRTP(pkt).Marshal()
	return raw
}

// MediaTrack describes one media track parsed from an RTSP SDP description.
type MediaTrack struct {
	Type          string // "video" or "audio"
	Codec         string // canonical lowercase: "h264", "h265", "aac", "pcma", "pcmu", "opus", "mjpeg", ...
	PayloadType   uint8
	ClockRate     uint32
	Channels      uint16
	ControlURL    string
	FMTP          string
	VPS           []byte
	SPS           []byte
	PPS           []byte
	AudioConfig   []byte
	BandwidthKbps int
	Framerate     float64
}

// SDP holds a parsed RTSP session description along with gortsplib's typed session.
type SDP struct {
	Raw           string
	SessionName   string
	BandwidthKbps int
	Tracks        []MediaTrack
	Desc          *description.Session
}

// VideoTrack returns the first supported H.264 or H.265 video track, or nil.
func (s *SDP) VideoTrack() *MediaTrack {
	if s == nil {
		return nil
	}
	for i := range s.Tracks {
		t := &s.Tracks[i]
		if t.Type == "video" && (t.Codec == "h264" || t.Codec == "h265") {
			return t
		}
	}
	return nil
}

// AnyVideoTrack returns the first video track regardless of codec, or nil.
func (s *SDP) AnyVideoTrack() *MediaTrack {
	if s == nil {
		return nil
	}
	for i := range s.Tracks {
		if s.Tracks[i].Type == "video" {
			return &s.Tracks[i]
		}
	}
	return nil
}

// AudioTrack returns the first AAC audio track, or nil.
func (s *SDP) AudioTrack() *MediaTrack {
	if s == nil {
		return nil
	}
	for i := range s.Tracks {
		t := &s.Tracks[i]
		if t.Type == "audio" && t.Codec == "aac" {
			return t
		}
	}
	return nil
}

// AnyAudioTrack returns the first audio track regardless of codec, or nil.
func (s *SDP) AnyAudioTrack() *MediaTrack {
	if s == nil {
		return nil
	}
	for i := range s.Tracks {
		if s.Tracks[i].Type == "audio" {
			return &s.Tracks[i]
		}
	}
	return nil
}

// ParseSDP parses raw SDP text using pion/sdp and gortsplib/v5 description.Session.
func ParseSDP(raw, baseURL string) (*SDP, error) {
	ssd, err := sdpunmarshaler.Unmarshal([]byte(raw))
	if err != nil {
		return nil, fmt.Errorf("rtsp: parse sdp: %w", err)
	}
	var desc description.Session
	if err := desc.Unmarshal2(ssd); err != nil {
		return nil, fmt.Errorf("rtsp: unmarshal session description: %w", err)
	}
	return buildSDPModel(raw, ssd, &desc, baseURL), nil
}

func buildSDPModel(raw string, ssd *sdp.SessionDescription, desc *description.Session, baseURL string) *SDP {
	out := &SDP{
		Raw:         raw,
		SessionName: desc.Title,
		Desc:        desc,
	}
	if ssd != nil {
		for _, bw := range ssd.Bandwidth {
			if strings.EqualFold(bw.Type, "AS") && bw.Bandwidth > 0 {
				out.BandwidthKbps = int(bw.Bandwidth)
			}
		}
	}

	for i, medi := range desc.Medias {
		if len(medi.Formats) == 0 {
			continue
		}
		var md *sdp.MediaDescription
		if ssd != nil && i < len(ssd.MediaDescriptions) {
			md = ssd.MediaDescriptions[i]
		}
		tr := mediaToTrack(medi, md, baseURL)
		if tr.Type != "" {
			out.Tracks = append(out.Tracks, tr)
		}
	}
	return out
}

func mediaToTrack(medi *description.Media, md *sdp.MediaDescription, baseURL string) MediaTrack {
	tr := MediaTrack{
		Type:       string(medi.Type),
		ControlURL: resolveControlURL(baseURL, medi.Control),
	}
	if md != nil {
		for _, bw := range md.Bandwidth {
			if strings.EqualFold(bw.Type, "AS") && bw.Bandwidth > 0 {
				tr.BandwidthKbps = int(bw.Bandwidth)
			}
		}
		if fr, ok := md.Attribute("framerate"); ok {
			if v, err := strconv.ParseFloat(strings.TrimSpace(fr), 64); err == nil && v > 0 {
				tr.Framerate = v
			}
		}
	}

	f := medi.Formats[0]
	tr.PayloadType = f.PayloadType()
	tr.ClockRate = uint32(f.ClockRate())
	tr.FMTP = formatFMTPString(f.FMTP())
	applyFormatToTrack(&tr, f)
	return tr
}

func formatFMTPString(fmtp map[string]string) string {
	if len(fmtp) == 0 {
		return ""
	}
	parts := make([]string, 0, len(fmtp))
	for k, v := range fmtp {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, ";")
}

func applyFormatToTrack(tr *MediaTrack, f format.Format) {
	switch ft := f.(type) {
	case *format.H264:
		tr.Codec = fmp4.CodecH264
		tr.SPS = bytes.Clone(ft.SPS)
		tr.PPS = bytes.Clone(ft.PPS)
	case *format.H265:
		tr.Codec = fmp4.CodecH265
		tr.VPS = bytes.Clone(ft.VPS)
		tr.SPS = bytes.Clone(ft.SPS)
		tr.PPS = bytes.Clone(ft.PPS)
	case *format.MJPEG:
		tr.Codec = "mjpeg"
	case *format.MPEG4Video:
		tr.Codec = "mpeg4"
	case *format.MPEG4Audio:
		tr.Codec = fmp4.CodecAAC
		if ft.Config != nil {
			tr.ClockRate = uint32(ft.Config.SampleRate)
			tr.Channels = uint16(max(1, channelCountFromASC(*ft.Config)))
			if enc, err := ft.Config.Marshal(); err == nil {
				tr.AudioConfig = enc
			}
		}
	case *format.G711:
		if ft.MULaw {
			tr.Codec = "pcmu"
		} else {
			tr.Codec = "pcma"
		}
		tr.ClockRate = uint32(ft.SampleRate)
		tr.Channels = uint16(max(1, ft.ChannelCount))
	case *format.Opus:
		tr.Codec = "opus"
		tr.Channels = uint16(max(1, ft.ChannelCount))
	default:
		applyGenericFormatToTrack(tr, f)
	}
}

func applyGenericFormatToTrack(tr *MediaTrack, f format.Format) {
	codecName, rest, _ := strings.Cut(f.RTPMap(), "/")
	tr.Codec = fmp4.CanonicalCodec(codecName)
	if _, chStr, ok := strings.Cut(rest, "/"); ok {
		if ch, err := strconv.Atoi(chStr); err == nil && ch > 0 {
			tr.Channels = uint16(ch)
		}
	}
	// Fallback for mpeg4-generic SDP lines missing sizelength (which gortsplib parses as Generic).
	if tr.Codec != fmp4.CodecAAC {
		return
	}
	tr.AudioConfig = extractConfigHexFromFMTP(tr.FMTP)
	if len(tr.AudioConfig) < 2 {
		return
	}
	if sr, ch, ok := ParseAudioSpecificConfig(tr.AudioConfig); ok {
		if tr.ClockRate == 0 {
			tr.ClockRate = sr
		}
		if tr.Channels == 0 {
			tr.Channels = ch
		}
	}
}

func extractConfigHexFromFMTP(fmtp string) []byte {
	for part := range strings.SplitSeq(fmtp, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.EqualFold(strings.TrimSpace(k), "config") {
			if raw, err := hex.DecodeString(strings.TrimSpace(v)); err == nil {
				return raw
			}
		}
	}
	return nil
}

func resolveControlURL(baseURL, control string) string {
	control = strings.TrimSpace(control)
	if control == "" || control == "*" {
		return baseURL
	}
	if strings.HasPrefix(control, "rtsp://") || strings.HasPrefix(control, "rtsps://") {
		return control
	}
	if baseURL == "" {
		return control
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return control
	}
	base.RawQuery = ""
	if strings.HasPrefix(control, "/") {
		base.Path = control
		return base.String()
	}
	if !strings.HasSuffix(base.Path, "/") {
		base.Path += "/"
	}
	base.Path += control
	return base.String()
}

// BuildDescription converts a slice of MediaTracks into a gortsplib description.Session.
func BuildDescription(sessionName string, tracks []MediaTrack) *description.Session {
	medias := make([]*description.Media, 0, len(tracks))
	for i, t := range tracks {
		ctrl := t.ControlURL
		if ctrl == "" {
			ctrl = fmt.Sprintf("trackID=%d", i)
		}
		var forma format.Format
		switch fmp4.CanonicalCodec(t.Codec) {
		case fmp4.CodecH264:
			pt := t.PayloadType
			if pt == 0 {
				pt = 96
			}
			forma = &format.H264{
				PayloadTyp:        pt,
				PacketizationMode: 1,
				SPS:               bytes.Clone(t.SPS),
				PPS:               bytes.Clone(t.PPS),
			}
		case fmp4.CodecH265:
			pt := t.PayloadType
			if pt == 0 {
				pt = 96
			}
			forma = &format.H265{
				PayloadTyp: pt,
				VPS:        bytes.Clone(t.VPS),
				SPS:        bytes.Clone(t.SPS),
				PPS:        bytes.Clone(t.PPS),
			}
		case fmp4.CodecAAC:
			pt := t.PayloadType
			if pt == 0 {
				pt = 97
			}
			var asc mpeg4audio.AudioSpecificConfig
			if len(t.AudioConfig) == 0 || asc.Unmarshal(t.AudioConfig) != nil {
				sr := int(t.ClockRate)
				if sr == 0 {
					sr = 48000
				}
				ch := t.Channels
				if ch == 0 {
					ch = 1
				}
				asc = mpeg4audio.AudioSpecificConfig{
					Type:          mpeg4audio.ObjectTypeAACLC,
					SampleRate:    sr,
					ChannelConfig: uint8(min(ch, 7)),
				}
			}
			forma = &format.MPEG4Audio{
				PayloadTyp:       pt,
				ProfileLevelID:   1,
				Config:           &asc,
				SizeLength:       13,
				IndexLength:      3,
				IndexDeltaLength: 3,
			}
		case "pcma":
			forma = &format.G711{PayloadTyp: 8, MULaw: false, SampleRate: 8000, ChannelCount: 1}
		case "pcmu":
			forma = &format.G711{PayloadTyp: 0, MULaw: true, SampleRate: 8000, ChannelCount: 1}
		default:
			continue
		}
		medias = append(medias, &description.Media{
			Type:    description.MediaType(t.Type),
			Control: ctrl,
			Formats: []format.Format{forma},
		})
	}
	return &description.Session{
		Title:  sessionName,
		Medias: medias,
	}
}

// BuildSDP generates a standard SDP description string via gortsplib/v5 description.Session.
func BuildSDP(sessionName string, tracks []MediaTrack) string {
	raw, err := BuildDescription(sessionName, tracks).Marshal()
	if err != nil {
		return ""
	}
	return string(raw)
}

// AccessUnit is a single assembled H.264 or H.265 video frame in AVCC format.
type AccessUnit struct {
	PTS90k     uint64
	DTS90k     uint64
	PTSOffset  int32
	DataAVCC   []byte
	RelayNALUs [][]byte
	Sanitized  bool
	IsKeyframe bool
	Codec      string // "h264" or "h265"
	VPS        []byte
	SPS        []byte
	PPS        []byte
	Width      int
	Height     int
}

// AACAccessUnit is a single raw AAC audio frame (without ADTS header).
type AACAccessUnit struct {
	PTS         uint64
	Duration    uint32
	Data        []byte
	SampleRate  uint32
	Channels    uint16
	AudioConfig []byte
}

// ParseH264SPS parses coded video dimensions from an H.264 SPS NALU via mediacommon/v2.
func ParseH264SPS(sps []byte) (width, height int, ok bool) {
	var parsed h264.SPS
	if err := parsed.Unmarshal(sps); err != nil {
		return 0, 0, false
	}
	w, h := parsed.Width(), parsed.Height()
	return w, h, w > 0 && h > 0
}

// ParseH264Profile returns the human-readable profile name from an H.264 SPS NALU.
func ParseH264Profile(sps []byte) string {
	if len(sps) < 2 {
		return ""
	}
	switch sps[1] {
	case 66:
		return "Baseline"
	case 77:
		return "Main"
	case 88:
		return "Extended"
	case 100:
		return "High"
	case 110:
		return "High 10"
	case 122:
		return "High 4:2:2"
	case 244:
		return "High 4:4:4"
	default:
		return fmt.Sprintf("Profile %d", sps[1])
	}
}

// ParseH265SPS parses coded video dimensions from an H.265 SPS NALU via mediacommon/v2.
func ParseH265SPS(sps []byte) (width, height int, ok bool) {
	var parsed h265.SPS
	if err := parsed.Unmarshal(sps); err != nil {
		return 0, 0, false
	}
	w, h := parsed.Width(), parsed.Height()
	return w, h, w > 0 && h > 0
}

// ParseH265Profile returns the human-readable profile name from an H.265 SPS NALU.
func ParseH265Profile(sps []byte) string {
	var parsed h265.SPS
	if err := parsed.Unmarshal(sps); err == nil {
		return hevcProfileName(parsed.ProfileTierLevel.GeneralProfileIdc)
	}
	if len(sps) >= 4 {
		return hevcProfileName(sps[3] & 0x1F)
	}
	return ""
}

func hevcProfileName(idc uint8) string {
	switch idc {
	case 1:
		return "Main"
	case 2:
		return "Main 10"
	case 3:
		return "Main Still Picture"
	default:
		if idc == 0 {
			return ""
		}
		return fmt.Sprintf("Profile %d", idc)
	}
}

// BuildAudioSpecificConfig encodes an AAC-LC AudioSpecificConfig via mediacommon/v2.
func BuildAudioSpecificConfig(sampleRate uint32, channels uint16) []byte {
	if sampleRate == 0 {
		sampleRate = 48000
	}
	if channels == 0 {
		channels = 1
	}
	asc := mpeg4audio.AudioSpecificConfig{
		Type:          mpeg4audio.ObjectTypeAACLC,
		SampleRate:    int(sampleRate),
		ChannelConfig: uint8(min(channels, 7)),
	}
	raw, err := asc.Marshal()
	if err != nil {
		return []byte{0x11, 0x90}
	}
	return raw
}

// ParseAudioSpecificConfig decodes sample rate and channel count via mediacommon/v2.
func ParseAudioSpecificConfig(asc []byte) (sampleRate uint32, channels uint16, ok bool) {
	var cfg mpeg4audio.AudioSpecificConfig
	if err := cfg.Unmarshal(asc); err != nil {
		return 0, 0, false
	}
	return uint32(cfg.SampleRate), uint16(max(1, channelCountFromASC(cfg))), true
}

func channelCountFromASC(cfg mpeg4audio.AudioSpecificConfig) int {
	if cfg.ChannelConfig == 7 {
		return 8
	}
	if cfg.ChannelConfig >= 1 && cfg.ChannelConfig <= 6 {
		return int(cfg.ChannelConfig)
	}
	return 1
}

// AssembleVideoAU sanitizes Annex-B start codes (preserving SEI payloads per gortsplib #1156),
// classifies H.264/H.265 NALUs, extracts parameter sets (VPS/SPS/PPS), updates coded dimensions,
// and marshals slice NALUs into AVCC format via mediacommon/v2.
func AssembleVideoAU(
	codec string,
	nalus [][]byte,
	pts90k, dts90k uint64,
	vps, sps, pps *[]byte,
	width, height *int,
) (AccessUnit, [][]byte, bool) {
	isH265 := codec == fmp4.CodecH265
	cleaned, sanitized := sanitizeVideoNALUs(isH265, nalus)
	var (
		filtered   [][]byte
		relayNALUs [][]byte
		isKeyframe bool
		hasVCL     bool
	)

	for _, nalu := range cleaned {
		if len(nalu) == 0 {
			continue
		}
		var keepAVCC, keepRelay, key, vcl bool
		if isH265 {
			keepAVCC, keepRelay, key, vcl = classifyH265NALU(nalu, vps, sps, pps, width, height)
		} else {
			keepAVCC, keepRelay, key, vcl = classifyH264NALU(nalu, sps, pps, width, height)
		}
		if key {
			isKeyframe = true
		}
		if vcl {
			hasVCL = true
		}
		if keepAVCC {
			filtered = append(filtered, nalu)
		}
		if keepRelay {
			relayNALUs = append(relayNALUs, nalu)
		}
	}

	if !hasVCL || len(filtered) == 0 {
		return AccessUnit{}, nil, false
	}
	avcc, err := h264.AVCC(filtered).Marshal()
	if err != nil {
		return AccessUnit{}, nil, false
	}
	return AccessUnit{
		PTS90k:     pts90k,
		DTS90k:     dts90k,
		PTSOffset:  int32(int64(pts90k) - int64(dts90k)),
		DataAVCC:   avcc,
		RelayNALUs: relayNALUs,
		Sanitized:  sanitized,
		IsKeyframe: isKeyframe,
		Codec:      codec,
		VPS:        bytes.Clone(*vps),
		SPS:        bytes.Clone(*sps),
		PPS:        bytes.Clone(*pps),
		Width:      *width,
		Height:     *height,
	}, relayNALUs, true
}

func isSEINALU(isH265 bool, nalu []byte) bool {
	if isH265 {
		if len(nalu) < 2 {
			return false
		}
		nt := h265.NALUType((nalu[0] >> 1) & 0x3F)
		return nt == h265.NALUType_PREFIX_SEI_NUT || nt == h265.NALUType_SUFFIX_SEI_NUT
	}
	if len(nalu) == 0 {
		return false
	}
	return h264.NALUType(nalu[0]&0x1F) == h264.NALUTypeSEI
}

// VideoMetadata describes a complete group with no picture to record.
type VideoMetadata uint8

const (
	// NoVideoMetadata indicates a picture, incomplete group or rejected input.
	NoVideoMetadata VideoMetadata = iota
	// StandaloneMetadata includes parameter sets, delimiters and leading SEI.
	StandaloneMetadata
	// SuppressedSEI follows a non-SEI group at the same timestamp.
	// That group can be either parameter sets or an actual picture.
	SuppressedSEI
)

// gortsplib reports ErrMorePacketsNeeded even at a marker when it suppresses
// a trailing SEI. An unfinished FU at that boundary instead means packet loss.
// Reset only the packet assembler on errors, keeping parameters and timing.
func videoDecodeError(pkt RTPPacket, err, needMore error, isH265 bool) (metadata VideoMetadata, reset bool) {
	if !errors.Is(err, needMore) {
		return NoVideoMetadata, true
	}
	if !pkt.Marker {
		return NoVideoMetadata, false
	}
	if pkt.FragmentContinues(isH265) {
		return NoVideoMetadata, true
	}
	return SuppressedSEI, false
}

// Classify the assembled NALUs so aggregated and fragmented metadata
// have the same behavior as single-NAL packets.
func videoMetadata(nalus [][]byte, isH265 bool) VideoMetadata {
	for _, n := range nalus {
		if len(n) < 2 {
			return NoVideoMetadata
		}
		if isSEINALU(isH265, n) {
			continue
		}
		if isH265 {
			t := h265.NALUType((n[0] >> 1) & 0x3F)
			if t < h265.NALUType_VPS_NUT || t > h265.NALUType_AUD_NUT {
				return NoVideoMetadata
			}
		} else {
			t := h264.NALUType(n[0] & 0x1F)
			if t < h264.NALUTypeSPS || t > h264.NALUTypeAccessUnitDelimiter {
				return NoVideoMetadata
			}
		}
	}
	return StandaloneMetadata
}

func stripLeadingAnnexB(b []byte) ([]byte, bool) {
	stripped := false
	for {
		switch {
		case len(b) >= 4 && b[0] == 0 && b[1] == 0 && b[2] == 0 && b[3] == 1:
			b = b[4:]
			stripped = true
		case len(b) >= 3 && b[0] == 0 && b[1] == 0 && b[2] == 1:
			b = b[3:]
			stripped = true
		default:
			return b, stripped
		}
	}
}

func findAnnexBStartCode(b []byte) (pos, scLen int) {
	offset := 0
	for offset <= len(b)-3 {
		idx := bytes.Index(b[offset:], []byte{0, 0})
		if idx < 0 {
			return -1, 0
		}
		p := offset + idx
		if p+2 >= len(b) {
			return -1, 0
		}
		if b[p+2] == 1 {
			return p, 3
		}
		if p+3 < len(b) && b[p+2] == 0 && b[p+3] == 1 {
			return p, 4
		}
		offset = p + 1
	}
	return -1, 0
}

// sanitizeVideoNALUs strips illegal Annex-B start codes from RTP-delivered NALUs, drops
// empty remnants, and splits inner start codes ONLY when the outer NALU is not SEI
// (preserving binary SEI payloads containing 00 00 01 byte sequences per gortsplib #1156).
func sanitizeVideoNALUs(isH265 bool, nalus [][]byte) ([][]byte, bool) {
	var out [][]byte
	modified := false

	ensureOut := func(upto int) {
		if modified {
			return
		}
		modified = true
		out = make([][]byte, 0, len(nalus))
		out = append(out, nalus[:upto]...)
	}

	for i, raw := range nalus {
		cur, stripped := stripLeadingAnnexB(raw)
		if len(cur) == 0 {
			ensureOut(i)
			continue
		}

		// Preserve SEI payloads intact (only leading start code stripped).
		if isSEINALU(isH265, cur) {
			if stripped {
				ensureOut(i)
			}
			if modified {
				out = append(out, cur)
			}
			continue
		}

		// Check for illegal embedded Annex-B start codes inside a non-SEI NALU.
		firstPos, _ := findAnnexBStartCode(cur[1:])
		if !stripped && firstPos < 0 {
			if modified {
				out = append(out, cur)
			}
			continue
		}

		ensureOut(i)
		for len(cur) > 0 {
			if isSEINALU(isH265, cur) {
				out = append(out, cur)
				break
			}
			pos, sl := findAnnexBStartCode(cur[1:])
			if pos < 0 {
				out = append(out, cur)
				break
			}
			splitAt := pos + 1
			out = append(out, cur[:splitAt])
			cur, _ = stripLeadingAnnexB(cur[splitAt+sl:])
		}
	}

	if !modified {
		return nalus, false
	}
	return out, true
}

// h265OpenGOPGuard drops leading RASL_N/RASL_R (types 8, 9) frames immediately following
// an initial CRA_NUT (type 21) before any non-RASL picture has been decoded.
type h265OpenGOPGuard struct {
	inInitialCRA          bool
	seenNormalPicAfterCRA bool
	seenDecodedPic        bool
}

func (g *h265OpenGOPGuard) allow(nalus [][]byte) bool {
	var hasCRA, hasRASL, hasOtherVCL bool
	for _, n := range nalus {
		if len(n) < 2 {
			continue
		}
		nt := h265.NALUType((n[0] >> 1) & 0x3F)
		switch {
		case nt == h265.NALUType_CRA_NUT:
			hasCRA = true
		case nt == h265.NALUType_RASL_N || nt == h265.NALUType_RASL_R:
			hasRASL = true
		case nt < h265.NALUType_VPS_NUT:
			hasOtherVCL = true
		}
	}
	if hasCRA {
		if !g.seenDecodedPic {
			g.inInitialCRA = true
			g.seenNormalPicAfterCRA = false
		}
		return true
	}
	if hasRASL && !hasOtherVCL {
		return !g.inInitialCRA || g.seenNormalPicAfterCRA
	}
	if hasOtherVCL {
		if g.inInitialCRA {
			g.seenNormalPicAfterCRA = true
			g.inInitialCRA = false
		}
		g.seenDecodedPic = true
	}
	return true
}

func classifyH265NALU(nalu []byte, vps, sps, pps *[]byte, width, height *int) (keepAVCC, keepRelay, isKey, isVCL bool) {
	if len(nalu) < 2 {
		return false, false, false, false
	}
	nType := h265.NALUType((nalu[0] >> 1) & 0x3F)
	switch nType {
	case h265.NALUType_VPS_NUT:
		*vps = bytes.Clone(nalu)
		return false, true, false, false
	case h265.NALUType_SPS_NUT:
		*sps = bytes.Clone(nalu)
		if w, h, ok := ParseH265SPS(nalu); ok {
			*width, *height = w, h
		}
		return false, true, false, false
	case h265.NALUType_PPS_NUT:
		*pps = bytes.Clone(nalu)
		return false, true, false, false
	case h265.NALUType_AUD_NUT:
		return false, false, false, false
	}
	isVCL = nType < h265.NALUType_VPS_NUT
	isKey = nType >= h265.NALUType_BLA_W_LP && nType <= h265.NALUType_CRA_NUT
	return true, true, isKey, isVCL
}

func classifyH264NALU(nalu []byte, sps, pps *[]byte, width, height *int) (keepAVCC, keepRelay, isKey, isVCL bool) {
	nType := h264.NALUType(nalu[0] & 0x1F)
	switch nType {
	case h264.NALUTypeSPS:
		*sps = bytes.Clone(nalu)
		if w, h, ok := ParseH264SPS(nalu); ok {
			*width, *height = w, h
		}
		return false, true, false, false
	case h264.NALUTypePPS:
		*pps = bytes.Clone(nalu)
		return false, true, false, false
	case h264.NALUTypeAccessUnitDelimiter:
		return false, false, false, false
	}
	isVCL = nType >= h264.NALUTypeNonIDR && nType <= h264.NALUTypeIDR
	isKey = nType == h264.NALUTypeIDR
	return true, true, isKey, isVCL
}

const dtsExtractorBaseline int64 = 10 * fmp4.VideoTimescale

type rtpTimestampUnwrapper struct {
	initialized bool
	lastTS      uint32
	extTS       int64
}

func (u *rtpTimestampUnwrapper) unwrap(ts uint32) int64 {
	if !u.initialized {
		u.initialized = true
		u.lastTS = ts
		u.extTS = 0
		return 0
	}
	diff := int32(ts - u.lastTS)
	u.lastTS = ts
	u.extTS += int64(diff)
	return u.extTS
}

func shiftSignedTimestamps(pts, dts int64, shift *int64) (ptsU64, dtsU64 uint64) {
	minVal := min(pts, dts)
	if minVal+*shift < 0 {
		*shift = -minVal
	}
	return uint64(pts + *shift), uint64(dts + *shift)
}

func hasH264NALUType(nalus [][]byte, target h264.NALUType) bool {
	for _, n := range nalus {
		if len(n) > 0 && h264.NALUType(n[0]&0x1F) == target {
			return true
		}
	}
	return false
}

func hasH265NALUType(nalus [][]byte, target h265.NALUType) bool {
	for _, n := range nalus {
		if len(n) >= 2 && h265.NALUType((n[0]>>1)&0x3F) == target {
			return true
		}
	}
	return false
}

// H264Depacketizer reassembles H.264 RTP packets into AVCC AccessUnits with DTS extraction.
type H264Depacketizer struct {
	dec      *rtph264.Decoder
	dtsExt   *h264.DTSExtractor
	tsUnwrap rtpTimestampUnwrapper
	tsShift  int64
	sps      []byte
	pps      []byte
	width    int
	height   int
}

// NewH264Depacketizer creates an H.264 RTP depacketizer backed by gortsplib/v5 and mediacommon/v2.
func NewH264Depacketizer(sps, pps []byte) *H264Depacketizer {
	dec := &rtph264.Decoder{PacketizationMode: 1}
	_ = dec.Init()
	dtsExt := &h264.DTSExtractor{}
	dtsExt.Initialize()
	d := &H264Depacketizer{
		dec:    dec,
		dtsExt: dtsExt,
		sps:    bytes.Clone(sps),
		pps:    bytes.Clone(pps),
	}
	if len(sps) > 0 {
		d.width, d.height, _ = ParseH264SPS(sps)
	}
	return d
}

// Push feeds one RTP packet and returns zero or more assembled AccessUnits.
func (d *H264Depacketizer) Push(pkt RTPPacket) []AccessUnit {
	// A direct reader has no lookahead to confirm an early marker.
	pkt.Marker = pkt.Marker && !pkt.FragmentContinues(false)
	aus, _ := d.PushForRelay(pkt)
	return aus
}

// PushForRelay accepts corrected markers and also reports complete metadata-only groups.
func (d *H264Depacketizer) PushForRelay(pkt RTPPacket) ([]AccessUnit, VideoMetadata) {
	nalus, err := d.dec.Decode(toPionRTP(pkt))
	if err != nil {
		metadata, reset := videoDecodeError(pkt, err, rtph264.ErrMorePacketsNeeded, false)
		if reset {
			d.dec = &rtph264.Decoder{PacketizationMode: 1}
			_ = d.dec.Init()
		}
		return nil, metadata
	}
	cleaned, sanitized := sanitizeVideoNALUs(false, nalus)
	if len(cleaned) == 0 {
		return nil, NoVideoMetadata
	}
	if metadata := videoMetadata(cleaned, false); metadata != NoVideoMetadata {
		for _, nalu := range cleaned {
			classifyH264NALU(nalu, &d.sps, &d.pps, &d.width, &d.height)
		}
		return nil, metadata
	}
	ptsSigned := d.tsUnwrap.unwrap(pkt.Timestamp)
	dtsSigned := ptsSigned
	if d.dtsExt != nil {
		// Feed out-of-band SDP SPS only when absent in-band so mid-stream SPS updates are not shadowed.
		extAU := cleaned
		if len(d.sps) > 0 && !hasH264NALUType(cleaned, h264.NALUTypeSPS) {
			extAU = append([][]byte{d.sps}, cleaned...)
		}
		if extracted, extErr := d.dtsExt.Extract(extAU, ptsSigned+dtsExtractorBaseline); extErr == nil {
			dtsSigned = extracted - dtsExtractorBaseline
		}
	}
	pts, dts := shiftSignedTimestamps(ptsSigned, dtsSigned, &d.tsShift)
	var unusedVPS []byte
	au, _, ok := AssembleVideoAU(fmp4.CodecH264, cleaned, pts, dts, &unusedVPS, &d.sps, &d.pps, &d.width, &d.height)
	if !ok {
		return nil, NoVideoMetadata
	}
	au.Sanitized = au.Sanitized || sanitized
	return []AccessUnit{au}, NoVideoMetadata
}

// H265Depacketizer reassembles H.265 RTP packets into AVCC AccessUnits with DTS extraction.
type H265Depacketizer struct {
	dec      *rtph265.Decoder
	dtsExt   *h265.DTSExtractor
	openGOP  h265OpenGOPGuard
	tsUnwrap rtpTimestampUnwrapper
	tsShift  int64
	vps      []byte
	sps      []byte
	pps      []byte
	width    int
	height   int
}

// NewH265Depacketizer creates an H.265 RTP depacketizer backed by gortsplib/v5 and mediacommon/v2.
func NewH265Depacketizer(vps, sps, pps []byte) *H265Depacketizer {
	dec := &rtph265.Decoder{}
	_ = dec.Init()
	dtsExt := &h265.DTSExtractor{}
	dtsExt.Initialize()
	d := &H265Depacketizer{
		dec:    dec,
		dtsExt: dtsExt,
		vps:    bytes.Clone(vps),
		sps:    bytes.Clone(sps),
		pps:    bytes.Clone(pps),
	}
	if len(sps) > 0 {
		d.width, d.height, _ = ParseH265SPS(sps)
	}
	return d
}

// VPS returns the latest observed H.265 VPS NALU.
func (d *H265Depacketizer) VPS() []byte { return bytes.Clone(d.vps) }

// SPS returns the latest observed H.265 SPS NALU.
func (d *H265Depacketizer) SPS() []byte { return bytes.Clone(d.sps) }

// PPS returns the latest observed H.265 PPS NALU.
func (d *H265Depacketizer) PPS() []byte { return bytes.Clone(d.pps) }

// Push feeds one RTP packet and returns zero or more assembled AccessUnits.
func (d *H265Depacketizer) Push(pkt RTPPacket) []AccessUnit {
	// A direct reader has no lookahead to confirm an early marker.
	pkt.Marker = pkt.Marker && !pkt.FragmentContinues(true)
	aus, _ := d.PushForRelay(pkt)
	return aus
}

// PushForRelay accepts corrected markers and also reports complete metadata-only groups.
func (d *H265Depacketizer) PushForRelay(pkt RTPPacket) ([]AccessUnit, VideoMetadata) {
	nalus, err := d.dec.Decode(toPionRTP(pkt))
	if err != nil {
		metadata, reset := videoDecodeError(pkt, err, rtph265.ErrMorePacketsNeeded, true)
		if reset {
			d.dec = &rtph265.Decoder{}
			_ = d.dec.Init()
		}
		return nil, metadata
	}
	cleaned, sanitized := sanitizeVideoNALUs(true, nalus)
	if len(cleaned) == 0 {
		return nil, NoVideoMetadata
	}
	metadata := videoMetadata(cleaned, true)
	if metadata != NoVideoMetadata || !d.openGOP.allow(cleaned) {
		// Preserve parameter updates even on skipped leading RASL pictures.
		for _, nalu := range cleaned {
			classifyH265NALU(nalu, &d.vps, &d.sps, &d.pps, &d.width, &d.height)
		}
		return nil, metadata
	}
	ptsSigned := d.tsUnwrap.unwrap(pkt.Timestamp)
	dtsSigned := ptsSigned
	if d.dtsExt != nil {
		// Feed out-of-band SDP VPS/SPS/PPS when absent in-band so h265.DTSExtractor initializes cleanly.
		extAU := prependMissingH265Params(cleaned, d.vps, d.sps, d.pps)
		if extracted, extErr := d.dtsExt.Extract(extAU, ptsSigned+dtsExtractorBaseline); extErr == nil {
			dtsSigned = extracted - dtsExtractorBaseline
		}
	}
	pts, dts := shiftSignedTimestamps(ptsSigned, dtsSigned, &d.tsShift)
	au, _, ok := AssembleVideoAU(fmp4.CodecH265, cleaned, pts, dts, &d.vps, &d.sps, &d.pps, &d.width, &d.height)
	if !ok {
		return nil, NoVideoMetadata
	}
	au.Sanitized = au.Sanitized || sanitized
	return []AccessUnit{au}, NoVideoMetadata
}

func prependMissingH265Params(nalus [][]byte, vps, sps, pps []byte) [][]byte {
	var prefix [][]byte
	if len(vps) > 0 && !hasH265NALUType(nalus, h265.NALUType_VPS_NUT) {
		prefix = append(prefix, vps)
	}
	if len(sps) > 0 && !hasH265NALUType(nalus, h265.NALUType_SPS_NUT) {
		prefix = append(prefix, sps)
	}
	if len(pps) > 0 && !hasH265NALUType(nalus, h265.NALUType_PPS_NUT) {
		prefix = append(prefix, pps)
	}
	if len(prefix) == 0 {
		return nalus
	}
	return append(prefix, nalus...)
}

// AACDepacketizer decodes RFC 3640 MPEG4-GENERIC AAC RTP packets via gortsplib/v5.
type AACDepacketizer struct {
	dec         *rtpmpeg4audio.Decoder
	tsUnwrap    rtpTimestampUnwrapper
	tsShift     int64
	sampleRate  uint32
	channels    uint16
	audioConfig []byte
}

type aacFMTPParams struct {
	sizeLen     int
	idxLen      int
	idxDeltaLen int
	config      []byte
}

func parseAACFMTP(fmtp string) aacFMTPParams {
	p := aacFMTPParams{sizeLen: 13, idxLen: 3, idxDeltaLen: 3}
	for part := range strings.SplitSeq(fmtp, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "sizelength":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				p.sizeLen = n
			}
		case "indexlength":
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				p.idxLen = n
			}
		case "indexdeltalength":
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				p.idxDeltaLen = n
			}
		case "config":
			if raw, err := hex.DecodeString(v); err == nil {
				p.config = raw
			}
		}
	}
	return p
}

// NewAACDepacketizer creates an RFC 3640 AAC RTP depacketizer.
func NewAACDepacketizer(clockRate uint32, channels uint16, audioConfig []byte, fmtp string) *AACDepacketizer {
	params := parseAACFMTP(fmtp)
	if len(audioConfig) == 0 {
		audioConfig = params.config
	}

	if len(audioConfig) >= 2 {
		if sr, ch, ok := ParseAudioSpecificConfig(audioConfig); ok {
			if clockRate == 0 {
				clockRate = sr
			}
			if channels == 0 {
				channels = ch
			}
		}
	}
	if clockRate == 0 {
		clockRate = 48000
	}
	if channels == 0 {
		channels = 1
	}
	if len(audioConfig) == 0 {
		audioConfig = BuildAudioSpecificConfig(clockRate, channels)
	}

	dec := &rtpmpeg4audio.Decoder{
		SizeLength:       params.sizeLen,
		IndexLength:      params.idxLen,
		IndexDeltaLength: params.idxDeltaLen,
	}
	_ = dec.Init()
	return &AACDepacketizer{
		dec:         dec,
		sampleRate:  clockRate,
		channels:    channels,
		audioConfig: bytes.Clone(audioConfig),
	}
}

// SampleRate returns the resolved AAC sample rate in Hz.
func (d *AACDepacketizer) SampleRate() uint32 { return d.sampleRate }

// Channels returns the resolved AAC channel count.
func (d *AACDepacketizer) Channels() uint16 { return d.channels }

// AudioConfig returns a copy of the MPEG-4 AudioSpecificConfig bytes.
func (d *AACDepacketizer) AudioConfig() []byte { return bytes.Clone(d.audioConfig) }

// Push decodes one RFC 3640 AAC RTP packet into raw AAC AccessUnits.
func (d *AACDepacketizer) Push(pkt RTPPacket) []AACAccessUnit {
	aus, err := d.dec.Decode(toPionRTP(pkt))
	if err != nil || len(aus) == 0 {
		return nil
	}
	ptsSigned := d.tsUnwrap.unwrap(pkt.Timestamp)
	basePTS, _ := shiftSignedTimestamps(ptsSigned, ptsSigned, &d.tsShift)
	out := make([]AACAccessUnit, 0, len(aus))
	for i, raw := range aus {
		out = append(out, AACAccessUnit{
			PTS:         basePTS + uint64(i)*mpeg4audio.SamplesPerAccessUnit,
			Duration:    mpeg4audio.SamplesPerAccessUnit,
			Data:        bytes.Clone(raw),
			SampleRate:  d.sampleRate,
			Channels:    d.channels,
			AudioConfig: bytes.Clone(d.audioConfig),
		})
	}
	return out
}

// H264Packetizer encodes H.264 NALUs into RFC 6184 RTP packets via gortsplib/v5.
type H264Packetizer struct {
	enc *rtph264.Encoder
}

// NewH264Packetizer creates an H.264 RTP packetizer.
func NewH264Packetizer(payloadType uint8, ssrc uint32, maxPayload int) *H264Packetizer {
	seq := uint16(1)
	enc := &rtph264.Encoder{
		PayloadType:           payloadType,
		SSRC:                  &ssrc,
		InitialSequenceNumber: &seq,
		PayloadMaxSize:        maxPayload,
		PacketizationMode:     1,
	}
	_ = enc.Init()
	return &H264Packetizer{enc: enc}
}

// Packetize encodes one access unit's NALUs into RTP packets stamped with pts90k.
func (p *H264Packetizer) Packetize(nalus [][]byte, pts90k uint64) []RTPPacket {
	if len(nalus) == 0 {
		return nil
	}
	pkts, err := p.enc.Encode(nalus)
	if err != nil {
		return nil
	}
	out := make([]RTPPacket, len(pkts))
	for i, pkt := range pkts {
		pkt.Timestamp = uint32(pts90k)
		out[i] = fromPionRTP(pkt)
	}
	return out
}

// H265Packetizer encodes H.265 NALUs into RFC 7798 RTP packets via gortsplib/v5.
type H265Packetizer struct {
	enc *rtph265.Encoder
}

// NewH265Packetizer creates an H.265 RTP packetizer.
func NewH265Packetizer(payloadType uint8, ssrc uint32, maxPayload int) *H265Packetizer {
	seq := uint16(1)
	enc := &rtph265.Encoder{
		PayloadType:           payloadType,
		SSRC:                  &ssrc,
		InitialSequenceNumber: &seq,
		PayloadMaxSize:        maxPayload,
	}
	_ = enc.Init()
	return &H265Packetizer{enc: enc}
}

// Packetize encodes one access unit's NALUs into RTP packets stamped with pts90k.
func (p *H265Packetizer) Packetize(nalus [][]byte, pts90k uint64) []RTPPacket {
	if len(nalus) == 0 {
		return nil
	}
	pkts, err := p.enc.Encode(nalus)
	if err != nil {
		return nil
	}
	out := make([]RTPPacket, len(pkts))
	for i, pkt := range pkts {
		pkt.Timestamp = uint32(pts90k)
		out[i] = fromPionRTP(pkt)
	}
	return out
}

// AACPacketizer encodes raw AAC frames into RFC 3640 RTP packets via gortsplib/v5.
type AACPacketizer struct {
	enc *rtpmpeg4audio.Encoder
}

// NewAACPacketizer creates an RFC 3640 AAC RTP packetizer.
func NewAACPacketizer(payloadType uint8, ssrc uint32) *AACPacketizer {
	seq := uint16(1)
	enc := &rtpmpeg4audio.Encoder{
		PayloadType:           payloadType,
		SSRC:                  &ssrc,
		InitialSequenceNumber: &seq,
		SizeLength:            13,
		IndexLength:           3,
		IndexDeltaLength:      3,
	}
	_ = enc.Init()
	return &AACPacketizer{enc: enc}
}

// Packetize encodes a single raw AAC frame into an RFC 3640 RTP packet stamped with pts.
func (p *AACPacketizer) Packetize(rawAAC []byte, pts uint64) RTPPacket {
	pkts, err := p.enc.Encode([][]byte{rawAAC})
	if err != nil || len(pkts) == 0 {
		return RTPPacket{}
	}
	pkts[0].Timestamp = uint32(pts)
	return fromPionRTP(pkts[0])
}
