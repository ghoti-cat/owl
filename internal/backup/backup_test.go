package backup

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/store"
)

type testCompleteMultipartUpload struct {
	Parts []struct {
		PartNumber int    `xml:"PartNumber"`
		ETag       string `xml:"ETag"`
	} `xml:"Part"`
}

func verifySigV4(t *testing.T, r *http.Request, target store.BackupTarget) {
	t.Helper()
	gotAuth := r.Header.Get("Authorization")
	if !strings.HasPrefix(gotAuth, "AWS4-HMAC-SHA256 ") {
		t.Fatalf("missing AWS4-HMAC-SHA256 Authorization header, got %q", gotAuth)
	}
	amzDate := r.Header.Get("X-Amz-Date")
	ts, err := time.Parse("20060102T150405Z", amzDate)
	if err != nil {
		t.Fatalf("invalid X-Amz-Date %q: %v", amzDate, err)
	}
	region := target.S3Region
	if region == "" {
		region = "us-east-1"
	}
	wantCred := fmt.Sprintf("Credential=%s/%s/%s/s3/aws4_request", target.S3AccessKey, ts.Format("20060102"), region)
	if !strings.Contains(gotAuth, wantCred) {
		t.Fatalf("Authorization missing %q: %s", wantCred, gotAuth)
	}
	if !strings.Contains(gotAuth, "SignedHeaders=") || !strings.Contains(gotAuth, "Signature=") {
		t.Fatalf("Authorization missing SignedHeaders or Signature: %s", gotAuth)
	}
}

func readS3RequestBody(r *http.Request) ([]byte, error) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	if r.Header.Get("X-Amz-Content-Sha256") != "STREAMING-AWS4-HMAC-SHA256-PAYLOAD" {
		return raw, nil
	}
	var out bytes.Buffer
	rest := raw
	for len(rest) > 0 {
		lineEnd := bytes.Index(rest, []byte("\r\n"))
		if lineEnd < 0 {
			return nil, fmt.Errorf("malformed aws-chunked header")
		}
		sizeHex, _, _ := strings.Cut(string(rest[:lineEnd]), ";")
		chunkSize, err := strconv.ParseInt(strings.TrimSpace(sizeHex), 16, 64)
		if err != nil {
			return nil, fmt.Errorf("parse aws-chunked size %q: %w", sizeHex, err)
		}
		rest = rest[lineEnd+2:]
		if chunkSize == 0 {
			break
		}
		if int64(len(rest)) < chunkSize+2 {
			return nil, fmt.Errorf("truncated aws-chunked payload")
		}
		out.Write(rest[:chunkSize])
		rest = rest[chunkSize+2:]
	}
	return out.Bytes(), nil
}

func TestS3SinglePartAndTestTarget(t *testing.T) {
	payload := bytes.Repeat([]byte("owl-fmp4-segment-data-"), 4096)
	segPath := filepath.Join(t.TempDir(), "seg.mp4")
	if err := os.WriteFile(segPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		mu          sync.Mutex
		gotPut      []byte
		gotPath     string
		gotCT       string
		headChecked bool
		target      store.BackupTarget
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := readS3RequestBody(r)
		if err != nil {
			t.Errorf("read body: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		verifySigV4(t, r, target)

		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodHead:
			if r.URL.Path == "/missing-bucket" || r.URL.Path == "/missing-bucket/" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if r.URL.Path != "/nvr-bucket" && r.URL.Path != "/nvr-bucket/" {
				t.Errorf("unexpected HEAD path: %q", r.URL.Path)
			}
			headChecked = true
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			gotPath = r.URL.Path
			gotCT = r.Header.Get("Content-Type")
			gotPut = body
			w.Header().Set("ETag", `"single-etag"`)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	target = store.BackupTarget{
		Name:           "MinIO Local",
		Type:           store.BackupTypeS3,
		Endpoint:       srv.URL,
		Prefix:         "owl",
		S3Region:       "us-west-2",
		S3Bucket:       "nvr-bucket",
		S3AccessKey:    "AKIAEXAMPLE",
		S3SecretKey:    "secret-key-example",
		S3UsePathStyle: true,
	}

	ctx := context.Background()
	if err := TestS3Target(ctx, target, srv.Client()); err != nil {
		t.Fatalf("TestS3Target failed: %v", err)
	}
	mu.Lock()
	if !headChecked {
		mu.Unlock()
		t.Fatal("expected HEAD bucket existence probe")
	}
	mu.Unlock()

	missingTarget := target
	missingTarget.S3Bucket = "missing-bucket"
	if err := TestS3Target(ctx, missingTarget, srv.Client()); err == nil {
		t.Fatal("expected error for missing S3 bucket")
	}

	n, err := uploadFileS3(ctx, target, segPath, "owl/front-door/2026-07-10/seg.mp4", srv.Client(), s3UploadOptions{})
	if err != nil {
		t.Fatalf("uploadFileS3 single-part failed: %v", err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("uploaded bytes = %d, want %d", n, len(payload))
	}
	mu.Lock()
	defer mu.Unlock()
	if gotPath != "/nvr-bucket/owl/front-door/2026-07-10/seg.mp4" {
		t.Fatalf("unexpected PUT path: %q", gotPath)
	}
	if gotCT != "video/mp4" {
		t.Fatalf("unexpected Content-Type: %q", gotCT)
	}
	if !bytes.Equal(gotPut, payload) {
		t.Fatal("uploaded payload mismatch")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestS3VirtualHostedURLBuilder(t *testing.T) {
	segPath := filepath.Join(t.TempDir(), "seg.mp4")
	if err := os.WriteFile(segPath, []byte("small-payload"), 0o600); err != nil {
		t.Fatal(err)
	}

	var gotHost, gotEscapedPath string
	mockClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotHost = r.URL.Host
			gotEscapedPath = r.URL.EscapedPath()
			if r.Body != nil {
				_, _ = io.Copy(io.Discard, r.Body)
				_ = r.Body.Close()
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Etag": []string{`"vh-etag"`}},
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    r,
			}, nil
		}),
	}

	cases := []struct {
		name           string
		endpoint       string
		bucket         string
		usePathStyle   bool
		wantHostPrefix string
		wantHostSuffix string
		wantPath       string
	}{
		{
			name:           "aws_virtual_hosted",
			endpoint:       "https://s3.us-east-1.amazonaws.com",
			bucket:         "my-owl-bucket",
			usePathStyle:   false,
			wantHostPrefix: "my-owl-bucket.",
			wantHostSuffix: ".us-east-1.amazonaws.com",
			wantPath:       "/owl/cam%201/2026-07-10/seg.mp4",
		},
		{
			name:           "non_aws_custom_virtual_hosted",
			endpoint:       "https://s3.custom-cloud.test",
			bucket:         "my-owl-bucket",
			usePathStyle:   false,
			wantHostPrefix: "my-owl-bucket.s3.custom-cloud.test",
			wantHostSuffix: "my-owl-bucket.s3.custom-cloud.test",
			wantPath:       "/owl/cam%201/2026-07-10/seg.mp4",
		},
		{
			name:           "ip_endpoint_uses_path_style",
			endpoint:       "http://192.0.2.10:9000",
			bucket:         "my-owl-bucket",
			usePathStyle:   false,
			wantHostPrefix: "192.0.2.10:9000",
			wantHostSuffix: "192.0.2.10:9000",
			wantPath:       "/my-owl-bucket/owl/cam%201/2026-07-10/seg.mp4",
		},
		{
			name:           "https_dotted_bucket_uses_path_style",
			endpoint:       "https://s3.example.invalid",
			bucket:         "my.dot.bucket",
			usePathStyle:   false,
			wantHostPrefix: "s3.example.invalid",
			wantHostSuffix: "s3.example.invalid",
			wantPath:       "/my.dot.bucket/owl/cam%201/2026-07-10/seg.mp4",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotHost, gotEscapedPath = "", ""
			target := store.BackupTarget{
				Endpoint:       tc.endpoint,
				S3Region:       "us-east-1",
				S3Bucket:       tc.bucket,
				S3AccessKey:    "AKIAEXAMPLE",
				S3SecretKey:    "secret",
				S3UsePathStyle: tc.usePathStyle,
			}
			if _, err := uploadFileS3(context.Background(), target, segPath, "owl/cam 1/2026-07-10/seg.mp4", mockClient, s3UploadOptions{}); err != nil {
				t.Fatalf("uploadFileS3: %v", err)
			}
			if !strings.HasPrefix(gotHost, tc.wantHostPrefix) || !strings.HasSuffix(gotHost, tc.wantHostSuffix) {
				t.Fatalf("unexpected host: %q (want prefix=%q suffix=%q)", gotHost, tc.wantHostPrefix, tc.wantHostSuffix)
			}
			if gotEscapedPath != tc.wantPath {
				t.Fatalf("unexpected encoded path: %q, want %q", gotEscapedPath, tc.wantPath)
			}
		})
	}

	// Endpoints with non-empty path, query, or fragment must be rejected rather than silently truncated.
	for _, bad := range []string{
		"https://proxy.example.invalid/s3",
		"https://s3.example.invalid?foo=bar",
		"https://s3.example.invalid#frag",
	} {
		target := store.BackupTarget{
			Endpoint:    bad,
			S3Bucket:    "my-owl-bucket",
			S3AccessKey: "AKIAEXAMPLE",
			S3SecretKey: "secret",
		}
		if err := TestS3Target(context.Background(), target, mockClient); err == nil {
			t.Fatalf("expected error for endpoint with path/query/fragment: %q", bad)
		}
	}
}

func TestS3MultipartUploadAndAbort(t *testing.T) {
	// 250 KiB payload with 100 KiB threshold and 100 KiB part size => 3 parts (100K, 100K, 50K).
	payload := make([]byte, 250*1024)
	for i := range payload {
		payload[i] = byte((i*31 + 7) & 0xff)
	}
	segPath := filepath.Join(t.TempDir(), "large.mp4")
	if err := os.WriteFile(segPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		mu          sync.Mutex
		parts       = map[int][]byte{}
		completed   bool
		aborted     bool
		failPartTwo atomic.Bool
		target      store.BackupTarget
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := readS3RequestBody(r)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		verifySigV4(t, r, target)

		q := r.URL.Query()
		mu.Lock()
		defer mu.Unlock()

		switch {
		case r.Method == http.MethodPost && q.Has("uploads"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<InitiateMultipartUploadResult><Bucket>archive</Bucket><Key>owl/cam/2026-07-10/large.mp4</Key><UploadId>up-123</UploadId></InitiateMultipartUploadResult>`))
		case r.Method == http.MethodPut && q.Get("uploadId") == "up-123":
			pn, _ := strconv.Atoi(q.Get("partNumber"))
			if pn == 2 && failPartTwo.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("injected part 2 error"))
				return
			}
			parts[pn] = body
			w.Header().Set("ETag", fmt.Sprintf(`"etag-%d"`, pn))
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && q.Get("uploadId") == "up-123":
			var req testCompleteMultipartUpload
			if err := xml.Unmarshal(body, &req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if len(req.Parts) != 3 {
				t.Errorf("expected 3 completed parts, got %d", len(req.Parts))
			}
			completed = true
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<CompleteMultipartUploadResult><Bucket>archive</Bucket><Key>owl/cam/2026-07-10/large.mp4</Key><ETag>"final"</ETag></CompleteMultipartUploadResult>`))
		case r.Method == http.MethodDelete && q.Get("uploadId") == "up-123":
			aborted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	target = store.BackupTarget{
		Name:           "Multipart S3",
		Type:           store.BackupTypeS3,
		Endpoint:       srv.URL,
		S3Region:       "eu-central-1",
		S3Bucket:       "archive",
		S3AccessKey:    "ACCESS",
		S3SecretKey:    "SECRET",
		S3UsePathStyle: true,
	}

	opts := s3UploadOptions{
		multipartThreshold: 100 * 1024,
		partSize:           100 * 1024,
	}
	ctx := context.Background()
	n, err := uploadFileS3(ctx, target, segPath, "owl/cam/2026-07-10/large.mp4", srv.Client(), opts)
	if err != nil {
		t.Fatalf("multipart upload failed: %v", err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("uploaded bytes = %d, want %d", n, len(payload))
	}

	mu.Lock()
	if !completed || len(parts) != 3 {
		mu.Unlock()
		t.Fatalf("expected completed=true with 3 parts, got completed=%v parts=%d", completed, len(parts))
	}
	var assembled []byte
	for i := 1; i <= 3; i++ {
		assembled = append(assembled, parts[i]...)
	}
	mu.Unlock()
	if !bytes.Equal(assembled, payload) {
		t.Fatal("reassembled multipart payload mismatch")
	}

	// Failure on part 2 must abort the multipart upload.
	failPartTwo.Store(true)
	if _, err := uploadFileS3(ctx, target, segPath, "owl/cam/2026-07-10/large.mp4", srv.Client(), opts); err == nil {
		t.Fatal("expected error when part 2 fails")
	}
	mu.Lock()
	wasAborted := aborted
	mu.Unlock()
	if !wasAborted {
		t.Fatal("expected DELETE abort multipart upload after part 2 failure")
	}
}

func TestOctopusUploadIdempotentConflictAndTestTarget(t *testing.T) {
	payload := []byte("octopus-archive-segment-payload-12345")
	segPath := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(segPath, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	var (
		mu          sync.Mutex
		seenKeys    = map[string][]byte{}
		gotAPIKey   string
		gotCT       string
		gotQueryCT  string
		poolChecked bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		gotAPIKey = r.Header.Get("X-API-Key")
		if gotAPIKey != "oct_valid_key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/pools/cctv-lto" {
			poolChecked = true
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"name":"cctv-lto"}`))
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/pools/cctv-lto/files" {
			key := r.URL.Query().Get("key")
			gotQueryCT = r.URL.Query().Get("content_type")
			gotCT = r.Header.Get("Content-Type")
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			if _, exists := seenKeys[key]; exists {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":"already exists"}`))
				return
			}
			seenKeys[key] = body
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"task":{"id":"t1"}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	target := store.BackupTarget{
		Name:          "Tape Pool",
		Type:          store.BackupTypeOctopus,
		Endpoint:      srv.URL,
		OctopusPool:   "cctv-lto",
		OctopusAPIKey: "oct_valid_key",
	}

	ctx := context.Background()
	if err := TestOctopusTarget(ctx, target, srv.Client()); err != nil {
		t.Fatalf("TestOctopusTarget failed: %v", err)
	}
	if !poolChecked {
		t.Fatal("expected GET /api/v1/pools/cctv-lto")
	}

	// First upload returns 202 Accepted.
	key := "owl/porch/2026-07-10/clip.mp4"
	n, err := uploadFileOctopus(ctx, target, segPath, key, srv.Client())
	if err != nil || n != int64(len(payload)) {
		t.Fatalf("first uploadFileOctopus: n=%d err=%v", n, err)
	}
	if gotCT != "video/mp4" || gotQueryCT != "video/mp4" {
		t.Fatalf("unexpected content-type header=%q query=%q", gotCT, gotQueryCT)
	}
	if !bytes.Equal(seenKeys[key], payload) {
		t.Fatal("uploaded payload mismatch")
	}

	// Second upload hits 409 Conflict and MUST succeed idempotently.
	n2, err := uploadFileOctopus(ctx, target, segPath, key, srv.Client())
	if err != nil || n2 != int64(len(payload)) {
		t.Fatalf("409 Conflict should be treated as idempotent success, got n=%d err=%v", n2, err)
	}

	// Bad API key fails TestOctopusTarget.
	badTarget := target
	badTarget.OctopusAPIKey = "wrong"
	if err := TestOctopusTarget(ctx, badTarget, srv.Client()); err == nil {
		t.Fatal("expected error for invalid Octopus API key")
	}
}

func TestManagerWorkerPoolRetriesAndMissingFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "owl.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	// Flaky Octopus mock: fails attempt 1 with 503, succeeds attempt 2 with 202.
	var octAttempts atomic.Int32
	octSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		if octAttempts.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("busy"))
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer octSrv.Close()

	octTarget, err := st.CreateBackupTarget(ctx, store.BackupTargetInput{
		Name:          "Flaky Octopus",
		Type:          store.BackupTypeOctopus,
		Endpoint:      octSrv.URL,
		OctopusPool:   "archive",
		OctopusAPIKey: "oct_key",
	})
	if err != nil {
		t.Fatal(err)
	}

	cam, err := st.CreateCamera(ctx, store.CameraInput{
		Name:     "Lobby",
		Protocol: store.ProtocolRTSP,
		Mode:     store.ModeContinuous,
	})
	if err != nil {
		t.Fatal(err)
	}

	goodPath := filepath.Join(dir, "good.mp4")
	if err := os.WriteFile(goodPath, []byte("segment-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingPath := filepath.Join(dir, "already-pruned.mp4")

	recGood, err := st.CreateRecordingSegment(ctx, store.Recording{
		CameraID:  cam.ID,
		Path:      goodPath,
		Status:    store.RecordingCompleted,
		SizeBytes: 13,
	})
	if err != nil {
		t.Fatal(err)
	}
	recMissing, err := st.CreateRecordingSegment(ctx, store.Recording{
		CameraID:  cam.ID,
		Path:      missingPath,
		Status:    store.RecordingCompleted,
		SizeBytes: 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(st, Options{
		WorkerConcurrency: 2,
		PollInterval:      25 * time.Millisecond,
		MaxAttempts:       3,
		BaseRetryDelay:    25 * time.Millisecond,
		HTTPClient:        octSrv.Client(),
	})

	if err := mgr.TestTarget(ctx, octTarget); err != nil {
		t.Fatalf("mgr.TestTarget failed: %v", err)
	}
	if err := mgr.TestTarget(ctx, store.BackupTarget{Type: "ftp"}); err == nil {
		t.Fatal("expected error for unsupported target type")
	}

	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("mgr.Start: %v", err)
	}
	defer mgr.Close()

	if n, err := mgr.EnqueueRecording(ctx, recGood.ID); err != nil || n != 1 {
		t.Fatalf("EnqueueRecording good: n=%d err=%v", n, err)
	}
	if n, err := mgr.EnqueueRecording(ctx, recMissing.ID); err != nil || n != 1 {
		t.Fatalf("EnqueueRecording missing: n=%d err=%v", n, err)
	}

	// Poll until recGood succeeds (after 1 retry) and recMissing fails cleanly.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sum, err := st.GetBackupSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if sum.Succeeded == 1 && sum.Failed == 1 && sum.Pending == 0 && sum.Uploading == 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	sum, err := st.GetBackupSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Succeeded != 1 || sum.Failed != 1 || sum.UploadedBytes != 13 {
		t.Fatalf("unexpected final backup summary: %+v", sum)
	}
	if octAttempts.Load() != 2 {
		t.Fatalf("expected exactly 2 upload attempts for good segment (1 fail + 1 retry), got %d", octAttempts.Load())
	}

	failedJobs, _, err := st.ListBackupJobs(ctx, store.BackupJobFilter{RecordingID: recMissing.ID})
	if err != nil || len(failedJobs) != 1 {
		t.Fatalf("ListBackupJobs missing: %+v err=%v", failedJobs, err)
	}
	if failedJobs[0].Status != store.BackupStatusFailed || failedJobs[0].NextAttemptAt != nil || !strings.Contains(failedJobs[0].LastError, "pruned") {
		t.Fatalf("missing local file should fail permanently without retry: %+v", failedJobs[0])
	}
}
