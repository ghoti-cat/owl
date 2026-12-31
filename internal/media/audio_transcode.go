package media

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strconv"
	"sync"
	"syscall"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/g711"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"

	"github.com/ghoti-cat/owl/internal/media/rtsp"
	"github.com/ghoti-cat/owl/internal/procutil"
)

const (
	aacTranscodeSampleRate = 16000
	aacTranscodeChannels   = 1
	pcmQueueCapacity       = 64
	adtsHeaderSize         = 7
	adtsCRCSize            = 2
)

// decodeG711ToPCM16BE decodes 8-bit G.711 A-law (PCMA) or mu-law (PCMU) bytes
// into big-endian signed 16-bit LPCM (s16be) matching mediacommon/v2/pkg/codecs/g711.
func decodeG711ToPCM16BE(payload []byte, mulaw bool) []byte {
	if len(payload) == 0 {
		return nil
	}
	if mulaw {
		var dec g711.Mulaw
		dec.Unmarshal(payload)
		return dec
	}
	var dec g711.Alaw
	dec.Unmarshal(payload)
	return dec
}

func buildAudioOnlyFFmpegArgs(inRate uint32, inCh uint16) []string {
	if inRate == 0 {
		inRate = 8000
	}
	if inCh == 0 {
		inCh = 1
	}
	return []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
		// Keep the probe packet. Some FFmpeg versions discard its PCM samples with +nobuffer.
		"-probesize", "32", "-analyzeduration", "0",
		"-f", "s16be",
		"-ar", strconv.FormatUint(uint64(inRate), 10),
		"-ac", strconv.FormatUint(uint64(inCh), 10),
		"-i", "pipe:0",
		"-c:a", "aac",
		"-ar", strconv.Itoa(aacTranscodeSampleRate),
		"-ac", strconv.Itoa(aacTranscodeChannels),
		"-b:a", "64k",
		"-flush_packets", "1",
		"-f", "adts", "pipe:1",
	}
}

// readADTSStream reads a continuous stream of ADTS-framed AAC packets (7-byte or 9-byte CRC
// headers) from r and invokes onFrame with each raw AAC access unit and its AudioSpecificConfig.
func readADTSStream(r io.Reader, onFrame func(rtsp.AACAccessUnit)) error {
	br := bufio.NewReaderSize(r, 8192)
	var (
		hdr [adtsHeaderSize]byte
		pts uint64
	)

	for {
		if err := syncADTSHeader(br, &hdr); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}

		headerLen := adtsHeaderSize
		if hdr[1]&0x01 == 0 {
			headerLen = adtsHeaderSize + adtsCRCSize
		}
		frameLen := int(hdr[3]&0x03)<<11 | int(hdr[4])<<3 | int(hdr[5]>>5)
		if frameLen <= headerLen || frameLen > mpeg4audio.MaxAccessUnitSize+adtsHeaderSize+adtsCRCSize {
			continue
		}

		frameBuf := make([]byte, frameLen)
		copy(frameBuf[:adtsHeaderSize], hdr[:])
		if _, err := io.ReadFull(br, frameBuf[adtsHeaderSize:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}

		var pkts mpeg4audio.ADTSPackets
		if err := pkts.Unmarshal(frameBuf); err != nil {
			continue
		}
		for _, pkt := range pkts {
			emitADTSPacket(pkt, &pts, onFrame)
		}
	}
}

func emitADTSPacket(pkt *mpeg4audio.ADTSPacket, pts *uint64, onFrame func(rtsp.AACAccessUnit)) {
	if len(pkt.AU) == 0 {
		return
	}
	sr := uint32(pkt.SampleRate)
	if sr == 0 {
		sr = aacTranscodeSampleRate
	}
	ch := uint16(pkt.ChannelConfig)
	if pkt.ChannelConfig == 7 {
		ch = 8
	}
	if ch == 0 {
		ch = 1
	}
	ascCfg := mpeg4audio.AudioSpecificConfig{
		Type:          pkt.Type,
		SampleRate:    int(sr),
		ChannelConfig: pkt.ChannelConfig,
	}
	asc, err := ascCfg.Marshal()
	if err != nil || len(asc) == 0 {
		asc = rtsp.BuildAudioSpecificConfig(sr, ch)
	}
	if onFrame != nil {
		onFrame(rtsp.AACAccessUnit{
			PTS:         *pts,
			Duration:    mpeg4audio.SamplesPerAccessUnit,
			Data:        bytes.Clone(pkt.AU),
			SampleRate:  sr,
			Channels:    ch,
			AudioConfig: bytes.Clone(asc),
		})
	}
	*pts += mpeg4audio.SamplesPerAccessUnit
}

func syncADTSHeader(br *bufio.Reader, hdr *[adtsHeaderSize]byte) error {
	for {
		b0, err := br.ReadByte()
		if err != nil {
			return err
		}
		if b0 != 0xFF {
			continue
		}
		for {
			b1, err := br.ReadByte()
			if err != nil {
				return err
			}
			if b1&0xF0 == 0xF0 {
				hdr[0] = 0xFF
				hdr[1] = b1
				_, err = io.ReadFull(br, hdr[2:])
				return err
			}
			if b1 != 0xFF {
				break
			}
		}
	}
}

// pcmAACTranscoder pipes pure-Go decoded G.711 LPCM (s16be) through a lightweight
// audio-only FFmpeg subprocess to emit ADTS-framed AAC access units while keeping
// video completely on the pure-Go gortsplib RTP fast path.
type pcmAACTranscoder struct {
	cancel context.CancelFunc
	pcmCh  chan []byte
	stopCh chan struct{}
	doneCh chan struct{}

	closeOnce sync.Once
	wg        sync.WaitGroup
}

func startPCMAACTranscoder(
	parentCtx context.Context,
	ffmpegPath string,
	inRate uint32,
	inCh uint16,
	onAAC func(rtsp.AACAccessUnit),
	logger *slog.Logger,
) (*pcmAACTranscoder, error) {
	if ffmpegPath == "" {
		return nil, errors.New("media: ffmpeg binary not available for audio transcoding")
	}
	if logger == nil {
		logger = slog.Default()
	}

	subCtx, cancel := context.WithCancel(parentCtx)
	args := buildAudioOnlyFFmpegArgs(inRate, inCh)
	cmd := exec.CommandContext(subCtx, ffmpegPath, args...)
	cmd.WaitDelay = ffmpegWaitDelay
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Signal(syscall.SIGTERM)
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("media: audio ffmpeg stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		cancel()
		return nil, fmt.Errorf("media: audio ffmpeg stdout pipe: %w", err)
	}
	stderr := procutil.NewTailBuffer(procutil.DefaultTailLimit)
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		cancel()
		return nil, fmt.Errorf("media: start audio ffmpeg: %w", err)
	}

	tx := &pcmAACTranscoder{
		cancel: cancel,
		pcmCh:  make(chan []byte, pcmQueueCapacity),
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}

	tx.wg.Go(func() {
		defer func() { _ = stdin.Close() }()
		for {
			select {
			case <-tx.stopCh:
				return
			case <-tx.doneCh:
				return
			case <-subCtx.Done():
				return
			case pcm := <-tx.pcmCh:
				if len(pcm) == 0 {
					continue
				}
				if _, err := stdin.Write(pcm); err != nil {
					return
				}
			}
		}
	})

	tx.wg.Go(func() {
		defer close(tx.doneCh)
		readErr := readADTSStream(stdout, onAAC)
		_ = stdout.Close()
		waitErr := cmd.Wait()
		if subCtx.Err() == nil && (readErr != nil || waitErr != nil) {
			logger.Debug("audio-only ffmpeg transcoder exited",
				"read_err", readErr, "wait_err", waitErr, "stderr", stderr.String())
		}
	})

	return tx, nil
}

// PushG711 decodes one G.711 RTP payload into s16be LPCM and enqueues it for
// audio-only AAC encoding without ever blocking the caller's RTP receive loop.
func (t *pcmAACTranscoder) PushG711(payload []byte, mulaw bool) {
	if t == nil || len(payload) == 0 {
		return
	}
	select {
	case <-t.stopCh:
		return
	case <-t.doneCh:
		return
	default:
	}

	pcm := decodeG711ToPCM16BE(payload, mulaw)
	if len(pcm) == 0 {
		return
	}
	select {
	case t.pcmCh <- pcm:
	case <-t.stopCh:
	case <-t.doneCh:
	default:
		// Drop excess audio chunk rather than stalling the video RTP receive loop.
	}
}

// Close closes FFmpeg stdin, terminates the subprocess cleanly, and waits for all
// reader/writer goroutines to exit so no callbacks fire after Close returns.
func (t *pcmAACTranscoder) Close() {
	if t == nil {
		return
	}
	t.closeOnce.Do(func() {
		close(t.stopCh)
		t.cancel()
	})
	t.wg.Wait()
}
