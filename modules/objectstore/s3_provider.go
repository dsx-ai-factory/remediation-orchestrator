// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/metrics/smithyotelmetrics"
	"go.opentelemetry.io/otel"
)

type S3Client interface {
	HeadObject(ctx context.Context, params *s3.HeadObjectInput, optFuncs ...func(*s3.Options)) (*s3.HeadObjectOutput, error)
	GetObject(ctx context.Context, params *s3.GetObjectInput, optFuncs ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	ListObjectsV2(ctx context.Context, params *s3.ListObjectsV2Input, optFuncs ...func(*s3.Options)) (*s3.ListObjectsV2Output, error)
	PutObject(ctx context.Context, params *s3.PutObjectInput, optFuncs ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	CreateMultipartUpload(ctx context.Context, params *s3.CreateMultipartUploadInput, optFuncs ...func(*s3.Options)) (*s3.CreateMultipartUploadOutput, error)
	UploadPart(ctx context.Context, params *s3.UploadPartInput, optFuncs ...func(*s3.Options)) (*s3.UploadPartOutput, error)
	CompleteMultipartUpload(ctx context.Context, params *s3.CompleteMultipartUploadInput, optFuncs ...func(*s3.Options)) (*s3.CompleteMultipartUploadOutput, error)
	AbortMultipartUpload(ctx context.Context, params *s3.AbortMultipartUploadInput, optFuncs ...func(*s3.Options)) (*s3.AbortMultipartUploadOutput, error)
}

type PresignClient interface {
	PresignGetObject(ctx context.Context, params *s3.GetObjectInput, optFuncs ...func(*s3.PresignOptions)) (*v4.PresignedHTTPRequest, error)
	PresignPostObject(ctx context.Context, params *s3.PutObjectInput, optFuncs ...func(*s3.PresignPostOptions)) (*s3.PresignedPostRequest, error)
}

type s3ObjectStoreProvider struct {
	s3Client      S3Client
	presignClient PresignClient
}

func newS3ObjectStoreProvider(client S3Client, presignClient PresignClient) ObjectStoreProvider {
	return &s3ObjectStoreProvider{s3Client: client, presignClient: presignClient}
}

func newS3ObjectStoreProviderFromConfig(ctx context.Context, mc *ModuleConfig) (ObjectStoreProvider, error) {
	// Credentials belong to the module, so ambient AWS identities must not affect initialization.
	objectStoreCfg, err := config.LoadDefaultConfig(ctx, config.WithCredentialsProvider(aws.AnonymousCredentials{}))
	if err != nil {
		return nil, fmt.Errorf("failed to create object store config: %w", err)
	}

	s3Client := s3.NewFromConfig(objectStoreCfg, func(o *s3.Options) {
		// Export AWS SDK client metrics to our OTel provider.
		// https://github.com/aws/aws-sdk-go-v2/discussions/2810
		o.MeterProvider = smithyotelmetrics.Adapt(otel.GetMeterProvider())

		// Explicitly setting the base endpoint otherwise the sdk will try to use AWS S3 endpoint.
		o.BaseEndpoint = aws.String(mc.BaseEndpoint)

		// When we use custom base endpoints, the SDK fails to identify the region. In our case, we don't
		// really have a region to specify because the object store service is running in the same region
		// as Remediation Orchestrator is and we will ONLY be interacting with that object store service. Setting it to "auto".
		o.Region = "auto"
		if mc.Region != "" {
			// Set for stores that need a real region, such as NVIDIA Internal Object Store or AWS S3 with role_arn.
			o.Region = mc.Region
		}

		// By default, the sdk generates URL in virtual hosted style (e.g. http://<bucket_name>.<base_endpoint>)
		// but the object store doesn't support that. It supports path style (e.g. http://<base_endpoint>/<bucket_name>),
		// which was the default behavior in the past.
		o.UsePathStyle = true

		o.Credentials = s3CredentialsProvider(objectStoreCfg, mc)

		if mc.DisableIntegrityProtections {
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
			o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		}
	})

	return newS3ObjectStoreProvider(s3Client, s3.NewPresignClient(s3Client)), nil
}

func s3CredentialsProvider(cfg aws.Config, mc *ModuleConfig) aws.CredentialsProvider {
	if mc.WebIdentityTokenFile != "" {
		// Web identity authenticates with the JWT, independently of any process-wide AWS credentials.
		stsClient := sts.NewFromConfig(cfg, func(o *sts.Options) {
			o.Region = mc.Region
			o.Credentials = aws.AnonymousCredentials{}
		})
		return &webIdentityCredentialsCache{
			provider: stscreds.NewWebIdentityRoleProvider(stsClient, mc.RoleArn,
				stscreds.IdentityTokenFile(mc.WebIdentityTokenFile),
				func(o *stscreds.WebIdentityRoleOptions) {
					o.RoleSessionName = "nro-session"
					o.Duration = mc.WebIdentitySessionDuration
				},
			),
			now: time.Now,
		}
	}

	creds := credentials.NewStaticCredentialsProvider(mc.AccessKeyID, mc.SecretAccessKey, "")
	if mc.RoleArn == "" {
		return creds
	}
	stsClient := sts.NewFromConfig(cfg, func(o *sts.Options) {
		o.Region = mc.Region
		o.Credentials = creds
	})
	return aws.NewCredentialsCache(stscreds.NewAssumeRoleProvider(stsClient, mc.RoleArn, func(o *stscreds.AssumeRoleOptions) {
		o.RoleSessionName = "maestro-session"
	}))
}

func (p *s3ObjectStoreProvider) ObjectExists(ctx context.Context, bucketName, objectKey string) (bool, int64, error) {
	if bucketName == "" {
		return false, 0, errors.New("bucket name is required")
	}

	if objectKey == "" {
		return false, 0, errors.New("object key is required")
	}

	head, err := p.s3Client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(bucketName),
		Key:    aws.String(objectKey),
	})
	if err != nil {
		var notFoundError *types.NotFound
		if errors.As(err, &notFoundError) {
			return false, 0, nil
		}
		return false, 0, err
	}

	var size int64
	if head.ContentLength != nil {
		size = *head.ContentLength
	}

	return true, size, nil
}

// GetObjectReader retrieves an object from the specified bucket and returns an io.ReadCloser.
// If data and offset are provided, it will fetch only the specified byte range.
// Returns io.EOF if the requested range is invalid or beyond the object's size.
func (p *s3ObjectStoreProvider) GetObjectReader(ctx context.Context, bucketName string, objectKey string, data []byte, offset *uint) (io.ReadCloser, error) {
	if bucketName == "" {
		return nil, errors.New("bucket name is required")
	}

	if objectKey == "" {
		return nil, errors.New("object key is required")
	}

	var fileRange *string
	var start uint
	if len(data) != 0 {
		if offset != nil {
			start = *offset
		}
		end := start + uint(len(data)) - 1
		fileRange = aws.String(fmt.Sprintf("bytes=%d-%d", start, end))
	}

	getObjectInput := s3.GetObjectInput{
		Bucket: aws.String(bucketName),
		Key:    aws.String(objectKey),
		Range:  fileRange,
	}

	getObjectOutput, err := p.s3Client.GetObject(ctx, &getObjectInput)
	if err != nil {
		var apiError smithy.APIError
		if errors.As(err, &apiError) {
			if apiError.ErrorCode() == "InvalidRange" {
				return nil, io.EOF
			}
		}

		return nil, fmt.Errorf("error fetching object: %w", err)
	}

	return getObjectOutput.Body, nil
}

func (p *s3ObjectStoreProvider) GetObject(ctx context.Context, bucketName, objectKey string, data []byte, offset *uint) (int, error) {
	if len(data) == 0 {
		return 0, fmt.Errorf("buffer cannot be nil or empty")
	}

	reader, err := p.GetObjectReader(ctx, bucketName, objectKey, data, offset)
	if err == io.EOF {
		return 0, io.EOF
	}
	if err != nil {
		return 0, fmt.Errorf("error getting object reader: %w", err)
	}
	defer reader.Close()

	totalRead := 0
	for totalRead < len(data) {
		select {
		case <-ctx.Done():
			return totalRead, ctx.Err()
		default:
		}

		n, err := reader.Read(data[totalRead:])
		totalRead += n
		if err == io.EOF {
			return totalRead, nil
		}
		if err != nil {
			return totalRead, fmt.Errorf("error reading object: %w", err)
		}
		if n == 0 {
			return totalRead, fmt.Errorf("unexpected end of data without EOF")
		}
	}

	return totalRead, nil
}

func (p *s3ObjectStoreProvider) List(ctx context.Context, bucketName, prefix string) ([]string, error) {
	input := &s3.ListObjectsV2Input{
		Bucket: aws.String(bucketName),
		Prefix: aws.String(prefix),
	}

	output, err := p.s3Client.ListObjectsV2(ctx, input)
	if err != nil {
		return nil, fmt.Errorf("failed to list objects: %w", err)
	}

	var keys []string
	for _, obj := range output.Contents {
		keys = append(keys, *obj.Key)
	}

	return keys, nil
}

func (p *s3ObjectStoreProvider) Upload(ctx context.Context, bucketName, objectKey string, reader io.ReadCloser) error {
	if bucketName == "" {
		return errors.New("bucket name is required")
	}

	if objectKey == "" {
		return errors.New("object key is required")
	}

	defer reader.Close()

	createInput := &s3.CreateMultipartUploadInput{
		Bucket: aws.String(bucketName),
		Key:    aws.String(objectKey),
	}

	createOutput, err := p.s3Client.CreateMultipartUpload(ctx, createInput)
	if err != nil {
		return fmt.Errorf("failed to create multipart upload: %w", err)
	}

	uploadID := createOutput.UploadId
	defer func() {
		if err != nil {
			abortInput := &s3.AbortMultipartUploadInput{
				Bucket:   aws.String(bucketName),
				Key:      aws.String(objectKey),
				UploadId: uploadID,
			}
			_, abortErr := p.s3Client.AbortMultipartUpload(ctx, abortInput)
			if abortErr != nil {
				fmt.Printf("failed to abort multipart upload: %v\n", abortErr)
			}
		}
	}()

	buffer := make([]byte, 5*1024*1024)
	var parts []types.CompletedPart
	partNumber := int32(1)

	for {
		var n int
		n, err = io.ReadFull(reader, buffer)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return fmt.Errorf("error reading file: %w", err)
		}

		if n == 0 {
			break
		}

		partInput := &s3.UploadPartInput{
			Bucket:     aws.String(bucketName),
			Key:        aws.String(objectKey),
			PartNumber: aws.Int32(partNumber),
			UploadId:   uploadID,
			Body:       bytes.NewReader(buffer[:n]),
		}
		var partOutput *s3.UploadPartOutput
		partOutput, err = p.s3Client.UploadPart(ctx, partInput)
		if err != nil {
			return fmt.Errorf("failed to upload part %d: %w", partNumber, err)
		}

		parts = append(parts, types.CompletedPart{
			PartNumber: aws.Int32(partNumber),
			ETag:       partOutput.ETag,
		})

		partNumber++

		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
	}

	completeInput := &s3.CompleteMultipartUploadInput{
		Bucket:   aws.String(bucketName),
		Key:      aws.String(objectKey),
		UploadId: uploadID,
		MultipartUpload: &types.CompletedMultipartUpload{
			Parts: parts,
		},
	}

	_, err = p.s3Client.CompleteMultipartUpload(ctx, completeInput)
	if err != nil {
		return fmt.Errorf("failed to complete multipart upload: %w", err)
	}

	return nil
}

func (p *s3ObjectStoreProvider) CreateReadOnlyPresignedURL(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedRequest, error) {
	input := &s3.GetObjectInput{
		Bucket: aws.String(bucketName),
		Key:    aws.String(objectKey),
	}

	l.Info("creating read-only presigned URL", "input", input)
	r, err := presignWithWebIdentityRefresh(ctx, duration, func(ctx context.Context) (*v4.PresignedHTTPRequest, error) {
		return p.presignClient.PresignGetObject(ctx, input, func(options *s3.PresignOptions) {
			options.Expires = duration
			options.Presigner = s3ReadPresigner{signer: options.Presigner, duration: duration}
		})
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create presigned URL: %w", err)
	}

	return &PresignedRequest{
		URL:          r.URL,
		Method:       r.Method,
		SignedHeader: r.SignedHeader,
	}, nil
}

func (p *s3ObjectStoreProvider) CreateWritePresignedPost(ctx context.Context, bucketName, objectKey string, duration time.Duration, l *slog.Logger) (*PresignedPost, error) {
	input := &s3.PutObjectInput{
		Bucket: aws.String(bucketName),
		Key:    aws.String(objectKey),
	}

	l.Info("creating write presigned post")

	r, err := presignWithWebIdentityRefresh(ctx, duration, func(ctx context.Context) (*s3.PresignedPostRequest, error) {
		return p.presignClient.PresignPostObject(ctx, input, func(options *s3.PresignPostOptions) {
			options.Expires = duration
			options.PostPresigner = s3PostPresigner{signer: options.PostPresigner}
			options.Conditions = []interface{}{
				[]interface{}{"starts-with", "$key", objectKey},
			}
		})
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create presigned post: %w", err)
	}

	return &PresignedPost{
		URL:    r.URL,
		Fields: r.Values,
	}, nil
}

func presignWithWebIdentityRefresh[T any](ctx context.Context, duration time.Duration, presign func(context.Context) (T, error)) (T, error) {
	result, err := presign(ctx)
	var expiryErr *webIdentityPresignExpiryError
	if duration > maxWebIdentitySessionDuration || !errors.As(err, &expiryErr) {
		return result, err
	}
	refresh := &webIdentityPresignRefresh{rejectedExpiry: expiryErr.sessionExpires}
	return presign(context.WithValue(ctx, webIdentityPresignRefreshKey{}, refresh))
}

type s3ReadPresigner struct {
	signer   s3.HTTPPresignerV4
	duration time.Duration
}

func (p s3ReadPresigner) PresignHTTP(
	ctx context.Context, creds aws.Credentials, request *http.Request,
	payloadHash, service, region string, signingTime time.Time, opts ...func(*v4.SignerOptions),
) (string, http.Header, error) {
	if err := checkWebIdentityPresignExpiry(creds, signingTime.Add(p.duration)); err != nil {
		return "", nil, err
	}
	return p.signer.PresignHTTP(ctx, creds, request, payloadHash, service, region, signingTime, opts...)
}

type s3PostPresigner struct {
	signer s3.PresignPost
}

func (p s3PostPresigner) PresignPost(
	creds aws.Credentials, bucket, key, region, service string, signingTime time.Time,
	conditions []any, expiry time.Time, opts ...func(*v4.SignerOptions),
) (map[string]string, error) {
	if err := checkWebIdentityPresignExpiry(creds, expiry); err != nil {
		return nil, err
	}
	return p.signer.PresignPost(creds, bucket, key, region, service, signingTime, conditions, expiry, opts...)
}

var errWebIdentityPresignExpiry = errors.New("requested expiry exceeds the remaining S3 Web Identity session lifetime")

type webIdentityPresignExpiryError struct {
	sessionExpires time.Time
}

func (e *webIdentityPresignExpiryError) Error() string {
	return fmt.Sprintf("%s (session expires at %s)", errWebIdentityPresignExpiry, e.sessionExpires.UTC().Format(time.RFC3339))
}

func (e *webIdentityPresignExpiryError) Unwrap() error {
	return errWebIdentityPresignExpiry
}

func checkWebIdentityPresignExpiry(creds aws.Credentials, expiry time.Time) error {
	// S3 checks the lifetime of the session that signed the request, even after the SDK refreshes its credentials.
	if creds.Source == stscreds.WebIdentityProviderName && expiry.After(creds.Expires) {
		return &webIdentityPresignExpiryError{sessionExpires: creds.Expires}
	}
	return nil
}
