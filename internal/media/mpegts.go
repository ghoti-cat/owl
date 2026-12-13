package media

import (
	"bytes"
	"errors"
	"io"
	"sync"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts"
	tscodecs "github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts/codecs"

	"github.com/ghoti-cat/owl/internal/media/fmp4"
	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

// mpegTSDemuxer parses an MPEG-TS stream (from FFmpeg stdout pipe) using
// bluenviron/mediacommon/v2/pkg/formats/mpegts into AVCC H.264/H.265 AccessUnits
// and raw AAC Audio AccessUnits.
type mpegTSDemuxer struct {
	onPMT   func(hasAudio bool)
	onVideo func(au rtsp.AccessUnit, rawNALUs [][]byte)
	onAudio func(au rtsp.AACAccessUnit)

	// One shared 90 kHz TimeDecoder guarded by timeMu keeps Video PTS, Video DTS,
	// and Audio PTS anchored to the exact same 33-bit unwrap epoch.
	timeMu  sync.Mutex
	timeDec mpegts.TimeDecoder

	vps    []byte
	sps    []byte
	pps    []byte
	width  int
	height int
}

func (d *mpegTSDemuxer) decodeTime(ts int64) uint64 {
	d.timeMu.Lock()
	unwrapped := d.timeDec.Decode(ts)
	d.timeMu.Unlock()
	return uint64(max(0, unwrapped))
}

func newMPEGTSDemuxer(
	onPMT func(hasAudio bool),
	onVideo func(au rtsp.AccessUnit, rawNALUs [][]byte),
	onAudio func(au rtsp.AACAccessUnit),
) *mpegTSDemuxer {
	return &mpegTSDemuxer{
		onPMT:   onPMT,
		onVideo: onVideo,
		onAudio: onAudio,
	}
}

func (d *mpegTSDemuxer) Demux(r io.Reader) error {
	d.timeMu.Lock()
	d.timeDec = mpegts.TimeDecoder{}
	d.timeDec.Initialize()
	d.timeMu.Unlock()

	reader := &mpegts.Reader{R: r}
	if err := reader.Initialize(); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		return err
	}
	reader.OnDecodeError(func(error) {})

	videoTrack, videoCodec, audioTrack, audioCodec := selectMPEGTSTracks(reader.Tracks())
	if d.onPMT != nil {
		d.onPMT(audioTrack != nil)
	}
	d.bindVideoTrack(reader, videoTrack, videoCodec)
	d.bindAudioTrack(reader, audioTrack, audioCodec)

	for {
		if err := reader.Read(); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}
	}
}

func selectMPEGTSTracks(tracks []*mpegts.Track) (
	videoTrack *mpegts.Track, videoCodec string, audioTrack *mpegts.Track, audioCodec *tscodecs.MPEG4Audio,
) {
	for _, tr := range tracks {
		switch c := tr.Codec.(type) {
		case *tscodecs.H264:
			if videoTrack == nil {
				videoTrack, videoCodec = tr, fmp4.CodecH264
			}
		case *tscodecs.H265:
			if videoTrack == nil {
				videoTrack, videoCodec = tr, fmp4.CodecH265
			}
		case *tscodecs.MPEG4Audio:
			if audioTrack == nil {
				audioTrack, audioCodec = tr, c
			}
		}
	}
	return videoTrack, videoCodec, audioTrack, audioCodec
}

func (d *mpegTSDemuxer) bindVideoTrack(reader *mpegts.Reader, track *mpegts.Track, codec string) {
	if track == nil || d.onVideo == nil {
		return
	}

	cb := func(pts int64, dts int64, nalus [][]byte) error {
		if len(nalus) == 0 {
			return nil
		}
		unwrappedPTS := d.decodeTime(pts)
		unwrappedDTS := d.decodeTime(dts)
		au, relayNALUs, ok := rtsp.AssembleVideoAU(
			codec, nalus, unwrappedPTS, unwrappedDTS,
			&d.vps, &d.sps, &d.pps, &d.width, &d.height,
		)
		if ok {
			d.onVideo(au, relayNALUs)
		}
		return nil
	}
	if codec == fmp4.CodecH265 {
		reader.OnDataH265(track, cb)
	} else {
		reader.OnDataH264(track, cb)
	}
}

func (d *mpegTSDemuxer) bindAudioTrack(reader *mpegts.Reader, track *mpegts.Track, codec *tscodecs.MPEG4Audio) {
	if track == nil || codec == nil || d.onAudio == nil {
		return
	}

	sampleRate := uint32(codec.SampleRate)
	if sampleRate == 0 {
		sampleRate = 48000
	}
	channels := uint16(codec.ChannelConfig)
	if channels == 7 {
		channels = 8
	}
	if channels == 0 {
		channels = 1
	}
	asc, err := codec.Marshal()
	if err != nil || len(asc) == 0 {
		asc = rtsp.BuildAudioSpecificConfig(sampleRate, channels)
	}

	reader.OnDataMPEG4Audio(track, func(pts int64, aus [][]byte) error {
		basePTS90k := d.decodeTime(pts)
		baseAudioPTS := basePTS90k * uint64(sampleRate) / 90000
		for i, raw := range aus {
			if len(raw) == 0 {
				continue
			}
			d.onAudio(rtsp.AACAccessUnit{
				PTS:         baseAudioPTS + uint64(i)*mpeg4audio.SamplesPerAccessUnit,
				Duration:    mpeg4audio.SamplesPerAccessUnit,
				Data:        bytes.Clone(raw),
				SampleRate:  sampleRate,
				Channels:    channels,
				AudioConfig: bytes.Clone(asc),
			})
		}
		return nil
	})
}
