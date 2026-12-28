package store

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	defaultFMP4VideoTimescale uint32 = 90000
	maxFMP4MetaBoxBytes       int64  = 16 << 20 // 16 MiB safety cap for metadata boxes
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

func readBoxPayload(r io.ReaderAt, h boxHeader) ([]byte, bool) {
	payloadLen := h.size - h.headerSize
	if payloadLen <= 0 || payloadLen > maxFMP4MetaBoxBytes {
		return nil, false
	}
	buf := make([]byte, payloadLen)
	if _, err := r.ReadAt(buf, h.payloadStart()); err != nil {
		return nil, false
	}
	return buf, true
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

func parseMoov(r io.ReaderAt, start, end int64) moovInfo {
	tracks := make(map[uint32]moovTrackInfo)

	for offset := start; offset < end; {
		child, ok := readBoxHeader(r, offset, end)
		if !ok {
			break
		}
		switch child.boxType {
		case boxTrak:
			trackID, timescale, handler := parseTrak(r, child.payloadStart(), child.end())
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
			parseMvex(r, child.payloadStart(), child.end(), tracks)
		}
		offset = child.end()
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

func parseTrak(r io.ReaderAt, start, end int64) (trackID uint32, timescale uint32, handler [4]byte) {
	for offset := start; offset < end; {
		child, ok := readBoxHeader(r, offset, end)
		if !ok {
			break
		}
		switch child.boxType {
		case boxTkhd:
			if p, ok := readBoxPayload(r, child); ok {
				if id, valid := parseVersionedBoxUint32(p); valid {
					trackID = id
				}
			}
		case boxMdia:
			ts, hdl := parseMdia(r, child.payloadStart(), child.end())
			if ts > 0 {
				timescale = ts
			}
			if hdl != ([4]byte{}) {
				handler = hdl
			}
		}
		offset = child.end()
	}
	return trackID, timescale, handler
}

func parseMdia(r io.ReaderAt, start, end int64) (timescale uint32, handler [4]byte) {
	for offset := start; offset < end; {
		child, ok := readBoxHeader(r, offset, end)
		if !ok {
			break
		}
		switch child.boxType {
		case boxMdhd:
			if p, ok := readBoxPayload(r, child); ok {
				if ts, valid := parseVersionedBoxUint32(p); valid {
					timescale = ts
				}
			}
		case boxHdlr:
			if p, ok := readBoxPayload(r, child); ok && len(p) >= 12 {
				handler = [4]byte(p[8:12])
			}
		}
		offset = child.end()
	}
	return timescale, handler
}

func parseMvex(r io.ReaderAt, start, end int64, tracks map[uint32]moovTrackInfo) {
	for offset := start; offset < end; {
		child, ok := readBoxHeader(r, offset, end)
		if !ok {
			break
		}
		if child.boxType == boxTrex {
			if p, ok := readBoxPayload(r, child); ok && len(p) >= 16 {
				trackID := binary.BigEndian.Uint32(p[4:8])
				defDur := binary.BigEndian.Uint32(p[12:16])
				if trackID > 0 {
					info := tracks[trackID]
					info.defaultSampleDuration = defDur
					tracks[trackID] = info
				}
			}
		}
		offset = child.end()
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
	baseDecodeTime uint64
	totalDuration  uint64
}

func parseMoofVideoTiming(r io.ReaderAt, start, end int64, videoTrackID, trexDefaultDuration uint32) moofVideoTiming {
	var out moofVideoTiming
	for offset := start; offset < end; {
		child, ok := readBoxHeader(r, offset, end)
		if !ok {
			break
		}
		if child.boxType == boxTraf {
			traf := parseTraf(r, child.payloadStart(), child.end(), videoTrackID, trexDefaultDuration)
			if traf.matched {
				if !out.matched {
					out = traf
				} else {
					out.totalDuration += traf.totalDuration
					if traf.hasTFDT && (!out.hasTFDT || traf.baseDecodeTime < out.baseDecodeTime) {
						out.hasTFDT = true
						out.baseDecodeTime = traf.baseDecodeTime
					}
				}
			}
		}
		offset = child.end()
	}
	return out
}

func parseTraf(r io.ReaderAt, start, end int64, videoTrackID, trexDefaultDuration uint32) moofVideoTiming {
	var (
		hasTFHD       bool
		trackID       uint32
		hasDefaultDur bool
		defaultDur    uint32
		hasTFDT       bool
		baseTime      uint64
		truns         []boxHeader
	)

	for offset := start; offset < end; {
		child, ok := readBoxHeader(r, offset, end)
		if !ok {
			break
		}
		switch child.boxType {
		case boxTfhd:
			if p, ok := readBoxPayload(r, child); ok {
				if id, defDur, hasDef, valid := parseTFHD(p); valid {
					hasTFHD = true
					trackID = id
					defaultDur = defDur
					hasDefaultDur = hasDef
				}
			}
		case boxTfdt:
			if p, ok := readBoxPayload(r, child); ok {
				if bt, valid := parseTFDT(p); valid {
					hasTFDT = true
					baseTime = bt
				}
			}
		case boxTrun:
			truns = append(truns, child)
		}
		offset = child.end()
	}

	if !hasTFHD || trackID != videoTrackID {
		return moofVideoTiming{}
	}
	if !hasDefaultDur {
		defaultDur = trexDefaultDuration
	}

	var totalDur uint64
	for _, tr := range truns {
		if p, ok := readBoxPayload(r, tr); ok {
			totalDur += parseTrunDuration(p, defaultDur)
		}
	}
	return moofVideoTiming{
		matched:        true,
		hasTFDT:        hasTFDT,
		baseDecodeTime: baseTime,
		totalDuration:  totalDur,
	}
}

func parseTFHD(p []byte) (trackID, defaultDur uint32, hasDefaultDur, ok bool) {
	if len(p) < 8 {
		return 0, 0, false, false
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
	}
	return trackID, defaultDur, hasDefaultDur, true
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

func parseTrunDuration(p []byte, defaultSampleDuration uint32) uint64 {
	if len(p) < 8 {
		return 0
	}
	flags := uint32(p[1])<<16 | uint32(p[2])<<8 | uint32(p[3])
	sampleCount := binary.BigEndian.Uint32(p[4:8])
	if sampleCount == 0 {
		return 0
	}

	hasDuration := flags&0x000100 != 0
	if !hasDuration {
		return uint64(sampleCount) * uint64(defaultSampleDuration)
	}

	pos := 8
	if flags&0x000001 != 0 { // data-offset-present
		pos += 4
	}
	if flags&0x000004 != 0 { // first-sample-flags-present
		pos += 4
	}

	entrySize := 4 // sample-duration is always first when 0x000100 is set
	if flags&0x000200 != 0 {
		entrySize += 4
	}
	if flags&0x000400 != 0 {
		entrySize += 4
	}
	if flags&0x000800 != 0 {
		entrySize += 4
	}

	var total uint64
	for range sampleCount {
		if pos+entrySize > len(p) {
			break
		}
		total += uint64(binary.BigEndian.Uint32(p[pos : pos+4]))
		pos += entrySize
	}
	return total
}

func ticksToMillis(ticks uint64, timescale uint32) int64 {
	if ticks == 0 || timescale == 0 {
		return 0
	}
	ts := uint64(timescale)
	return int64((ticks/ts)*1000 + ((ticks%ts)*1000)/ts)
}

type fmp4ScanState struct {
	seenFtyp        bool
	seenMoov        bool
	moov            moovInfo
	pendingMoof     *moofVideoTiming
	lastValidOffset int64
	validFragments  int
	hasTFDT         bool
	firstBaseTime   uint64
	lastEndTime     uint64
	sumVideoDur     uint64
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
		return
	}
	if timing.baseDecodeTime < s.firstBaseTime {
		s.firstBaseTime = timing.baseDecodeTime
	}
	if endTime > s.lastEndTime {
		s.lastEndTime = endTime
	}
}

func (s *fmp4ScanState) durationMS() int64 {
	spanTicks := s.sumVideoDur
	if s.hasTFDT && s.lastEndTime > s.firstBaseTime {
		spanTicks = s.lastEndTime - s.firstBaseTime
	}
	return ticksToMillis(spanTicks, s.moov.videoTimescale)
}

func scanFMP4Boxes(src io.ReaderAt, fileSize int64) (fmp4ScanState, error) {
	r := &fmp4Reader{ReaderAt: src}
	st := fmp4ScanState{
		moov: moovInfo{videoTrackID: 1, videoTimescale: defaultFMP4VideoTimescale},
	}

	for offset := int64(0); offset < fileSize; {
		box, ok := readBoxHeader(r, offset, fileSize)
		if !ok || (offset == 0 && box.boxType != boxFtyp) {
			break
		}

		switch box.boxType {
		case boxFtyp:
			if !st.seenFtyp && !st.seenMoov && st.validFragments == 0 {
				st.seenFtyp = true
			}
			st.pendingMoof = nil
		case boxMoov:
			if st.seenFtyp && !st.seenMoov {
				st.moov = parseMoov(r, box.payloadStart(), box.end())
				st.seenMoov = true
			}
			st.pendingMoof = nil
		case boxMoof:
			if !st.seenFtyp || !st.seenMoov {
				return st, r.err
			}
			trexDef := st.moov.tracks[st.moov.videoTrackID].defaultSampleDuration
			timing := parseMoofVideoTiming(r, box.payloadStart(), box.end(), st.moov.videoTrackID, trexDef)
			st.pendingMoof = &timing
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
// media duration from complete video moof+mdat pairs, and truncates any torn
// power-cut tail bytes past the last complete mdat box.
//
// Files without at least one complete moof+mdat pair after ftyp+moov return
// validFragments == 0 and are not truncated.
func inspectAndRepairFMP4(path string) (repairedSize, durationMS int64, validFragments int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, 0, err
	}
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		return 0, 0, 0, statErr
	}
	fileSize := info.Size()
	if info.IsDir() || fileSize == 0 {
		_ = f.Close()
		return 0, 0, 0, nil
	}

	st, scanErr := scanFMP4Boxes(f, fileSize)
	if err := errors.Join(scanErr, f.Close()); err != nil {
		return 0, 0, 0, err
	}
	if st.validFragments == 0 {
		return 0, 0, 0, nil
	}
	if st.lastValidOffset < fileSize {
		if err := truncateAndSyncFile(path, st.lastValidOffset); err != nil {
			return 0, 0, 0, err
		}
	}
	return st.lastValidOffset, st.durationMS(), st.validFragments, nil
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
