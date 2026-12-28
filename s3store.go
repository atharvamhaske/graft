package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

type objectStore struct {
	client  *s3.Client
	bucket  string
	timeout time.Duration
}

func openStore(ctx context.Context, bucket string) (*objectStore, error) {
	if strings.TrimSpace(bucket) == "" || strings.ContainsAny(bucket, "/\\") {
		return nil, errors.New("invalid S3 bucket name")
	}
	endpoint := os.Getenv("GRAFT_S3_ENDPOINT")
	if endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("invalid GRAFT_S3_ENDPOINT")
		}
		local := u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
		if u.Scheme != "https" && (!local || u.Scheme != "http") {
			return nil, errors.New("GRAFT_S3_ENDPOINT requires HTTPS except on loopback")
		}
	}
	timeout := 2 * time.Minute
	if value, ok := os.LookupEnv("GRAFT_S3_TIMEOUT"); ok {
		d, err := time.ParseDuration(value)
		if err != nil || d <= 0 {
			return nil, errors.New("GRAFT_S3_TIMEOUT must be a positive duration such as 2m")
		}
		timeout = d
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.Region == "" {
		return nil, errors.New("set AWS_REGION or configure a default AWS region")
	}

	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = nil
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
			o.UsePathStyle = true
		}
	})
	return &objectStore{client: client, bucket: bucket, timeout: timeout}, nil
}

func (s *objectStore) put(ctx context.Context, key string, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{Bucket: &s.bucket, Key: &key, Body: bytes.NewReader(data), IfNoneMatch: aws.String("*")})
	var response *smithyhttp.ResponseError
	if !errors.As(err, &response) || (response.HTTPStatusCode() != http.StatusPreconditionFailed && response.HTTPStatusCode() != http.StatusConflict) {
		return err
	}
	existing, err := s.get(ctx, key, int64(len(data)))
	if err != nil {
		return fmt.Errorf("verify existing object %q: %w", key, err)
	}
	if !bytes.Equal(existing, data) {
		return fmt.Errorf("object %q already exists with different contents", key)
	}
	return nil
}

func (s *objectStore) get(ctx context.Context, key string, maxBytes int64) ([]byte, error) {
	if maxBytes < 0 || maxBytes > maxDocument+sha256.Size {
		return nil, errors.New("invalid S3 object size limit")
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	obj, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &key})
	var missing *types.NoSuchKey
	if errors.As(err, &missing) {
		return nil, fmt.Errorf("%w: %s", os.ErrNotExist, key)
	}
	if err != nil {
		return nil, err
	}
	defer func() { reportCleanup(obj.Body.Close()) }()
	tooLarge := func() error { return fmt.Errorf("object %q exceeds %d bytes", key, maxBytes) }
	var data bytes.Buffer
	if n := obj.ContentLength; n != nil && *n > 0 {
		if *n > maxBytes {
			return nil, tooLarge()
		}
		// Leave room for ReadFrom's final EOF and checksum check.
		data.Grow(int(*n) + bytes.MinRead)
	}
	if _, err := data.ReadFrom(io.LimitReader(obj.Body, maxBytes+1)); err != nil {
		return nil, err
	}
	if int64(data.Len()) > maxBytes {
		return nil, tooLarge()
	}
	return data.Bytes(), nil
}
