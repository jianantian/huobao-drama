package main

import (
	"context"
	"flag"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/drama-generator/backend/domain/models"
	"github.com/drama-generator/backend/infrastructure/database"
	"github.com/drama-generator/backend/infrastructure/storage"
	"github.com/drama-generator/backend/pkg/config"
	"github.com/spf13/viper"
	"gorm.io/gorm"
)

type options struct {
	configPath  string
	dbPath      string
	storagePath string
	batchSize   int
	dryRun      bool
	ensure      bool
}

func main() {
	opts := parseFlags()
	cfg, err := loadConfig(opts.configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to load config: %v\n", err)
		os.Exit(1)
	}

	if opts.dbPath != "" {
		cfg.Database.Path = opts.dbPath
	}
	if opts.storagePath != "" {
		cfg.Storage.LocalPath = opts.storagePath
	}
	if opts.batchSize < 1 {
		opts.batchSize = 200
	}

	localStorage, err := storage.NewLocalStorage(cfg.Storage.LocalPath, cfg.Storage.BaseURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to init local storage: %v\n", err)
		os.Exit(1)
	}

	var cloudStorage *storage.TOSStorage
	if opts.ensure {
		if cfg.Storage.TOS.Endpoint == "" || cfg.Storage.TOS.Region == "" ||
			cfg.Storage.TOS.Bucket == "" || cfg.Storage.TOS.AccessKey == "" || cfg.Storage.TOS.SecretKey == "" {
			fmt.Fprintln(os.Stderr, "tos config incomplete (disable ensure or provide credentials)")
			os.Exit(1)
		}
		cloudStorage, err = storage.NewTOSStorage(cfg.Storage.TOS)
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to init tos storage: %v\n", err)
			os.Exit(1)
		}
	}

	db, err := database.NewDatabase(cfg.Database)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to connect database: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("backfill db keys start: db=%s storage=%s ensure=%v dry_run=%v batch=%d\n",
		cfg.Database.Path, cfg.Storage.LocalPath, opts.ensure, opts.dryRun, opts.batchSize)

	start := time.Now()

	totalUpdated := 0
	totalSkipped := 0
	totalUnresolved := 0

	u, s, r := backfillCharacters(db, localStorage, cloudStorage, opts)
	totalUpdated += u
	totalSkipped += s
	totalUnresolved += r

	u, s, r = backfillScenes(db, localStorage, cloudStorage, opts)
	totalUpdated += u
	totalSkipped += s
	totalUnresolved += r

	u, s, r = backfillStoryboards(db, localStorage, cloudStorage, opts)
	totalUpdated += u
	totalSkipped += s
	totalUnresolved += r

	u, s, r = backfillCharacterLibraries(db, localStorage, cloudStorage, opts)
	totalUpdated += u
	totalSkipped += s
	totalUnresolved += r

	fmt.Printf("backfill db keys done: updated=%d skipped=%d unresolved=%d duration=%s\n",
		totalUpdated, totalSkipped, totalUnresolved, time.Since(start).Round(time.Second))
}

func parseFlags() options {
	var opts options
	flag.StringVar(&opts.configPath, "config", "", "config file path (optional)")
	flag.StringVar(&opts.dbPath, "db-path", "", "sqlite db path (optional)")
	flag.StringVar(&opts.storagePath, "storage-path", "", "local storage path (optional)")
	flag.IntVar(&opts.batchSize, "batch", 200, "batch size")
	flag.BoolVar(&opts.dryRun, "dry-run", false, "scan only, do not update")
	flag.BoolVar(&opts.ensure, "ensure", true, "ensure object exists in TOS when local file exists")
	flag.Parse()
	return opts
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

func backfillCharacters(db *gorm.DB, local *storage.LocalStorage, cloud *storage.TOSStorage, opts options) (int, int, int) {
	type row struct {
		ID       uint
		ImageURL *string
		ImageKey *string
	}

	updated := 0
	skipped := 0
	unresolved := 0

	query := db.Model(&models.Character{}).
		Select("id", "image_url", "image_key").
		Where("(image_key IS NULL OR image_key = '') AND image_url IS NOT NULL AND image_url != ''")

	rows := make([]row, 0, opts.batchSize)
	if err := query.FindInBatches(&rows, opts.batchSize, func(tx *gorm.DB, _ int) error {
		for _, r := range rows {
			key, ok := resolveKey(local, cloud, opts, r.ImageURL)
			if !ok {
				unresolved++
				continue
			}
			if opts.dryRun {
				skipped++
				continue
			}
			if err := tx.Model(&models.Character{}).Where("id = ?", r.ID).Update("image_key", key).Error; err != nil {
				fmt.Fprintf(os.Stderr, "update character failed: id=%d err=%v\n", r.ID, err)
				continue
			}
			updated++
		}
		return nil
	}).Error; err != nil {
		fmt.Fprintf(os.Stderr, "character batch failed: %v\n", err)
	}

	return updated, skipped, unresolved
}

func backfillScenes(db *gorm.DB, local *storage.LocalStorage, cloud *storage.TOSStorage, opts options) (int, int, int) {
	type row struct {
		ID       uint
		ImageURL *string
		ImageKey *string
	}

	updated := 0
	skipped := 0
	unresolved := 0

	query := db.Model(&models.Scene{}).
		Select("id", "image_url", "image_key").
		Where("(image_key IS NULL OR image_key = '') AND image_url IS NOT NULL AND image_url != ''")

	rows := make([]row, 0, opts.batchSize)
	if err := query.FindInBatches(&rows, opts.batchSize, func(tx *gorm.DB, _ int) error {
		for _, r := range rows {
			key, ok := resolveKey(local, cloud, opts, r.ImageURL)
			if !ok {
				unresolved++
				continue
			}
			if opts.dryRun {
				skipped++
				continue
			}
			if err := tx.Model(&models.Scene{}).Where("id = ?", r.ID).Update("image_key", key).Error; err != nil {
				fmt.Fprintf(os.Stderr, "update scene failed: id=%d err=%v\n", r.ID, err)
				continue
			}
			updated++
		}
		return nil
	}).Error; err != nil {
		fmt.Fprintf(os.Stderr, "scene batch failed: %v\n", err)
	}

	return updated, skipped, unresolved
}

func backfillStoryboards(db *gorm.DB, local *storage.LocalStorage, cloud *storage.TOSStorage, opts options) (int, int, int) {
	type row struct {
		ID               uint
		ComposedImage    *string
		ComposedImageKey *string
	}

	updated := 0
	skipped := 0
	unresolved := 0

	query := db.Model(&models.Storyboard{}).
		Select("id", "composed_image", "composed_image_key").
		Where("(composed_image_key IS NULL OR composed_image_key = '') AND composed_image IS NOT NULL AND composed_image != ''")

	rows := make([]row, 0, opts.batchSize)
	if err := query.FindInBatches(&rows, opts.batchSize, func(tx *gorm.DB, _ int) error {
		for _, r := range rows {
			key, ok := resolveKey(local, cloud, opts, r.ComposedImage)
			if !ok {
				unresolved++
				continue
			}
			if opts.dryRun {
				skipped++
				continue
			}
			if err := tx.Model(&models.Storyboard{}).Where("id = ?", r.ID).Update("composed_image_key", key).Error; err != nil {
				fmt.Fprintf(os.Stderr, "update storyboard failed: id=%d err=%v\n", r.ID, err)
				continue
			}
			updated++
		}
		return nil
	}).Error; err != nil {
		fmt.Fprintf(os.Stderr, "storyboard batch failed: %v\n", err)
	}

	return updated, skipped, unresolved
}

func backfillCharacterLibraries(db *gorm.DB, local *storage.LocalStorage, cloud *storage.TOSStorage, opts options) (int, int, int) {
	type row struct {
		ID       uint
		ImageURL string
		ImageKey *string
	}

	updated := 0
	skipped := 0
	unresolved := 0

	query := db.Model(&models.CharacterLibrary{}).
		Select("id", "image_url", "image_key").
		Where("(image_key IS NULL OR image_key = '') AND image_url != ''")

	rows := make([]row, 0, opts.batchSize)
	if err := query.FindInBatches(&rows, opts.batchSize, func(tx *gorm.DB, _ int) error {
		for _, r := range rows {
			url := r.ImageURL
			key, ok := resolveKey(local, cloud, opts, &url)
			if !ok {
				unresolved++
				continue
			}
			if opts.dryRun {
				skipped++
				continue
			}
			if err := tx.Model(&models.CharacterLibrary{}).Where("id = ?", r.ID).Update("image_key", key).Error; err != nil {
				fmt.Fprintf(os.Stderr, "update character library failed: id=%d err=%v\n", r.ID, err)
				continue
			}
			updated++
		}
		return nil
	}).Error; err != nil {
		fmt.Fprintf(os.Stderr, "character library batch failed: %v\n", err)
	}

	return updated, skipped, unresolved
}

func resolveKey(local *storage.LocalStorage, cloud *storage.TOSStorage, opts options, url *string) (string, bool) {
	if url == nil || strings.TrimSpace(*url) == "" {
		return "", false
	}
	rel := local.RelativePathFromURL(*url)
	if rel == "" {
		return "", false
	}
	key := objectKeyFromRelativePath(rel, cloud)
	if opts.ensure && cloud != nil {
		localPath := local.PathFromURL(*url)
		if localPath != "" {
			if _, err := os.Stat(localPath); err == nil {
				contentType := mime.TypeByExtension(filepath.Ext(localPath))
				if contentType == "" {
					contentType = "application/octet-stream"
				}
				if _, _, err := cloud.EnsureObject(context.Background(), localPath, rel, contentType); err != nil {
					fmt.Fprintf(os.Stderr, "ensure tos object failed: path=%s err=%v\n", localPath, err)
					return "", false
				}
			}
		}
	}
	return key, true
}

func objectKeyFromRelativePath(rel string, cloud *storage.TOSStorage) string {
	if cloud != nil {
		return cloud.ObjectKeyFromRelativePath(rel)
	}
	key := filepath.ToSlash(strings.TrimLeft(rel, "/"))
	return key
}
