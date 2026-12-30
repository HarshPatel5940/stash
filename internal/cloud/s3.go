package cloud

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// S3Provider implements Provider interface for S3-compatible storage
type S3Provider struct {
	client     *s3.Client
	uploader   *manager.Uploader
	bucket     string
	basePrefix string
	prefix     string
	endpoint   string
	preset     string
}

// NewS3Provider creates a new S3 provider
func NewS3Provider(cfg Config) (*S3Provider, error) {
	ctx := context.Background()

	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		if cfg.Preset != "" {
			region = LookupPreset(cfg.Preset).DefaultRegion
		}
		if region == "" {
			region = "us-east-1"
		}
	}

	opts := []func(*config.LoadOptions) error{
		config.WithRegion(region),
	}
	if strings.TrimSpace(cfg.AccessKeyID) != "" && strings.TrimSpace(cfg.SecretAccessKey) != "" {
		opts = append(opts, config.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(
				strings.TrimSpace(cfg.AccessKeyID),
				strings.TrimSpace(cfg.SecretAccessKey),
				"",
			),
		))
	}

	awsCfg, err := config.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to load AWS config: %w", err)
	}

	// Create S3 client with optional custom endpoint
	var client *s3.Client
	if cfg.Endpoint != "" {
		client = s3.NewFromConfig(awsCfg, func(o *s3.Options) {
			o.BaseEndpoint = aws.String(cfg.Endpoint)
			o.UsePathStyle = true // Required for most S3-compatible services (R2, B2, MinIO)
		})
	} else {
		client = s3.NewFromConfig(awsCfg)
	}

	uploader := manager.NewUploader(client)

	return &S3Provider{
		client:     client,
		uploader:   uploader,
		bucket:     cfg.Bucket,
		basePrefix: strings.Trim(strings.TrimSpace(cfg.BasePrefix), "/"),
		prefix:     cfg.Prefix,
		endpoint:   cfg.Endpoint,
		preset:     cfg.Preset,
	}, nil
}

// GetName returns the provider name
func (p *S3Provider) GetName() string {
	if p.preset != "" {
		return LookupPreset(p.preset).Name
	}
	if p.endpoint != "" {
		return "S3-compatible"
	}
	return "AWS S3"
}

// TestConnection validates bucket access and listing permissions with a short timeout.
func (p *S3Provider) TestConnection(ctx context.Context) error {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
	}
	_, err := p.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket:  aws.String(p.bucket),
		Prefix:  aws.String(p.buildKey("")),
		MaxKeys: aws.Int32(1),
	})
	if err != nil {
		return fmt.Errorf("bucket %q connection test failed: %w", p.bucket, err)
	}
	return nil
}

// Upload uploads a local file to S3
func (p *S3Provider) Upload(localPath, remotePath string) error {
	file, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("failed to open file: %w", err)
	}
	defer file.Close()

	key := p.buildKey(remotePath)

	_, err = p.uploader.Upload(context.Background(), &s3.PutObjectInput{
		Bucket: aws.String(p.bucket),
		Key:    aws.String(key),
		Body:   file,
	})
	if err != nil {
		return fmt.Errorf("failed to upload to S3: %w", err)
	}

	return nil
}

// Download downloads a file from S3 to local path
func (p *S3Provider) Download(remotePath, localPath string) error {
	key := p.buildKey(remotePath)

	dir := filepath.Dir(localPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	file, err := os.Create(localPath)
	if err != nil {
		return fmt.Errorf("failed to create file: %w", err)
	}
	defer file.Close()

	downloader := manager.NewDownloader(p.client)
	_, err = downloader.Download(context.Background(), file, &s3.GetObjectInput{
		Bucket: aws.String(p.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		_ = os.Remove(localPath)
		return fmt.Errorf("failed to download from S3: %w", err)
	}

	return nil
}

// List lists all backups in the S3 bucket under prefix
func (p *S3Provider) List(prefix string) ([]BackupEntry, error) {
	fullPrefix := p.buildKey(prefix)

	var entries []BackupEntry

	paginator := s3.NewListObjectsV2Paginator(p.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(p.bucket),
		Prefix: aws.String(fullPrefix),
	})

	for paginator.HasMorePages() {
		page, err := paginator.NextPage(context.Background())
		if err != nil {
			return nil, fmt.Errorf("failed to list objects: %w", err)
		}

		for _, obj := range page.Contents {
			if obj.Key == nil || strings.HasSuffix(*obj.Key, "/") {
				continue
			}

			key := *obj.Key
			if !strings.HasSuffix(key, ".tar.gz") && !strings.HasSuffix(key, ".tar.gz.age") {
				continue
			}

			name := filepath.Base(key)
			var size int64
			if obj.Size != nil {
				size = *obj.Size
			}
			var mod time.Time
			if obj.LastModified != nil {
				mod = *obj.LastModified
			}
			entries = append(entries, BackupEntry{
				Name:         name,
				Key:          key,
				Size:         size,
				LastModified: mod,
			})
		}
	}

	return entries, nil
}

// ListMachines discovers per-Mac prefix folders in the bucket using S3 CommonPrefixes.
func (p *S3Provider) ListMachines(ctx context.Context) ([]string, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
	}
	base := strings.Trim(p.basePrefix, "/")
	if base != "" {
		base += "/"
	}
	out, err := p.client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket:    aws.String(p.bucket),
		Prefix:    aws.String(base),
		Delimiter: aws.String("/"),
	})
	if err != nil {
		return nil, err
	}
	var machines []string
	for _, cp := range out.CommonPrefixes {
		if cp.Prefix == nil {
			continue
		}
		trimmed := strings.TrimSuffix(strings.TrimPrefix(*cp.Prefix, base), "/")
		if trimmed != "" {
			machines = append(machines, trimmed)
		}
	}
	sort.Strings(machines)
	return machines, nil
}

// Prune removes the oldest remote backups exceeding keepCount. Never deletes stash-key.age.
func (p *S3Provider) Prune(keepCount int) ([]string, error) {
	if keepCount <= 0 {
		return nil, nil
	}
	entries, err := p.List("")
	if err != nil {
		return nil, err
	}
	if len(entries) <= keepCount {
		return nil, nil
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].LastModified.After(entries[j].LastModified)
	})
	var deleted []string
	for _, old := range entries[keepCount:] {
		if err := p.Delete(old.Name); err != nil {
			return deleted, err
		}
		deleted = append(deleted, old.Name)
	}
	return deleted, nil
}

// Delete deletes a file from S3
func (p *S3Provider) Delete(remotePath string) error {
	key := p.buildKey(remotePath)

	_, err := p.client.DeleteObject(context.Background(), &s3.DeleteObjectInput{
		Bucket: aws.String(p.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("failed to delete from S3: %w", err)
	}

	return nil
}

// Exists checks if a file exists in S3
func (p *S3Provider) Exists(remotePath string) (bool, error) {
	key := p.buildKey(remotePath)

	_, err := p.client.HeadObject(context.Background(), &s3.HeadObjectInput{
		Bucket: aws.String(p.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		if strings.Contains(err.Error(), "NotFound") || strings.Contains(err.Error(), "404") {
			return false, nil
		}
		return false, fmt.Errorf("failed to check S3 object: %w", err)
	}

	return true, nil
}

// buildKey constructs the full S3 key with optional prefix
func (p *S3Provider) buildKey(path string) string {
	cleanPrefix := strings.Trim(p.prefix, "/")
	cleanPath := strings.TrimPrefix(path, "/")
	if cleanPrefix == "" {
		return cleanPath
	}
	if cleanPath == "" {
		return cleanPrefix + "/"
	}
	return cleanPrefix + "/" + cleanPath
}
