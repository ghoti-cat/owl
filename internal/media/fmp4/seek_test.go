package fmp4

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"os"
	"testing"
)

type countedReads struct {
	io.ReaderAt
	calls   int
	bytes   int
	offsets []int64
}

func (r *countedReads) ReadAt(b []byte, offset int64) (int, error) {
	r.calls++
	r.bytes += len(b)
	r.offsets = append(r.offsets, offset)
	return r.ReaderAt.ReadAt(b, offset)
}

type eofAtEndReader struct {
	data []byte
}

func (r eofAtEndReader) ReadAt(b []byte, offset int64) (int, error) {
	if offset < 0 || offset > int64(len(r.data)) {
		return 0, io.EOF
	}
	n := copy(b, r.data[offset:])
	if offset+int64(n) == int64(len(r.data)) {
		return n, io.EOF
	}
	return n, nil
}

func TestSeekRecordingSyncAndPreroll(t *testing.T) {
	for _, tc := range []struct {
		name      string
		video     TrackConfig
		audio     bool
		mime      string
		want      int
		wantEndAt int
	}{
		{"AVC", TrackConfig{Codec: CodecH264, SPS: testH264SPS, PPS: testH264PPS}, false, "avc1.42C01E", 4, 6},
		{"HEVC with AAC", TrackConfig{Codec: CodecH265, VPS: testH265VPS, SPS: testH265SPS, PPS: testH265PPS}, true, "hvc1.1.6.L120.90, mp4a.40.2", 2, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tracks := []TrackConfig{tc.video}
			if tc.audio {
				tracks = append(tracks, TrackConfig{Codec: CodecAAC})
			}
			init, err := BuildInitSegment(tracks)
			if err != nil {
				t.Fatal(err)
			}
			data := bytes.Clone(init)
			var offsets []int64
			for i := range 8 {
				if tc.audio {
					frag, err := BuildAudioFragment(uint32(i*2+1), 2, uint64(i)*48000, []AudioSample{{Duration: 48000, Data: []byte{1}}})
					if err != nil {
						t.Fatal(err)
					}
					data = append(data, frag...)
				}
				offsets = append(offsets, int64(len(data)))
				frag, err := BuildVideoFragment(uint32(i*2+2), 1, uint64(i)*VideoTimescale, []VideoSample{
					{IsKeyframe: i%2 == 0, Duration90k: 45000, DataAVCC: []byte("fake moof in sample")},
					{PTSOffset: 30, Duration90k: 45000, DataAVCC: []byte{1, 2}},
				})
				if err != nil {
					t.Fatal(err)
				}
				data = append(data, frag...)
			}
			for _, tcSeek := range []struct {
				at      int64
				want    int64
				wantEnd int64
			}{
				{0, int64(len(init)), offsets[2]},
				{5999, offsets[tc.want], offsets[tc.wantEndAt]},
			} {
				// Also validate io.ReaderAt returning (len(b), io.EOF) at exact EOF.
				r := &countedReads{ReaderAt: eofAtEndReader{data: data}}
				res, ok := SeekRecording(t.Context(), r, int64(len(data)), 8000, tcSeek.at)
				if !ok || !bytes.Equal(res.Init.Data, init) || res.Init.MimeCodec != tc.mime ||
					res.Offset != tcSeek.want || res.EndOffset != tcSeek.wantEnd || r.calls != 1 {
					t.Fatalf("at %d: got ok=%v res=%+v (want offset=%d end=%d), reads=%d",
						tcSeek.at, ok, res, tcSeek.want, tcSeek.wantEnd, r.calls)
				}
			}
		})
	}
}

// Model a 15-minute, variable-rate file without allocating the media payload.
func TestSeekRecordingLateVBR(t *testing.T) {
	t.Run("increasing bitrate", func(t *testing.T) {
		checkVBRSeeks(t, 2, false, func(sec int) uint32 { return uint32(256+128*(sec/225)+32*(sec%3)) << 10 })
	})
	t.Run("alternating still and motion", func(t *testing.T) {
		checkVBRSeeks(t, 2, false, func(sec int) uint32 { return uint32(2+103*((sec/30)%2)) << 10 })
	})
	t.Run("long 6s GOP", func(t *testing.T) {
		checkVBRSeeks(t, 6, false, func(sec int) uint32 { return uint32(128+32*(sec%5)) << 10 })
	})
	t.Run("long 6s GOP with audio", func(t *testing.T) {
		checkVBRSeeks(t, 6, true, func(sec int) uint32 { return uint32(128+32*(sec%5)) << 10 })
	})
}

func writeSparseRecording(t *testing.T, gopSec int, audio bool, payloadBytes func(int) uint32) (*os.File, int64, map[int64]int) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "*.mp4")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	tracks := []TrackConfig{{Codec: CodecH264, SPS: testH264SPS, PPS: testH264PPS}}
	if audio {
		tracks = append(tracks, TrackConfig{Codec: CodecAAC})
	}
	init, err := BuildInitSegment(tracks)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(init); err != nil {
		t.Fatal(err)
	}
	size := int64(len(init))
	offsets := make(map[int64]int)
	for sec := range 900 {
		if audio {
			afrag, err := BuildAudioFragment(uint32(sec*2+1), 2, uint64(sec)*48000, []AudioSample{{Duration: 48000, Data: []byte{1, 2, 3, 4}}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt(afrag, size); err != nil {
				t.Fatal(err)
			}
			size += int64(len(afrag))
		}
		frag, err := BuildVideoFragment(uint32(sec*2+2), 1, uint64(sec)*VideoTimescale, []VideoSample{
			{IsKeyframe: sec%gopSec == 0, Duration90k: VideoTimescale, DataAVCC: []byte{1}},
		})
		if err != nil {
			t.Fatal(err)
		}
		// Increase both the sample and mdat sizes, leaving a sparse payload.
		payload := payloadBytes(sec)
		moof, _ := FindBox(frag, "moof")
		traf, _ := FindBox(moof, "traf")
		trun, _ := FindBox(traf, "trun")
		binary.BigEndian.PutUint32(trun[16:], payload)
		binary.BigEndian.PutUint32(frag[len(frag)-9:], payload+8)
		if _, err := f.WriteAt(frag, size); err != nil {
			t.Fatal(err)
		}
		offsets[size] = sec
		size += int64(len(frag)-1) + int64(payload)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	return f, size, offsets
}

func checkVBRSeeks(t *testing.T, gopSec int, audio bool, payloadBytes func(int) uint32) {
	f, size, offsets := writeSparseRecording(t, gopSec, audio, payloadBytes)
	var cachedInit RecordingInit
	for _, sec := range []int{0, 33, 70, 325, 450, 537, 630, 685, 785, 865, 899} {
		r := &countedReads{ReaderAt: f}
		res, ok := SeekRecording(t.Context(), r, size, 900000, int64(sec)*1000+500)
		got, found := offsets[res.Offset]
		if audio && sec < gopSec && res.Offset == int64(len(res.Init.Data)) {
			got, found = 0, true
		}
		t.Logf("at %ds: found %ds, %d reads (%d bytes), end=%d", sec, got, r.calls, r.bytes, res.EndOffset)
		maxBack := gopSec
		if audio {
			maxBack = 2 * gopSec
		}
		if !ok || !found || got%gopSec != 0 || got > sec || got < max(0, sec-maxBack-2) {
			t.Errorf("not a nearby sync fragment at %ds: offset %d (got=%d found=%v), ok=%v", sec, res.Offset, got, found, ok)
		}
		if r.calls > 6 || r.bytes > 8<<20 || sec == 0 && r.calls > 1 {
			t.Errorf("excessive reads at %ds: calls=%d bytes=%d", sec, r.calls, r.bytes)
		}
		if res.EndOffset != 0 && res.EndOffset <= res.Offset {
			t.Errorf("invalid end offset %d <= %d at %ds", res.EndOffset, res.Offset, sec)
		}
		cachedInit = res.Init
	}

	// Verify SeekRecordingWithInit skips reading offset 0 on cached headers.
	r := &countedReads{ReaderAt: f}
	res, ok := SeekRecordingWithInit(t.Context(), r, size, 900000, 450_500, cachedInit)
	if !ok || r.calls == 0 {
		t.Fatalf("cached seek failed: ok=%v calls=%d", ok, r.calls)
	}
	for _, off := range r.offsets {
		if off == 0 {
			t.Fatalf("cached seek unexpectedly read offset 0: offsets=%v", r.offsets)
		}
	}
	if res.Offset == 0 {
		t.Fatal("cached seek returned zero offset")
	}

	r0 := &countedReads{ReaderAt: f}
	res0, ok := SeekRecordingWithInit(t.Context(), r0, size, 900000, 0, cachedInit)
	if !ok || r0.calls != 0 || res0.Offset != int64(len(cachedInit.Data)) {
		t.Fatalf("cached seek at 0ms: ok=%v calls=%d offset=%d", ok, r0.calls, res0.Offset)
	}
}

func TestSeekRecordingFallback(t *testing.T) {
	init, err := BuildInitSegment([]TrackConfig{{Codec: CodecH264, SPS: testH264SPS, PPS: testH264PPS}})
	if err != nil {
		t.Fatal(err)
	}
	frag, err := BuildVideoFragment(1, 1, 0, []VideoSample{{IsKeyframe: true, Duration90k: VideoTimescale, DataAVCC: []byte("media")}})
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Join([][]byte{init, frag}, nil)
	for _, n := range []int{2, len(init) - 1, len(init), len(data) - 1, len(data) + 1} {
		if _, ok := SeekRecording(t.Context(), bytes.NewReader(data), int64(n), 1000, 0); ok {
			t.Errorf("accepted truncated file of size %d", n)
		}
	}
	if _, ok := SeekRecording(t.Context(), bytes.NewReader(data), int64(len(data)), 900000, 890000); ok {
		t.Error("first keyframe is too distant for a late seek")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := &countedReads{ReaderAt: bytes.NewReader(data)}
	if _, ok := SeekRecording(ctx, r, int64(len(data)), 1000, 0); ok || r.calls > 0 {
		t.Errorf("canceled request issued %d reads", r.calls)
	}
}

func TestMarshalSeekIndexRejectsNonMonotonic(t *testing.T) {
	init := []byte("init")
	if got := MarshalSeekIndex(init, "avc1.42E01E", []SeekKeyframe{
		{TimeMS: 1000, Offset: 100},
		{TimeMS: 500, Offset: 200},
	}); got != nil {
		t.Fatalf("expected nil for decreasing time, got %d bytes", len(got))
	}
	if got := MarshalSeekIndex(init, "avc1.42E01E", []SeekKeyframe{
		{TimeMS: 0, Offset: 100},
		{TimeMS: 1000, Offset: 100},
	}); got != nil {
		t.Fatalf("expected nil for non-increasing offset, got %d bytes", len(got))
	}
	if got := MarshalSeekIndex(init, "avc1.42E01E", []SeekKeyframe{
		{TimeMS: 0, Offset: 2},
	}); got != nil {
		t.Fatalf("expected nil for offset inside init segment, got %d bytes", len(got))
	}
}
