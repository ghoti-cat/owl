// Package backup implements upload-only remote recording backup workers for
// S3-compatible object storage (via minio-go/v7) and Octopus tape archive pools.
package backup

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/ghoti-cat/owl/internal/store"
)

const (
	defaultS3MultipartThreshold = 64 << 20 // 64 MiB
	defaultS3PartSize           = 16 << 20 // 16 MiB
	minStandardS3PartSize       = 5 << 20  // 5 MiB S3 minimum non-final part size
	maxErrorBodySnippet         = 512
)

type s3UploadOptions struct {
	multipartThreshold int64
	partSize           int64
}

func (o s3UploadOptions) resolved() s3UploadOptions {
	if o.multipartThreshold <= 0 {
		o.multipartThreshold = defaultS3MultipartThreshold
	}
	if o.partSize <= 0 {
		o.partSize = defaultS3PartSize
	}
	return o
}

func parseS3Endpoint(raw string) (*url.URL, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	base, err := url.Parse(trimmed)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, fmt.Errorf("invalid s3 endpoint %q", raw)
	}
	if base.Path != "" || base.RawQuery != "" || base.Fragment != "" {
		return nil, fmt.Errorf("invalid s3 endpoint %q: path, query, and fragment are not supported", raw)
	}
	return base, nil
}

func s3BucketLookup(base *url.URL, bucket string, usePathStyle bool) minio.BucketLookupType {
	if usePathStyle || net.ParseIP(base.Hostname()) != nil {
		return minio.BucketLookupPath
	}
	if base.Scheme == "https" && strings.Contains(bucket, ".") {
		return minio.BucketLookupPath
	}
	return minio.BucketLookupDNS
}

func newS3Client(target store.BackupTarget, httpClient *http.Client, opts *s3UploadOptions) (*minio.Client, string, error) {
	base, err := parseS3Endpoint(target.Endpoint)
	if err != nil {
		return nil, "", err
	}
	bucket := strings.TrimSpace(target.S3Bucket)
	if bucket == "" {
		return nil, "", errors.New("s3 bucket is required")
	}

	region := strings.TrimSpace(target.S3Region)
	if region == "" {
		region = "us-east-1"
	}

	lookup := s3BucketLookup(base, bucket, target.S3UsePathStyle)

	if httpClient == nil {
		httpClient = defaultHTTPClient()
	}
	transport := httpClient.Transport
	if transport == nil {
		transport = defaultHTTPClient().Transport
	}

	minioOpts := &minio.Options{
		Creds:        credentials.NewStaticV4(target.S3AccessKey, target.S3SecretKey, ""),
		Secure:       base.Scheme == "https",
		Transport:    transport,
		Region:       region,
		BucketLookup: lookup,
		MaxRetries:   1,
	}
	if opts != nil && opts.partSize > 0 && opts.partSize < minStandardS3PartSize {
		minioOpts.UploadLimits = &minio.UploadLimits{MinPartSize: opts.partSize}
	}

	client, err := minio.New(base.Host, minioOpts)
	if err != nil {
		return nil, "", fmt.Errorf("create s3 client: %w", err)
	}
	return client, bucket, nil
}

// TestS3Target verifies connectivity and bucket access using a signed
// BucketExists (HEAD) request.
func TestS3Target(ctx context.Context, target store.BackupTarget, httpClient *http.Client) error {
	client, bucket, err := newS3Client(target, httpClient, nil)
	if err != nil {
		return err
	}
	exists, err := client.BucketExists(ctx, bucket)
	if err != nil {
		return fmt.Errorf("s3 test failed: %w", err)
	}
	if !exists {
		return fmt.Errorf("s3 bucket %q does not exist", bucket)
	}
	return nil
}

func uploadFileS3(ctx context.Context, target store.BackupTarget, localPath, remoteKey string, httpClient *http.Client, opts s3UploadOptions) (int64, error) {
	opts = opts.resolved()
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

	client, bucket, err := newS3Client(target, httpClient, &opts)
	if err != nil {
		return 0, err
	}

	cleanKey := strings.TrimLeft(remoteKey, "/")
	_, err = client.PutObject(ctx, bucket, cleanKey, f, size, minio.PutObjectOptions{
		ContentType:      "video/mp4",
		PartSize:         uint64(opts.partSize),
		DisableMultipart: size <= opts.multipartThreshold,
	})
	if err != nil {
		return 0, fmt.Errorf("s3 upload failed: %w", err)
	}
	return size, nil
}
