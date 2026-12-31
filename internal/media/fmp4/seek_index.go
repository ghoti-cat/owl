package fmp4

import "encoding/binary"

// SeekKeyframe records a decodable sync fragment's presentation time and byte offset.
type SeekKeyframe struct {
	TimeMS int64
	Offset int64
}

// MarshalSeekIndex encodes the initialization segment, RFC 6381 MIME codecs,
// and monotonically increasing delta-encoded keyframes into the v1
// recording_playback blob. Returns nil if the input is empty or non-monotonic.
func MarshalSeekIndex(initData []byte, mimeCodec string, keyframes []SeekKeyframe) []byte {
	if len(keyframes) == 0 || len(initData) == 0 || mimeCodec == "" {
		return nil
	}
	initLen := int64(len(initData))
	buf := binary.AppendUvarint([]byte{1}, uint64(len(initData)))
	buf = append(buf, initData...)
	buf = binary.AppendUvarint(buf, uint64(len(mimeCodec)))
	buf = append(buf, mimeCodec...)
	buf = binary.AppendUvarint(buf, uint64(len(keyframes)))
	var prev SeekKeyframe
	for _, k := range keyframes {
		if k.TimeMS < prev.TimeMS || k.Offset <= prev.Offset || k.Offset < initLen {
			return nil
		}
		buf = binary.AppendUvarint(buf, uint64(k.TimeMS-prev.TimeMS))
		buf = binary.AppendUvarint(buf, uint64(k.Offset-prev.Offset))
		prev = k
	}
	return buf
}
