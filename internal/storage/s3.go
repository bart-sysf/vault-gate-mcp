package storage

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/ratelimit"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
)

const (
	defaultPageSize   = 1000
	defaultMaxBackoff = 20 * time.Second
)

// S3 is a Storage backed by an S3-compatible API. It sends only
// ListObjectsV2, GetObject, HeadObject and PutObject.
type S3 struct {
	client   *s3.Client
	bucket   string
	pageSize int32
}

// S3Option adjusts NewS3.
type S3Option func(*s3Settings)

type s3Settings struct {
	pageSize   int32
	maxBackoff time.Duration
	httpClient *awshttp.BuildableClient
	checksums  aws.RequestChecksumCalculation
}

// WithPageSize sets the ListObjectsV2 page size (default 1000).
func WithPageSize(n int32) S3Option { return func(s *s3Settings) { s.pageSize = n } }

// WithMaxBackoff overrides the 20 s maximum retry backoff.
func WithMaxBackoff(d time.Duration) S3Option { return func(s *s3Settings) { s.maxBackoff = d } }

// WithHTTPClient replaces the HTTP client built from the configuration.
func WithHTTPClient(c *awshttp.BuildableClient) S3Option {
	return func(s *s3Settings) { s.httpClient = c }
}

// WithRequestChecksumCalculation overrides the WhenRequired request checksum
// mode. Only compatibility tests use it.
func WithRequestChecksumCalculation(m aws.RequestChecksumCalculation) S3Option {
	return func(s *s3Settings) { s.checksums = m }
}

// NewS3 builds an S3 client from cfg. It reads no shared AWS configuration
// files or environment variables.
func NewS3(cfg config.Storage, opts ...S3Option) (*S3, error) {
	if cfg.Endpoint == "" || cfg.Bucket == "" {
		return nil, errors.New("storage: endpoint and bucket are required")
	}
	set := s3Settings{
		pageSize:   defaultPageSize,
		maxBackoff: defaultMaxBackoff,
		checksums:  aws.RequestChecksumCalculationWhenRequired,
	}
	for _, o := range opts {
		o(&set)
	}
	if set.pageSize < 1 {
		return nil, errors.New("storage: page size must be positive")
	}
	httpClient := set.httpClient
	if httpClient == nil {
		insecure := cfg.TLSInsecureSkipVerify
		httpClient = awshttp.NewBuildableClient().
			WithTimeout(cfg.RequestTimeoutDuration).
			WithTransportOptions(func(t *http.Transport) {
				if t.TLSClientConfig == nil {
					t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
				}
				t.TLSClientConfig.InsecureSkipVerify = insecure // explicit operator choice (storage.tls_insecure_skip_verify)
			})
	}
	maxAttempts := cfg.MaxRetries + 1
	maxBackoff := set.maxBackoff
	retryer := retry.NewStandard(func(o *retry.StandardOptions) {
		o.MaxAttempts = maxAttempts
		o.MaxBackoff = maxBackoff
		o.RateLimiter = ratelimit.None
	})
	client := s3.New(s3.Options{
		Region:       cfg.Region,
		BaseEndpoint: aws.String(cfg.Endpoint),
		UsePathStyle: cfg.PathStyle,
		Credentials: aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(
			cfg.AccessKey.Value(), cfg.SecretKey.Value(), "")),
		HTTPClient:                 httpClient,
		Retryer:                    retryer,
		RequestChecksumCalculation: set.checksums,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return &S3{client: client, bucket: cfg.Bucket, pageSize: set.pageSize}, nil
}

// List implements Storage.
func (s *S3) List(ctx context.Context, prefix string, fn func(Object) error) error {
	p := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket:  aws.String(s.bucket),
		Prefix:  aws.String(prefix),
		MaxKeys: aws.Int32(s.pageSize),
	})
	var prevToken string
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("storage: list %q: %w", prefix, err)
		}
		// The paginator stops quietly on a truncated page without a token and
		// loops on a repeated one; either would be an incomplete listing.
		if aws.ToBool(page.IsTruncated) {
			token := aws.ToString(page.NextContinuationToken)
			if token == "" || token == prevToken {
				return fmt.Errorf("storage: list %q: backend returned broken pagination", prefix)
			}
			prevToken = token
		}
		for _, o := range page.Contents {
			obj := Object{
				Key:  aws.ToString(o.Key),
				Size: aws.ToInt64(o.Size),
				ETag: aws.ToString(o.ETag),
			}
			if o.LastModified != nil {
				obj.LastModified = o.LastModified.UTC()
			}
			if err := fn(obj); err != nil {
				return err
			}
		}
	}
	return nil
}

// Get implements Storage.
func (s *S3) Get(ctx context.Context, key string, maxBytes int64) ([]byte, ObjectInfo, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		return nil, ObjectInfo{}, wrapErr("get", key, err)
	}
	defer out.Body.Close()
	data, err := io.ReadAll(io.LimitReader(out.Body, maxBytes+1))
	if err != nil {
		return nil, ObjectInfo{}, fmt.Errorf("storage: get %q: %w", key, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, ObjectInfo{}, fmt.Errorf("storage: get %q: %w", key, ErrTooLarge)
	}
	info := ObjectInfo{
		Object: Object{
			Key:  key,
			Size: aws.ToInt64(out.ContentLength),
			ETag: aws.ToString(out.ETag),
		},
		ContentType: aws.ToString(out.ContentType),
		Metadata:    lowerKeys(out.Metadata),
	}
	if out.LastModified != nil {
		info.LastModified = out.LastModified.UTC()
	}
	return data, info, nil
}

// Head implements Storage.
func (s *S3) Head(ctx context.Context, key string) (ObjectInfo, error) {
	out, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		return ObjectInfo{}, wrapErr("head", key, err)
	}
	info := ObjectInfo{
		Object: Object{
			Key:  key,
			Size: aws.ToInt64(out.ContentLength),
			ETag: aws.ToString(out.ETag),
		},
		ContentType: aws.ToString(out.ContentType),
		Metadata:    lowerKeys(out.Metadata),
	}
	if out.LastModified != nil {
		info.LastModified = out.LastModified.UTC()
	}
	return info, nil
}

// Put implements Storage with a single-part PutObject.
func (s *S3) Put(ctx context.Context, key string, data []byte, opts PutOptions) (string, error) {
	in := &s3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(data),
		ContentLength: aws.Int64(int64(len(data))),
		Metadata:      opts.Metadata,
	}
	if opts.ContentType != "" {
		in.ContentType = aws.String(opts.ContentType)
	}
	if opts.IfNoneMatch {
		in.IfNoneMatch = aws.String("*")
	}
	if opts.IfMatch != "" {
		in.IfMatch = aws.String(opts.IfMatch)
	}
	// One attempt: a retried PUT after a lost response could hide whether
	// the first one was applied.
	out, err := s.client.PutObject(ctx, in, func(o *s3.Options) { o.RetryMaxAttempts = 1 })
	if err != nil {
		return "", putErr(key, err)
	}
	return aws.ToString(out.ETag), nil
}

// putErr maps a PutObject error by HTTP status, because S3-compatible
// backends vary in their error codes.
func putErr(key string, err error) error {
	var re *awshttp.ResponseError
	if errors.As(err, &re) {
		switch code := re.HTTPStatusCode(); code {
		case http.StatusPreconditionFailed:
			return fmt.Errorf("storage: put %q: %w", key, ErrPreconditionFailed)
		case http.StatusConflict:
			return fmt.Errorf("storage: put %q: %w", key, ErrConditionalConflict)
		case http.StatusNotFound:
			return fmt.Errorf("storage: put %q: %w", key, ErrNotFound)
		default:
			return fmt.Errorf("storage: put %q: %w", key, &StatusError{Code: code, Err: err})
		}
	}
	var nf *types.NotFound
	var nsk *types.NoSuchKey
	if errors.As(err, &nf) || errors.As(err, &nsk) {
		return fmt.Errorf("storage: put %q: %w", key, ErrNotFound)
	}
	return fmt.Errorf("storage: put %q: %w", key, err)
}

func wrapErr(op, key string, err error) error {
	var nf *types.NotFound
	var nsk *types.NoSuchKey
	var re *awshttp.ResponseError
	if errors.As(err, &nf) || errors.As(err, &nsk) || (errors.As(err, &re) && re.HTTPStatusCode() == http.StatusNotFound) {
		return fmt.Errorf("storage: %s %q: %w", op, key, ErrNotFound)
	}
	return fmt.Errorf("storage: %s %q: %w", op, key, err)
}

func lowerKeys(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[strings.ToLower(strings.TrimPrefix(strings.ToLower(k), "x-amz-meta-"))] = v
	}
	return out
}
