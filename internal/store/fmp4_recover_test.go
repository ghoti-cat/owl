package store

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// makeMP4Box wraps payload in a standard 32-bit ISO BMFF box header.
func makeMP4Box(boxType string, payload []byte) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.BigEndian, uint32(8+len(payload)))
	buf.WriteString(boxType)
	buf.Write(payload)
	return buf.Bytes()
}

// makeMP4Box64 wraps payload in a 64-bit largesize (size == 1) ISO BMFF box header.
func makeMP4Box64(boxType string, payload []byte) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.BigEndian, uint32(1))
	buf.WriteString(boxType)
	_ = binary.Write(&buf, binary.BigEndian, uint64(16+len(payload)))
	buf.Write(payload)
	return buf.Bytes()
}

func makeFullBox(boxType string, version byte, flags uint32, body []byte) []byte {
	payload := make([]byte, 4+len(body))
	payload[0] = version
	payload[1] = byte(flags >> 16)
	payload[2] = byte(flags >> 8)
	payload[3] = byte(flags)
	copy(payload[4:], body)
	return makeMP4Box(boxType, payload)
}

type testTrackSpec struct {
	trackID    uint32
	timescale  uint32
	handler    string // "vide" or "soun"
	v1Headers  bool
	trexDefDur uint32
}

func buildTestFMP4Init(tracks ...testTrackSpec) []byte {
	if len(tracks) == 0 {
		tracks = []testTrackSpec{{trackID: 1, timescale: 90000, handler: "vide"}}
	}
	var ftypPayload bytes.Buffer
	ftypPayload.WriteString("iso5")
	_ = binary.Write(&ftypPayload, binary.BigEndian, uint32(1))
	ftypPayload.WriteString("iso5mp41")
	ftyp := makeMP4Box("ftyp", ftypPayload.Bytes())

	var moovPayload bytes.Buffer
	var mvexPayload bytes.Buffer
	for _, tr := range tracks {
		var tkhd []byte
		if tr.v1Headers {
			body := make([]byte, 20)
			binary.BigEndian.PutUint32(body[16:20], tr.trackID)
			tkhd = makeFullBox("tkhd", 1, 3, body)
		} else {
			body := make([]byte, 12)
			binary.BigEndian.PutUint32(body[8:12], tr.trackID)
			tkhd = makeFullBox("tkhd", 0, 3, body)
		}

		var mdhd []byte
		if tr.v1Headers {
			body := make([]byte, 20)
			binary.BigEndian.PutUint32(body[16:20], tr.timescale)
			mdhd = makeFullBox("mdhd", 1, 0, body)
		} else {
			body := make([]byte, 12)
			binary.BigEndian.PutUint32(body[8:12], tr.timescale)
			mdhd = makeFullBox("mdhd", 0, 0, body)
		}

		hdlrBody := make([]byte, 8)
		copy(hdlrBody[4:8], tr.handler)
		hdlr := makeFullBox("hdlr", 0, 0, hdlrBody)

		mdia := makeMP4Box("mdia", append(mdhd, hdlr...))
		trak := makeMP4Box("trak", append(tkhd, mdia...))
		moovPayload.Write(trak)

		if tr.trexDefDur > 0 {
			trexBody := make([]byte, 20)
			binary.BigEndian.PutUint32(trexBody[0:4], tr.trackID)
			binary.BigEndian.PutUint32(trexBody[4:8], 1)
			binary.BigEndian.PutUint32(trexBody[8:12], tr.trexDefDur)
			mvexPayload.Write(makeFullBox("trex", 0, 0, trexBody))
		}
	}
	if mvexPayload.Len() > 0 {
		moovPayload.Write(makeMP4Box("mvex", mvexPayload.Bytes()))
	}
	moov := makeMP4Box("moov", moovPayload.Bytes())
	return append(ftyp, moov...)
}

type testFragSpec struct {
	seq             uint32
	trackID         uint32
	tfdtV1          bool
	baseDecodeTime  uint64
	defaultDuration uint32
	sampleDurations []uint32 // if empty, uses sampleCount with defaultDuration
	sampleCount     uint32
	mdatPayload     []byte
	mdat64          bool
}

func buildTestFMP4Fragment(spec testFragSpec) []byte {
	mfhdBody := make([]byte, 4)
	binary.BigEndian.PutUint32(mfhdBody, spec.seq)
	mfhd := makeFullBox("mfhd", 0, 0, mfhdBody)

	var tfhdFlags uint32
	var tfhdBody bytes.Buffer
	_ = binary.Write(&tfhdBody, binary.BigEndian, spec.trackID)
	if spec.defaultDuration > 0 {
		tfhdFlags |= 0x000008 // default-sample-duration-present
		_ = binary.Write(&tfhdBody, binary.BigEndian, spec.defaultDuration)
	}
	tfhd := makeFullBox("tfhd", 0, tfhdFlags, tfhdBody.Bytes())

	var tfdt []byte
	if spec.tfdtV1 {
		b := make([]byte, 8)
		binary.BigEndian.PutUint64(b, spec.baseDecodeTime)
		tfdt = makeFullBox("tfdt", 1, 0, b)
	} else {
		b := make([]byte, 4)
		binary.BigEndian.PutUint32(b, uint32(spec.baseDecodeTime))
		tfdt = makeFullBox("tfdt", 0, 0, b)
	}

	var trunFlags uint32
	var trunBody bytes.Buffer
	if len(spec.sampleDurations) > 0 {
		trunFlags |= 0x000001 | 0x000100 | 0x000200 // data-offset + sample-duration + sample-size
		_ = binary.Write(&trunBody, binary.BigEndian, uint32(len(spec.sampleDurations)))
		_ = binary.Write(&trunBody, binary.BigEndian, int32(0)) // data-offset placeholder
		for _, d := range spec.sampleDurations {
			_ = binary.Write(&trunBody, binary.BigEndian, d)
			_ = binary.Write(&trunBody, binary.BigEndian, uint32(16))
		}
	} else {
		count := spec.sampleCount
		if count == 0 {
			count = 1
		}
		trunFlags |= 0x000001 // data-offset only; duration comes from tfhd/trex default
		_ = binary.Write(&trunBody, binary.BigEndian, count)
		_ = binary.Write(&trunBody, binary.BigEndian, int32(0))
	}
	trun := makeFullBox("trun", 0, trunFlags, trunBody.Bytes())

	var trafPayload bytes.Buffer
	trafPayload.Write(tfhd)
	trafPayload.Write(tfdt)
	trafPayload.Write(trun)
	traf := makeMP4Box("traf", trafPayload.Bytes())

	moof := makeMP4Box("moof", append(mfhd, traf...))

	payload := spec.mdatPayload
	if len(payload) == 0 {
		payload = bytes.Repeat([]byte{0xAB}, 64)
	}
	var mdat []byte
	if spec.mdat64 {
		mdat = makeMP4Box64("mdat", payload)
	} else {
		mdat = makeMP4Box("mdat", payload)
	}
	return append(moof, mdat...)
}

type faultingFMP4Reader struct {
	*bytes.Reader
	failAt int64
}

func (r faultingFMP4Reader) ReadAt(buf []byte, offset int64) (int, error) {
	if offset == r.failAt {
		return 0, syscall.EIO
	}
	return r.Reader.ReadAt(buf, offset)
}

func TestScanFMP4PropagatesReadErrors(t *testing.T) {
	first := append(buildTestFMP4Init(), buildTestFMP4Fragment(testFragSpec{
		seq: 1, trackID: 1, sampleDurations: []uint32{90000},
	})...)
	second := buildTestFMP4Fragment(testFragSpec{
		seq: 2, trackID: 1, baseDecodeTime: 90000, sampleDurations: []uint32{90000}, mdat64: true,
	})
	data := bytes.Join([][]byte{first, second}, nil)
	for name, offset := range map[string]int{
		"first header":        0,
		"second moof":         len(first),
		"nested trun payload": len(first) + bytes.Index(second, []byte("trun")) + 4,
		"extended mdat size":  len(first) + bytes.Index(second, []byte("mdat")) + 4,
	} {
		t.Run(name, func(t *testing.T) {
			r := faultingFMP4Reader{Reader: bytes.NewReader(data), failAt: int64(offset)}
			if _, err := scanFMP4Boxes(r, int64(len(data))); !errors.Is(err, syscall.EIO) {
				t.Fatalf("expected read error at %d, got %v", offset, err)
			}
		})
	}
}

func TestRecoveryRetriesUnavailableRecording(t *testing.T) {
	ctx := t.Context()
	st := openTestStore(t)
	cam, err := st.CreateCamera(ctx, CameraInput{Name: "Porch"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	unavailable := filepath.Join(dir, "unmounted", "offline.mp4")
	data := append(buildTestFMP4Init(), buildTestFMP4Fragment(testFragSpec{
		seq: 1, trackID: 1, sampleDurations: []uint32{90000},
	})...)
	available := filepath.Join(dir, "online.mp4")
	if err := os.WriteFile(available, data, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{unavailable, available} {
		if _, err := st.CreateRecordingSegment(ctx, Recording{
			ID: filepath.Base(path), CameraID: cam.ID, Path: path,
		}); err != nil {
			t.Fatal(err)
		}
	}
	checkRecovery := func(want string, count int) {
		t.Helper()
		recovered, corrupted, err := st.RecoverInterruptedRecordings(ctx)
		if err != nil || recovered != count || corrupted != 0 {
			t.Fatalf("recovered=%d corrupted=%d err=%v", recovered, corrupted, err)
		}
		rec, err := st.GetRecording(ctx, filepath.Base(unavailable))
		if err != nil || rec.Status != want {
			t.Fatalf("status=%s want=%s err=%v", rec.Status, want, err)
		}
	}
	checkRecovery(RecordingRecoveryPending, 1)
	event, err := st.CreateEvent(ctx, Event{CameraID: cam.ID, Type: "motion"})
	if err != nil || event.RecordingID != "" {
		t.Fatalf("event linked during deferred recovery: %+v, err=%v", event, err)
	}
	if err := os.Mkdir(filepath.Dir(unavailable), 0o700); err != nil {
		t.Fatal(err)
	}
	// A symlink loop deterministically fails stat even when the test runs as root.
	if err := os.Symlink(unavailable, unavailable); err != nil {
		t.Fatal(err)
	}
	checkRecovery(RecordingRecoveryPending, 0)
	if err := os.Remove(unavailable); err != nil {
		t.Fatal(err)
	}
	checkRecovery(RecordingRecoveryPending, 0)
	if err := os.WriteFile(unavailable, data, 0o600); err != nil {
		t.Fatal(err)
	}
	checkRecovery(RecordingCompleted, 1)
}

func TestInspectAndRepairFMP4(t *testing.T) {
	t.Parallel()

	initSeg := buildTestFMP4Init(
		testTrackSpec{trackID: 1, timescale: 90000, handler: "vide"},
		testTrackSpec{trackID: 2, timescale: 48000, handler: "soun"},
	)
	frag1 := buildTestFMP4Fragment(testFragSpec{
		seq:             1,
		trackID:         1,
		baseDecodeTime:  90000, // 1.0s
		sampleDurations: []uint32{3000, 3000, 3000},
	})
	audioFrag := buildTestFMP4Fragment(testFragSpec{
		seq:             2,
		trackID:         2,
		baseDecodeTime:  48000,
		sampleDurations: []uint32{1024, 1024},
	})
	frag2 := buildTestFMP4Fragment(testFragSpec{
		seq:             3,
		trackID:         1,
		baseDecodeTime:  99000, // 1.1s
		sampleDurations: []uint32{45000, 36000},
	})
	// Total video span = (99000 + 81000) - 90000 = 90000 ticks = 1000 ms.
	validTwoFrag := bytes.Join([][]byte{initSeg, frag1, audioFrag, frag2}, nil)

	// Torn moof tail claiming 512 bytes when only 20 bytes exist.
	tornMoof := make([]byte, 20)
	binary.BigEndian.PutUint32(tornMoof[0:4], 512)
	copy(tornMoof[4:8], "moof")

	// Complete moof followed by torn mdat (claims 1024 bytes, only 16 exist).
	frag3Full := buildTestFMP4Fragment(testFragSpec{
		seq:             4,
		trackID:         1,
		baseDecodeTime:  180000,
		sampleDurations: []uint32{90000},
	})
	// Slice frag3Full partway into its mdat payload.
	tornMdatTail := frag3Full[:len(frag3Full)-30]

	// Zeroed power-cut trailing bytes (size == 0).
	zeroTail := make([]byte, 32)

	// 64-bit largesize mdat + v1 tfdt + tfhd default-sample-duration (no trun per-sample duration).
	initV1 := buildTestFMP4Init(
		testTrackSpec{trackID: 1, timescale: 48000, handler: "soun", v1Headers: true},
		testTrackSpec{trackID: 2, timescale: 90000, handler: "vide", v1Headers: true},
	)
	frag64 := buildTestFMP4Fragment(testFragSpec{
		seq:             1,
		trackID:         2,
		tfdtV1:          true,
		baseDecodeTime:  1<<33 + 90000,
		defaultDuration: 3000,
		sampleCount:     60, // 180000 ticks = 2000 ms
		mdat64:          true,
	})
	valid64 := append(bytes.Clone(initV1), frag64...)

	cases := []struct {
		name           string
		data           []byte
		wantSize       int64
		wantDurationMS int64
		wantFragments  int
		wantTruncated  bool
	}{
		{
			name:           "valid multi-fragment video and audio untouched",
			data:           validTwoFrag,
			wantSize:       int64(len(validTwoFrag)),
			wantDurationMS: 1000,
			wantFragments:  3,
			wantTruncated:  false,
		},
		{
			name:           "torn trailing moof truncated to exact mdat boundary",
			data:           append(bytes.Clone(validTwoFrag), tornMoof...),
			wantSize:       int64(len(validTwoFrag)),
			wantDurationMS: 1000,
			wantFragments:  3,
			wantTruncated:  true,
		},
		{
			name:           "complete moof with torn mdat rolled back before moof",
			data:           append(bytes.Clone(validTwoFrag), tornMdatTail...),
			wantSize:       int64(len(validTwoFrag)),
			wantDurationMS: 1000,
			wantFragments:  3,
			wantTruncated:  true,
		},
		{
			name:           "zeroed power-cut tail (size == 0) truncated cleanly",
			data:           append(bytes.Clone(validTwoFrag), zeroTail...),
			wantSize:       int64(len(validTwoFrag)),
			wantDurationMS: 1000,
			wantFragments:  3,
			wantTruncated:  true,
		},
		{
			name:           "64-bit largesize mdat + v1 tfdt + non-1 video track + tfhd default duration",
			data:           append(bytes.Clone(valid64), tornMoof...),
			wantSize:       int64(len(valid64)),
			wantDurationMS: 2000,
			wantFragments:  1,
			wantTruncated:  true,
		},
		{
			name:           "ftyp+moov-only 0-fragment stub returns 0 valid fragments",
			data:           initSeg,
			wantSize:       0,
			wantDurationMS: 0,
			wantFragments:  0,
			wantTruncated:  false,
		},
		{
			name:           "corrupt random header returns 0 valid fragments",
			data:           []byte("not-an-mp4-file-at-all-1234567890"),
			wantSize:       0,
			wantDurationMS: 0,
			wantFragments:  0,
			wantTruncated:  false,
		},
		{
			name:           "empty file returns 0 valid fragments",
			data:           nil,
			wantSize:       0,
			wantDurationMS: 0,
			wantFragments:  0,
			wantTruncated:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			path := filepath.Join(t.TempDir(), "seg.mp4")
			if err := os.WriteFile(path, tc.data, 0o600); err != nil {
				t.Fatalf("write fixture: %v", err)
			}

			gotSize, gotDur, gotFrags, err := inspectAndRepairFMP4(path)
			if err != nil {
				t.Fatalf("inspectAndRepairFMP4: %v", err)
			}
			if gotSize != tc.wantSize || gotDur != tc.wantDurationMS || gotFrags != tc.wantFragments {
				t.Fatalf("got (size=%d, durMS=%d, frags=%d), want (size=%d, durMS=%d, frags=%d)",
					gotSize, gotDur, gotFrags, tc.wantSize, tc.wantDurationMS, tc.wantFragments)
			}

			info, err := os.Stat(path)
			if err != nil {
				t.Fatalf("stat after repair: %v", err)
			}
			if tc.wantTruncated {
				if info.Size() != tc.wantSize {
					t.Fatalf("on-disk size after truncation = %d, want %d", info.Size(), tc.wantSize)
				}
			} else if tc.wantFragments > 0 && info.Size() != int64(len(tc.data)) {
				t.Fatalf("expected untouched file size %d, got %d", len(tc.data), info.Size())
			}
		})
	}
}

func TestRecoverInterruptedRecordingsTruncatesTailsAndRejectsStubs(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	dir := t.TempDir()
	now := time.Date(2026, 8, 15, 14, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }

	if _, err := st.CreateBackupTarget(ctx, BackupTargetInput{
		Name:          "Recovery S3",
		Type:          BackupTypeOctopus,
		Endpoint:      "http://127.0.0.1:8099",
		OctopusPool:   "lto",
		OctopusAPIKey: "oct_key",
	}); err != nil {
		t.Fatal(err)
	}

	cam, err := st.CreateCamera(ctx, CameraInput{
		Name:     "Driveway",
		Protocol: ProtocolRTSP,
		Mode:     ModeContinuous,
	})
	if err != nil {
		t.Fatal(err)
	}

	initSeg := buildTestFMP4Init(testTrackSpec{trackID: 1, timescale: 90000, handler: "vide"})
	frag1 := buildTestFMP4Fragment(testFragSpec{
		seq:             1,
		trackID:         1,
		baseDecodeTime:  0,
		sampleDurations: []uint32{45000, 45000}, // 1000 ms
	})
	frag2 := buildTestFMP4Fragment(testFragSpec{
		seq:             2,
		trackID:         1,
		baseDecodeTime:  90000,
		sampleDurations: []uint32{45000, 90000}, // 1500 ms -> total 2500 ms
	})
	validPayload := bytes.Join([][]byte{initSeg, frag1, frag2}, nil)

	tornTail := make([]byte, 24)
	binary.BigEndian.PutUint32(tornTail[0:4], 4096)
	copy(tornTail[4:8], "moof")

	// 1. Valid multi-fragment recording with torn moof tail -> repaired & completed & backed up.
	tornPath := filepath.Join(dir, "torn-tail.mp4")
	if err := os.WriteFile(tornPath, append(bytes.Clone(validPayload), tornTail...), 0o600); err != nil {
		t.Fatal(err)
	}
	startedAt := now.Add(-5 * time.Minute)
	recTorn, err := st.CreateRecordingSegment(ctx, Recording{
		CameraID:  cam.ID,
		Path:      tornPath,
		StartedAt: startedAt,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. ftyp+moov-only 0-fragment stub -> removed from disk, marked corrupted, 0 backups enqueued.
	stubPath := filepath.Join(dir, "init-only-stub.mp4")
	if err := os.WriteFile(stubPath, initSeg, 0o600); err != nil {
		t.Fatal(err)
	}
	recStub, err := st.CreateRecordingSegment(ctx, Recording{
		CameraID:  cam.ID,
		Path:      stubPath,
		StartedAt: now.Add(-2 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	recovered, corrupted, err := st.RecoverInterruptedRecordings(ctx)
	if err != nil {
		t.Fatalf("RecoverInterruptedRecordings: %v", err)
	}
	if recovered != 1 || corrupted != 1 {
		t.Fatalf("got recovered=%d corrupted=%d, want 1 and 1", recovered, corrupted)
	}

	gotTorn, err := st.GetRecording(ctx, recTorn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotTorn.Status != RecordingCompleted {
		t.Fatalf("torn recording status = %q, want %q", gotTorn.Status, RecordingCompleted)
	}
	if gotTorn.SizeBytes != int64(len(validPayload)) {
		t.Fatalf("torn recording size_bytes = %d, want %d", gotTorn.SizeBytes, len(validPayload))
	}
	if gotTorn.DurationMS != 2500 {
		t.Fatalf("torn recording duration_ms = %d, want 2500", gotTorn.DurationMS)
	}
	wantEndedAt := startedAt.Add(2500 * time.Millisecond)
	if gotTorn.EndedAt == nil || !gotTorn.EndedAt.Equal(wantEndedAt) {
		t.Fatalf("torn recording ended_at = %v, want %v", gotTorn.EndedAt, wantEndedAt)
	}
	diskInfo, err := os.Stat(tornPath)
	if err != nil {
		t.Fatalf("stat repaired file: %v", err)
	}
	if diskInfo.Size() != int64(len(validPayload)) {
		t.Fatalf("repaired on-disk size = %d, want %d", diskInfo.Size(), len(validPayload))
	}

	gotStub, err := st.GetRecording(ctx, recStub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotStub.Status != RecordingCorrupted || gotStub.SizeBytes != 0 || gotStub.DurationMS != 0 {
		t.Fatalf("stub recording = %+v, want corrupted with size=0 duration=0", gotStub)
	}
	if _, statErr := os.Stat(stubPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected 0-fragment stub file to be removed, stat err = %v", statErr)
	}

	jobs, total, err := st.ListBackupJobs(ctx, BackupJobFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(jobs) != 1 || jobs[0].RecordingID != recTorn.ID || jobs[0].SizeBytes != int64(len(validPayload)) {
		t.Fatalf("expected exactly 1 backup job for repaired segment (0 for stub), got total=%d jobs=%+v", total, jobs)
	}
}
