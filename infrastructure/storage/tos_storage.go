package storage

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/drama-generator/backend/pkg/config"
	"github.com/volcengine/ve-tos-golang-sdk/v2/tos"
	"github.com/volcengine/ve-tos-golang-sdk/v2/tos/enum"
)

type TOSStorage struct {
	client         *tos.ClientV2
	bucket         string
	prefix         string
	presignExpires time.Duration
}

func NewTOSStorage(cfg config.TOSConfig) (*TOSStorage, error) {
	if cfg.Endpoint == "" || cfg.Region == "" || cfg.Bucket == "" || cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("tos config incomplete")
	}

	cred := tos.NewStaticCredentials(cfg.AccessKey, cfg.SecretKey)
	if cfg.SecurityToken != "" {
		cred.WithSecurityToken(cfg.SecurityToken)
	}

	client, err := tos.NewClientV2(
		cfg.Endpoint,
		tos.WithRegion(cfg.Region),
		tos.WithCredentials(cred),
	)
	if err != nil {
		return nil, err
	}

	expires := time.Duration(cfg.PresignExpires) * time.Second
	if expires <= 0 {
		expires = time.Hour
	}
	if expires > 7*24*time.Hour {
		expires = 7 * 24 * time.Hour
	}

	return &TOSStorage{
		client:         client,
		bucket:         cfg.Bucket,
		prefix:         strings.Trim(cfg.Prefix, "/"),
		presignExpires: expires,
	}, nil
}

func (s *TOSStorage) ObjectKeyFromRelativePath(relPath string) string {
	key := filepath.ToSlash(strings.TrimLeft(relPath, "/"))
	if s.prefix == "" {
		return key
	}
	return s.prefix + "/" + key
}

func (s *TOSStorage) UploadFile(ctx context.Context, localPath, relativePath, contentType string) (string, error) {
	if s == nil {
		return "", fmt.Errorf("tos storage not configured")
	}

	key := s.ObjectKeyFromRelativePath(relativePath)
	input := &tos.PutObjectFromFileInput{
		PutObjectBasicInput: tos.PutObjectBasicInput{
			Bucket:      s.bucket,
			Key:         key,
			ContentType: contentType,
		},
		FilePath: localPath,
	}

	if _, err := s.client.PutObjectFromFile(ctx, input); err != nil {
		return "", err
	}

	return key, nil
}

func (s *TOSStorage) PresignURL(key string, expires time.Duration) (string, error) {
	if s == nil {
		return "", fmt.Errorf("tos storage not configured")
	}
	if key == "" {
		return "", fmt.Errorf("object key is empty")
	}

	ttl := expires
	if ttl <= 0 {
		ttl = s.presignExpires
	}

	out, err := s.client.PreSignedURL(&tos.PreSignedURLInput{
		HTTPMethod: enum.HttpMethodGet,
		Bucket:     s.bucket,
		Key:        key,
		Expires:    int64(ttl.Seconds()),
	})
	if err != nil {
		return "", err
	}

	return out.SignedUrl, nil
}

func (s *TOSStorage) EnsureObject(ctx context.Context, localPath, relativePath, contentType string) (string, bool, error) {
	if s == nil {
		return "", false, fmt.Errorf("tos storage not configured")
	}

	key := s.ObjectKeyFromRelativePath(relativePath)
	if key == "" {
		return "", false, fmt.Errorf("object key is empty")
	}

	if _, err := s.client.HeadObjectV2(ctx, &tos.HeadObjectV2Input{
		Bucket: s.bucket,
		Key:    key,
	}); err == nil {
		return key, false, nil
	} else if status := tos.StatusCode(err); status != http.StatusNotFound && status != 0 {
		return key, false, err
	}

	if localPath == "" {
		return key, false, fmt.Errorf("local path is empty")
	}

	input := &tos.PutObjectFromFileInput{
		PutObjectBasicInput: tos.PutObjectBasicInput{
			Bucket:      s.bucket,
			Key:         key,
			ContentType: contentType,
		},
		FilePath: localPath,
	}

	if _, err := s.client.PutObjectFromFile(ctx, input); err != nil {
		return key, false, err
	}

	return key, true, nil
}
