package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/drama-generator/backend/infrastructure/storage"
	"github.com/drama-generator/backend/pkg/config"
	"github.com/spf13/viper"
)

type job struct {
	path string
	rel  string
}

func main() {
	var configPath string
	var storagePath string
	var workers int
	var dryRun bool

	flag.StringVar(&configPath, "config", "", "config file path (optional)")
	flag.StringVar(&storagePath, "storage-path", "", "local storage path (optional)")
	flag.IntVar(&workers, "workers", runtime.NumCPU(), "concurrent workers")
	flag.BoolVar(&dryRun, "dry-run", false, "scan only, do not upload")
	flag.Parse()

	cfg, err := loadConfig(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to load config: %v\n", err)
		os.Exit(1)
	}

	if storagePath == "" {
		storagePath = cfg.Storage.LocalPath
	}

	if storagePath == "" {
		fmt.Fprintln(os.Stderr, "storage path is empty")
		os.Exit(1)
	}

	info, err := os.Stat(storagePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "storage path not accessible: %v\n", err)
		os.Exit(1)
	}
	if !info.IsDir() {
		fmt.Fprintf(os.Stderr, "storage path is not a directory: %s\n", storagePath)
		os.Exit(1)
	}

	if workers < 1 {
		workers = 1
	}

	if cfg.Storage.TOS.Endpoint == "" || cfg.Storage.TOS.Region == "" ||
		cfg.Storage.TOS.Bucket == "" || cfg.Storage.TOS.AccessKey == "" || cfg.Storage.TOS.SecretKey == "" {
		fmt.Fprintln(os.Stderr, "tos config incomplete")
		os.Exit(1)
	}

	cloud, err := storage.NewTOSStorage(cfg.Storage.TOS)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to init tos client: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("backfill start: storage=%s bucket=%s prefix=%s workers=%d dry_run=%v\n",
		storagePath, cfg.Storage.TOS.Bucket, cfg.Storage.TOS.Prefix, workers, dryRun)

	start := time.Now()

	jobs := make(chan job, workers*2)
	var total int64
	var uploaded int64
	var skipped int64
	var failed int64

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				if dryRun {
					atomic.AddInt64(&skipped, 1)
					continue
				}

				contentType := mime.TypeByExtension(filepath.Ext(j.path))
				if contentType == "" {
					contentType = "application/octet-stream"
				}

				_, uploadedNow, err := cloud.EnsureObject(context.Background(), j.path, j.rel, contentType)
				if err != nil {
					atomic.AddInt64(&failed, 1)
					fmt.Fprintf(os.Stderr, "upload failed: %s (%v)\n", j.path, err)
					continue
				}
				if uploadedNow {
					atomic.AddInt64(&uploaded, 1)
				} else {
					atomic.AddInt64(&skipped, 1)
				}
			}
		}()
	}

	walkErr := filepath.WalkDir(storagePath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}

		rel, err := filepath.Rel(storagePath, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		atomic.AddInt64(&total, 1)
		jobs <- job{path: path, rel: rel}
		return nil
	})

	close(jobs)
	wg.Wait()

	if walkErr != nil {
		fmt.Fprintf(os.Stderr, "scan failed: %v\n", walkErr)
		os.Exit(1)
	}

	fmt.Printf("backfill done: total=%d uploaded=%d skipped=%d failed=%d duration=%s\n",
		total, uploaded, skipped, failed, time.Since(start).Round(time.Second))

	if failed > 0 {
		os.Exit(1)
	}
}

func loadConfig(configPath string) (*config.Config, error) {
	if configPath == "" {
		return config.LoadConfig()
	}

	v := viper.New()
	v.SetConfigFile(configPath)
	v.AutomaticEnv()
	if err := v.ReadInConfig(); err != nil {
		return nil, err
	}

	var cfg config.Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}
