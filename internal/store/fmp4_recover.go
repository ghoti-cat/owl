package store

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ghoti-cat/owl/internal/media/fmp4"
)

const (
	defaultFMP4VideoTimescale uint32 = 90000
	maxFMP4MetaBoxBytes       int64  = 16 << 20 // 16 MiB safety cap for metadata boxes
	maxFMP4InitIndexBytes     int64  = 1 << 20  // 1 MiB cap for cached ftyp+moov init segment
)

var (
	boxFtyp = [4]byte{'f', 't', 'y', 'p'}
	boxMoov = [4]byte{'m', 'o', 'o', 'v'}
	boxTrak = [4]byte{'t', 'r', 'a', 'k'}
	boxTkhd = [4]byte{'t', 'k', 'h', 'd'}
	boxMdia = [4]byte{'m', 'd', 'i', 'a'}
	boxMdhd = [4]byte{'m', 'd', 'h', 'd'}
	boxHdlr = [4]byte{'h', 'd', 'l', 'r'}
	boxMvex = [4]byte{'m', 'v', 'e', 'x'}
	boxTrex = [4]byte{'t', 'r', 'e', 'x'}
	boxMoof = [4]byte{'m', 'o', 'o', 'f'}
	boxTraf = [4]byte{'t', 'r', 'a', 'f'}
	boxTfhd = [4]byte{'t', 'f', 'h', 'd'}
	boxTfdt = [4]byte{'t', 'f', 'd', 't'}
	boxTrun = [4]byte{'t', 'r', 'u', 'n'}
	boxMdat = [4]byte{'m', 'd', 'a', 't'}
	hdlVide = [4]byte{'v', 'i', 'd', 'e'}
)

type boxHeader struct {
	boxType    [4]byte
	offset     int64
	headerSize int64
	size       int64
}

func (h boxHeader) payloadStart() int64 { return h.offset + h.headerSize }
func (h boxHeader) end() int64          { return h.offset + h.size }

// Box parsers stop on malformed data. Remember any read failure, even inside
// optional metadata, so an incomplete scan can never authorize a repair.
type fmp4Reader struct {
	io.ReaderAt
	err error
}

func (r *fmp4Reader) ReadAt(dst []byte, off int64) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	n, err := r.ReaderAt.ReadAt(dst, off)
	if n == len(dst) && (err == nil || errors.Is(err, io.EOF)) {
		return n, nil
	}
	if err == nil {
		err = io.ErrUnexpectedEOF
	}
	r.err = fmt.Errorf("read fMP4 at offset %d: %w", off, err)
	return n, r.err
}

func readBoxHeader(r io.ReaderAt, offset, limit int64) (boxHeader, bool) {
	if offset < 0 || limit-offset < 8 {
		return boxHeader{}, false
	}
	var hdr [8]byte
	if _, err := r.ReadAt(hdr[:], offset); err != nil {
		return boxHeader{}, false
	}
	size32 := binary.BigEndian.Uint32(hdr[0:4])
	boxType := [4]byte(hdr[4:8])

	// size == 0 means "extends to EOF" or unwritten zero bytes after a power cut;
	// treat it as a torn trailing box and stop walking.
	if size32 == 0 {
		return boxHeader{}, false
	}
	if size32 == 1 {
		if limit-offset < 16 {
			return boxHeader{}, false
		}
		var ext [8]byte
		if _, err := r.ReadAt(ext[:], offset+8); err != nil {
			return boxHeader{}, false
		}
		size64 := binary.BigEndian.Uint64(ext[:])
		if size64 < 16 || size64 > uint64(limit-offset) {
			return boxHeader{}, false
		}
		return boxHeader{
			boxType:    boxType,
			offset:     offset,
			headerSize: 16,
			size:       int64(size64),
		}, true
	}
	if size32 < 8 || int64(size32) > limit-offset {
		return boxHeader{}, false
	}
	return boxHeader{
		boxType:    boxType,
		offset:     offset,
		headerSize: 8,
		size:       int64(size32),
	}, true
}

func readBoxPayloadInto(r io.ReaderAt, h boxHeader, scratch *[]byte) ([]byte, bool) {
	payloadLen := h.size - h.headerSize
	if payloadLen <= 0 || payloadLen > maxFMP4MetaBoxBytes {
		return nil, false
	}
	need := int(payloadLen)
	if cap(*scratch) < need {
		*scratch = make([]byte, need)
	}
	buf := (*scratch)[:need]
	if _, err := r.ReadAt(buf, h.payloadStart()); err != nil {
		return nil, false
	}
	return buf, true
}

type sliceBox struct {
	boxType [4]byte
	payload []byte
	next    int
}

func nextSliceBox(b []byte, offset int) (sliceBox, bool) {
	if offset < 0 || len(b)-offset < 8 {
		return sliceBox{}, false
	}
	size32 := binary.BigEndian.Uint32(b[offset : offset+4])
	boxType := [4]byte(b[offset+4 : offset+8])
	if size32 == 0 {
		return sliceBox{}, false
	}
	headerSize := 8
	var size uint64
	if size32 == 1 {
		if len(b)-offset < 16 {
			return sliceBox{}, false
		}
		size = binary.BigEndian.Uint64(b[offset+8 : offset+16])
		headerSize = 16
		if size < 16 || size > uint64(len(b)-offset) {
			return sliceBox{}, false
		}
	} else {
		size = uint64(size32)
		if size < 8 || size > uint64(len(b)-offset) {
			return sliceBox{}, false
		}
	}
	end := offset + int(size)
	return sliceBox{
		boxType: boxType,
		payload: b[offset+headerSize : end],
		next:    end,
	}, true
}

type moovTrackInfo struct {
	timescale             uint32
	handler               [4]byte
	defaultSampleDuration uint32
}

type moovInfo struct {
	tracks         map[uint32]moovTrackInfo
	videoTrackID   uint32
	videoTimescale uint32
}

func parseMoovBytes(b []byte) moovInfo {
	tracks := make(map[uint32]moovTrackInfo)

	for offset := 0; offset < len(b); {
		child, ok := nextSliceBox(b, offset)
		if !ok {
			break
		}
		switch child.boxType {
		case boxTrak:
			trackID, timescale, handler := parseTrakBytes(child.payload)
			if trackID > 0 {
				info := tracks[trackID]
				if timescale > 0 {
					info.timescale = timescale
				}
				if handler != ([4]byte{}) {
					info.handler = handler
				}
				tracks[trackID] = info
			}
		case boxMvex:
			parseMvexBytes(child.payload, tracks)
		}
		offset = child.next
	}

	videoTrackID := selectVideoTrackID(tracks)
	videoTimescale := defaultFMP4VideoTimescale
	if info, ok := tracks[videoTrackID]; ok && info.timescale > 0 {
		videoTimescale = info.timescale
	}
	return moovInfo{
		tracks:         tracks,
		videoTrackID:   videoTrackID,
		videoTimescale: videoTimescale,
	}
}

func selectVideoTrackID(tracks map[uint32]moovTrackInfo) uint32 {
	var bestVideo uint32
	for id, info := range tracks {
		if info.handler == hdlVide && (bestVideo == 0 || id < bestVideo) {
			bestVideo = id
		}
	}
	if bestVideo > 0 {
		return bestVideo
	}
	if _, ok := tracks[1]; ok {
		return 1
	}
	var lowest uint32
	for id := range tracks {
		if lowest == 0 || id < lowest {
			lowest = id
		}
	}
	if lowest > 0 {
		return lowest
	}
	return 1
}

func parseTrakBytes(b []byte) (trackID uint32, timescale uint32, handler [4]byte) {
	for offset := 0; offset < len(b); {
		child, ok := nextSliceBox(b, offset)
		if !ok {
			break
		}
		switch child.boxType {
		case boxTkhd:
			if id, valid := parseVersionedBoxUint32(child.payload); valid {
				trackID = id
			}
		case boxMdia:
			ts, hdl := parseMdiaBytes(child.payload)
			if ts > 0 {
				timescale = ts
			}
			if hdl != ([4]byte{}) {
				handler = hdl
			}
		}
		offset = child.next
	}
	return trackID, timescale, handler
}

func parseMdiaBytes(b []byte) (timescale uint32, handler [4]byte) {
	for offset := 0; offset < len(b); {
		child, ok := nextSliceBox(b, offset)
		if !ok {
			break
		}
		switch child.boxType {
		case boxMdhd:
			if ts, valid := parseVersionedBoxUint32(child.payload); valid {
				timescale = ts
			}
		case boxHdlr:
			if len(child.payload) >= 12 {
				handler = [4]byte(child.payload[8:12])
			}
		}
		offset = child.next
	}
	return timescale, handler
}

func parseMvexBytes(b []byte, tracks map[uint32]moovTrackInfo) {
	for offset := 0; offset < len(b); {
		child, ok := nextSliceBox(b, offset)
		if !ok {
			break
		}
		if child.boxType == boxTrex && len(child.payload) >= 16 {
			trackID := binary.BigEndian.Uint32(child.payload[4:8])
			defDur := binary.BigEndian.Uint32(child.payload[12:16])
			if trackID > 0 {
				info := tracks[trackID]
				info.defaultSampleDuration = defDur
				tracks[trackID] = info
			}
		}
		offset = child.next
	}
}

// parseVersionedBoxUint32 reads the uint32 at offset 12 (version 0) or 20
// (version 1) in ISO BMFF FullBoxes such as tkhd (track_ID) and mdhd (timescale).
func parseVersionedBoxUint32(p []byte) (uint32, bool) {
	if len(p) < 16 {
		return 0, false
	}
	switch p[0] {
	case 0:
		return binary.BigEndian.Uint32(p[12:16]), true
	case 1:
		if len(p) < 24 {
			return 0, false
		}
		return binary.BigEndian.Uint32(p[20:24]), true
	default:
		return 0, false
	}
}

type moofVideoTiming struct {
	matched        bool
	hasTFDT        bool
	isSync         bool
	baseDecodeTime uint64
	totalDuration  uint64
}

func parseMoofVideoTimingBytes(b []byte, videoTrackID, trexDefaultDuration uint32) moofVideoTiming {
	var out moofVideoTiming
	for offset := 0; offset < len(b); {
		child, ok := nextSliceBox(b, offset)
		if !ok {
			break
		}
		if child.boxType == boxTraf {
			traf := parseTrafBytes(child.payload, videoTrackID, trexDefaultDuration)
			if traf.matched {
				if !out.matched {
					out = traf
				} else {
					out.totalDuration += traf.totalDuration
					if traf.hasTFDT && (!out.hasTFDT || traf.baseDecodeTime < out.baseDecodeTime) {
						out.hasTFDT = true
						out.baseDecodeTime = traf.baseDecodeTime
						out.isSync = traf.isSync
					}
				}
			}
		}
		offset = child.next
	}
	return out
}

func parseTrafBytes(b []byte, videoTrackID, trexDefaultDuration uint32) moofVideoTiming {
	var (
		hasTFHD         bool
		trackID         uint32
		hasDefaultDur   bool
		defaultDur      uint32
		hasDefaultFlags bool
		defaultFlags    uint32
		hasTFDT         bool
		baseTime        uint64
		truns           [][]byte
	)

	for offset := 0; offset < len(b); {
		child, ok := nextSliceBox(b, offset)
		if !ok {
			break
		}
		switch child.boxType {
		case boxTfhd:
			if id, defDur, hasDef, defFlags, hasFlags, valid := parseTFHD(child.payload); valid {
				hasTFHD = true
				trackID = id
				defaultDur = defDur
				hasDefaultDur = hasDef
				defaultFlags = defFlags
				hasDefaultFlags = hasFlags
			}
		case boxTfdt:
			if bt, valid := parseTFDT(child.payload); valid {
				hasTFDT = true
				baseTime = bt
			}
		case boxTrun:
			truns = append(truns, child.payload)
		}
		offset = child.next
	}

	if !hasTFHD || trackID != videoTrackID {
		return moofVideoTiming{}
	}
	if !hasDefaultDur {
		defaultDur = trexDefaultDuration
	}

	var (
		totalDur uint64
		isSync   bool
	)
	for i, tr := range truns {
		dur, sync := parseTrun(tr, defaultDur, defaultFlags, hasDefaultFlags)
		totalDur += dur
		if i == 0 {
			isSync = sync
		}
	}
	return moofVideoTiming{
		matched:        true,
		hasTFDT:        hasTFDT,
		isSync:         isSync,
		baseDecodeTime: baseTime,
		totalDuration:  totalDur,
	}
}

func parseTFHD(p []byte) (trackID, defaultDur uint32, hasDefaultDur bool, defaultFlags uint32, hasDefaultFlags, ok bool) {
	if len(p) < 8 {
		return 0, 0, false, 0, false, false
	}
	flags := uint32(p[1])<<16 | uint32(p[2])<<8 | uint32(p[3])
	trackID = binary.BigEndian.Uint32(p[4:8])
	pos := 8
	if flags&0x000001 != 0 { // base-data-offset-present
		pos += 8
	}
	if flags&0x000002 != 0 { // sample-description-index-present
		pos += 4
	}
	if flags&0x000008 != 0 { // default-sample-duration-present
		if pos+4 <= len(p) {
			defaultDur = binary.BigEndian.Uint32(p[pos : pos+4])
			hasDefaultDur = true
		}
		pos += 4
	}
	if flags&0x000010 != 0 { // default-sample-size-present
		pos += 4
	}
	if flags&0x000020 != 0 { // default-sample-flags-present
		if pos+4 <= len(p) {
			defaultFlags = binary.BigEndian.Uint32(p[pos : pos+4])
			hasDefaultFlags = true
		}
	}
	return trackID, defaultDur, hasDefaultDur, defaultFlags, hasDefaultFlags, true
}

func parseTFDT(p []byte) (uint64, bool) {
	if len(p) < 8 {
		return 0, false
	}
	switch p[0] {
	case 0:
		return uint64(binary.BigEndian.Uint32(p[4:8])), true
	case 1:
		if len(p) < 12 {
			return 0, false
		}
		return binary.BigEndian.Uint64(p[4:12]), true
	default:
		return 0, false
	}
}

func parseTrun(p []byte, defaultSampleDuration, defaultSampleFlags uint32, hasDefaultFlags bool) (uint64, bool) {
	if len(p) < 8 {
		return 0, false
	}
	flags := uint32(p[1])<<16 | uint32(p[2])<<8 | uint32(p[3])
	sampleCount := binary.BigEndian.Uint32(p[4:8])
	if sampleCount == 0 {
		return 0, false
	}

	pos := 8
	if flags&0x000001 != 0 { // data-offset-present
		pos += 4
	}
	var (
		hasFirstFlags bool
		firstFlags    uint32
	)
	if flags&0x000004 != 0 { // first-sample-flags-present
		if pos+4 <= len(p) {
			firstFlags = binary.BigEndian.Uint32(p[pos : pos+4])
			hasFirstFlags = true
		}
		pos += 4
	}

	hasDuration := flags&0x000100 != 0
	hasSize := flags&0x000200 != 0
	hasSampleFlags := flags&0x000400 != 0
	hasCTO := flags&0x000800 != 0

	var flagsOffset int
	entrySize := 0
	if hasDuration {
		entrySize += 4
	}
	if hasSize {
		entrySize += 4
	}
	if hasSampleFlags {
		flagsOffset = entrySize
		entrySize += 4
	}
	if hasCTO {
		entrySize += 4
	}

	var isSync bool
	switch {
	case hasFirstFlags:
		isSync = firstFlags&0x10000 == 0
	case hasSampleFlags:
		if pos+flagsOffset+4 <= len(p) {
			isSync = binary.BigEndian.Uint32(p[pos+flagsOffset:pos+flagsOffset+4])&0x10000 == 0
		}
	case hasDefaultFlags:
		isSync = defaultSampleFlags&0x10000 == 0
	default:
		isSync = true
	}

	if !hasDuration {
		return uint64(sampleCount) * uint64(defaultSampleDuration), isSync
	}

	var total uint64
	for range sampleCount {
		if pos+entrySize > len(p) {
			break
		}
		total += uint64(binary.BigEndian.Uint32(p[pos : pos+4]))
		pos += entrySize
	}
	return total, isSync
}

func ticksToMillis(ticks uint64, timescale uint32) int64 {
	if ticks == 0 || timescale == 0 {
		return 0
	}
	ts := uint64(timescale)
	return int64((ticks/ts)*1000 + ((ticks%ts)*1000)/ts)
}

type fmp4ScanState struct {
	seenFtyp          bool
	ftypBox           boxHeader
	seenMoov          bool
	moov              moovInfo
	init              fmp4.RecordingInit
	initOK            bool
	pendingMoof       *moofVideoTiming
	pendingMoofOffset int64
	lastValidOffset   int64
	validFragments    int
	hasTFDT           bool
	firstBaseTime     uint64
	lastEndTime       uint64
	sumVideoDur       uint64
	keyframes         []fmp4.SeekKeyframe
}

func (s *fmp4ScanState) recordFragment(boxEnd int64) {
	s.lastValidOffset = boxEnd
	s.validFragments++
	timing := s.pendingMoof
	if timing == nil || !timing.matched {
		return
	}
	s.sumVideoDur += timing.totalDuration
	if !timing.hasTFDT {
		return
	}
	endTime := timing.baseDecodeTime + timing.totalDuration
	if !s.hasTFDT {
		s.hasTFDT = true
		s.firstBaseTime = timing.baseDecodeTime
		s.lastEndTime = endTime
	} else {
		if timing.baseDecodeTime < s.firstBaseTime {
			s.firstBaseTime = timing.baseDecodeTime
		}
		if endTime > s.lastEndTime {
			s.lastEndTime = endTime
		}
	}
	if s.initOK && timing.isSync && s.pendingMoofOffset >= int64(len(s.init.Data)) {
		s.keyframes = append(s.keyframes, fmp4.SeekKeyframe{
			TimeMS: ticksToMillis(timing.baseDecodeTime, s.moov.videoTimescale),
			Offset: s.pendingMoofOffset,
		})
	}
}

func (s *fmp4ScanState) durationMS() int64 {
	spanTicks := s.sumVideoDur
	if s.hasTFDT && s.lastEndTime > s.firstBaseTime {
		spanTicks = s.lastEndTime - s.firstBaseTime
	}
	return ticksToMillis(spanTicks, s.moov.videoTimescale)
}

func (s *fmp4ScanState) seekIndex() []byte {
	if !s.initOK || len(s.keyframes) == 0 || s.firstBaseTime != 0 {
		return nil
	}
	return fmp4.MarshalSeekIndex(s.init.Data, s.init.MimeCodec, s.keyframes)
}

func (s *fmp4ScanState) loadMoov(r *fmp4Reader, box boxHeader) {
	// Read ftyp+moov together in a single ReadAt when contiguous and bounded,
	// avoiding extra syscalls while capturing the init segment for seek indexing.
	if s.ftypBox.offset == 0 && s.ftypBox.end() == box.offset && box.end() <= maxFMP4InitIndexBytes {
		head := make([]byte, box.end())
		if _, err := r.ReadAt(head, 0); err == nil {
			s.moov = parseMoovBytes(head[box.payloadStart():box.end()])
			s.init, s.initOK = fmp4.ParseRecordingInit(head)
		}
		return
	}
	var moovScratch []byte
	if payload, ok := readBoxPayloadInto(r, box, &moovScratch); ok {
		s.moov = parseMoovBytes(payload)
	}
}

func scanFMP4Boxes(src io.ReaderAt, fileSize int64) (fmp4ScanState, error) {
	r := &fmp4Reader{ReaderAt: src}
	st := fmp4ScanState{
		moov: moovInfo{videoTrackID: 1, videoTimescale: defaultFMP4VideoTimescale},
	}
	var moofScratch []byte

	for offset := int64(0); offset < fileSize; {
		box, ok := readBoxHeader(r, offset, fileSize)
		if !ok || (offset == 0 && box.boxType != boxFtyp) {
			break
		}

		switch box.boxType {
		case boxFtyp:
			if !st.seenFtyp && !st.seenMoov && st.validFragments == 0 {
				st.seenFtyp = true
				st.ftypBox = box
			}
			st.pendingMoof = nil
		case boxMoov:
			if st.seenFtyp && !st.seenMoov {
				st.loadMoov(r, box)
				st.seenMoov = true
			}
			st.pendingMoof = nil
		case boxMoof:
			if !st.seenFtyp || !st.seenMoov {
				return st, r.err
			}
			var timing moofVideoTiming
			if payload, ok := readBoxPayloadInto(r, box, &moofScratch); ok {
				trexDef := st.moov.tracks[st.moov.videoTrackID].defaultSampleDuration
				timing = parseMoofVideoTimingBytes(payload, st.moov.videoTrackID, trexDef)
			}
			st.pendingMoof = &timing
			st.pendingMoofOffset = box.offset
		case boxMdat:
			if st.seenFtyp && st.seenMoov && st.pendingMoof != nil {
				st.recordFragment(box.end())
			}
			st.pendingMoof = nil
		default:
			// Optional metadata boxes (free, skip, styp, sidx, etc.) clear pendingMoof
			// so only immediately-following moof+mdat pairs are accepted.
			st.pendingMoof = nil
		}

		offset = box.end()
	}
	return st, r.err
}

// inspectAndRepairFMP4 walks top-level ISO BMFF boxes in path, computes exact
// media duration and a seek index from complete video moof+mdat pairs, and
// truncates any torn power-cut tail bytes past the last complete mdat box.
//
// Files without at least one complete moof+mdat pair after ftyp+moov return
// validFragments == 0 and are not truncated.
func inspectAndRepairFMP4(path string) (repairedSize, durationMS int64, validFragments int, seekIndex []byte, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, 0, nil, err
	}
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		return 0, 0, 0, nil, statErr
	}
	fileSize := info.Size()
	if info.IsDir() || fileSize == 0 {
		_ = f.Close()
		return 0, 0, 0, nil, nil
	}

	st, scanErr := scanFMP4Boxes(f, fileSize)
	if err := errors.Join(scanErr, f.Close()); err != nil {
		return 0, 0, 0, nil, err
	}
	if st.validFragments == 0 {
		return 0, 0, 0, nil, nil
	}
	if st.lastValidOffset < fileSize {
		if err := truncateAndSyncFile(path, st.lastValidOffset); err != nil {
			return 0, 0, 0, nil, err
		}
	}
	return st.lastValidOffset, st.durationMS(), st.validFragments, st.seekIndex(), nil
}

func truncateAndSyncFile(path string, size int64) error {
	rw, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open fmp4 for truncation: %w", err)
	}
	if err := rw.Truncate(size); err != nil {
		_ = rw.Close()
		return fmt.Errorf("truncate fmp4 to %d bytes: %w", size, err)
	}
	if err := rw.Sync(); err != nil {
		_ = rw.Close()
		return fmt.Errorf("sync truncated fmp4: %w", err)
	}
	return rw.Close()
}
