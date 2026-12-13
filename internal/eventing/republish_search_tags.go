package eventing

import (
	"context"
	"fmt"

	"github.com/ThatCatDev/ep/v2/drivers"
	epNats "github.com/ThatCatDev/ep/v2/drivers/nats"
	"github.com/weeb-vip/anime-sync/config"
	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"github.com/weeb-vip/anime-sync/internal/services/search_tag_service"
	"go.uber.org/zap"
)

// RepublishSearchTags sends every title's search tags to the search subjects
// once: the re-push after switching TAGS_SOURCE to media_tag.
//
// The switch only changes what is published from then on, so without this a
// title's indexed tags stay MyAnimeList's genres until something about it
// changes -- for most of the catalogue, never. These are tags-only records, so
// algolia-sync turns them into partial updates that touch nothing but tags and
// tag_slugs and skip anything not in the index.
//
// Refuses to run with genres: it would replace the genre tags search shows
// with the media_tag ones while the consumers kept publishing genres.
func RepublishSearchTags(kinds []search_tag_service.Kind, pageSize int) error {
	cfg := config.LoadConfigOrPanic()
	log := logger.Get()
	ctx := logger.WithCtx(context.Background(), log)

	if err := cfg.TagsConfig.Validate(); err != nil {
		return err
	}
	if cfg.TagsConfig.Source != config.TagsSourceMediaTag {
		return fmt.Errorf("republishing search tags needs TAGS_SOURCE=%q, got %q", config.TagsSourceMediaTag, cfg.TagsConfig.Source)
	}

	producerDriver := newNatsProducerDriver(cfg)
	defer func(d drivers.Driver[*epNats.Message]) {
		if err := d.Close(); err != nil {
			log.Error("Error closing NATS producer driver", zap.String("error", err.Error()))
		}
	}(producerDriver)

	service := newSearchTagService(ctx, cfg, db.NewDB(cfg.DBConfig), producerDriver)

	for _, kind := range kinds {
		log.Info("Republishing search tags", zap.String("kind", string(kind)), zap.Int("page_size", pageSize))
		n, err := service.RepublishAll(ctx, kind, pageSize)
		if err != nil {
			log.Error("Republishing search tags failed", zap.String("kind", string(kind)), zap.Int("published", n), zap.Error(err))
			return err
		}
		log.Info("Republished search tags", zap.String("kind", string(kind)), zap.Int("published", n))
	}

	return nil
}
