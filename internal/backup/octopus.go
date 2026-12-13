package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/ghoti-cat/owl/internal/httputil"
	"github.com/ghoti-cat/owl/internal/store"
)

// TestOctopusTarget verifies connectivity and pool access against an Octopus
// server using GET /api/v1/pools/<pool>.
func TestOctopusTarget(ctx context.Context, target store.BackupTarget, httpClient *http.Client) error {
	if httpClient == nil {
		httpClient = defaultHTTPClient()
	}
	endpoint := strings.TrimRight(strings.TrimSpace(target.Endpoint), "/")
	pool := strings.TrimSpace(target.OctopusPool)
	if endpoint == "" || pool == "" {
		return errors.New("octopus endpoint and pool are required")
	}

	reqURL := fmt.Sprintf("%s/api/v1/pools/%s", endpoint, url.PathEscape(pool))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, http.NoBody)
	if err != nil {
		return fmt.Errorf("create octopus test request: %w", err)
	}
	req.Header.Set("X-API-Key", target.OctopusAPIKey)

	resp, err := httpClient.Do(req) //nolint:bodyclose // closed by httputil.DrainAndClose
	if err != nil {
		return fmt.Errorf("octopus test request failed: %w", err)
	}
	defer httputil.DrainAndClose(resp.Body, 0)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("octopus test returned HTTP %d: %s", resp.StatusCode, httputil.ReadErrorSnippet(resp.Body, maxErrorBodySnippet))
	}
	return nil
}

func uploadFileOctopus(ctx context.Context, target store.BackupTarget, localPath, remoteKey string, httpClient *http.Client) (int64, error) {
	if httpClient == nil {
		httpClient = defaultHTTPClient()
	}
	endpoint := strings.TrimRight(strings.TrimSpace(target.Endpoint), "/")
	pool := strings.TrimSpace(target.OctopusPool)
	if endpoint == "" || pool == "" {
		return 0, errors.New("octopus endpoint and pool are required")
	}

	f, err := os.Open(localPath)
	if err != nil {
		return 0, fmt.Errorf("open recording file: %w", err)
	}
	defer func() { _ = f.Close() }()

	stat, err := f.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat recording file: %w", err)
	}
	if stat.IsDir() {
		return 0, fmt.Errorf("recording path %q is a directory", localPath)
	}
	size := stat.Size()

	reqURL := fmt.Sprintf(
		"%s/api/v1/pools/%s/files?key=%s&content_type=video%%2Fmp4",
		endpoint,
		url.PathEscape(pool),
		url.QueryEscape(remoteKey),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, io.NopCloser(io.LimitReader(f, size)))
	if err != nil {
		return 0, fmt.Errorf("create octopus upload request: %w", err)
	}
	req.ContentLength = size
	req.Header.Set("X-API-Key", target.OctopusAPIKey)
	req.Header.Set("Content-Type", "video/mp4")

	resp, err := httpClient.Do(req) //nolint:bodyclose // closed by httputil.DrainAndClose
	if err != nil {
		return 0, fmt.Errorf("octopus upload failed: %w", err)
	}
	defer httputil.DrainAndClose(resp.Body, 0)

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusAccepted, http.StatusConflict:
		// 409 Conflict indicates the object key already exists in Octopus from a
		// previous completed upload, which is idempotent success for upload-only backups.
		return size, nil
	default:
		return 0, fmt.Errorf("octopus upload returned HTTP %d: %s", resp.StatusCode, httputil.ReadErrorSnippet(resp.Body, maxErrorBodySnippet))
	}
}
