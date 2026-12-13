package httputil

import (
	"io"
	"strings"
)

const (
	defaultDrainLimit   = 64 << 10 // 64 KiB
	defaultSnippetLimit = 4096     // 4 KiB
)

// DrainAndClose discards up to limit bytes from rc (defaulting to 64 KiB when
// limit <= 0) to allow HTTP/1.1 keep-alive connection reuse, then closes rc.
func DrainAndClose(rc io.ReadCloser, limit int64) {
	if rc == nil {
		return
	}
	if limit <= 0 {
		limit = defaultDrainLimit
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(rc, limit))
	_ = rc.Close()
}

// ReadErrorSnippet reads at most limit bytes from rc (defaulting to 4 KiB when
// limit <= 0) and returns the trimmed string for concise error reporting.
func ReadErrorSnippet(rc io.Reader, limit int64) string {
	if rc == nil {
		return ""
	}
	if limit <= 0 {
		limit = defaultSnippetLimit
	}
	data, _ := io.ReadAll(io.LimitReader(rc, limit))
	return strings.TrimSpace(string(data))
}
