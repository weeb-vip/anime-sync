// Package tag_processor copies the scraper's tag taxonomy (its `tag` table)
// into the read store's tags.
package tag_processor

import (
	"context"

	"github.com/ThatCatDev/ep/v2/event"
	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/tag"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"go.uber.org/zap"
)

// Generic over the driver message, like the other processors: only Payload is
// read, and the transform middleware has already filled it in.
type TagProcessor[DM any] interface {
	Process(ctx context.Context, data event.Event[DM, Payload]) (event.Event[DM, Payload], error)
}

type TagProcessorImpl[DM any] struct {
	Repository tag.TagRepositoryImpl
}

func NewTagProcessor[DM any](database *db.DB) TagProcessor[DM] {
	return &TagProcessorImpl[DM]{Repository: tag.NewTagRepository(database)}
}

func (p *TagProcessorImpl[DM]) Process(ctx context.Context, data event.Event[DM, Payload]) (event.Event[DM, Payload], error) {
	log := logger.FromCtx(ctx)
	payload := data.Payload

	switch {
	case payload.After != nil:
		// Create, update and snapshot read are one write: the scraper owns the
		// taxonomy, so the event is the whole truth about the tag.
		after := *payload.After
		saved, err := p.Repository.UpsertFromWriteSide(tag.WriteSideTag{
			ID:          after.ID,
			Slug:        after.Slug,
			Name:        after.Name,
			Category:    after.Category,
			Description: after.Description,
			IsAdult:     after.IsAdult,
			ParentID:    after.ParentID,
		})
		if err != nil {
			log.Error("Error upserting tag", zap.Int64("write_side_id", after.ID), zap.String("slug", after.Slug), zap.Error(err))
			return data, err
		}
		if saved.Name != after.Name {
			// tags.name is unique here and not in the scraper.
			log.Warn("Tag name already taken; stored under a disambiguated name",
				zap.Int64("write_side_id", after.ID), zap.String("name", after.Name), zap.String("stored_as", saved.Name))
		}

	case payload.Before != nil:
		if err := p.Repository.DeleteByWriteSideID(payload.Before.ID); err != nil {
			log.Error("Error deleting tag", zap.Int64("write_side_id", payload.Before.ID), zap.Error(err))
			return data, err
		}

	default:
		// A Debezium tombstone: the null-valued message that follows a delete
		// so a compacted log can drop the key. The delete itself was the
		// event before it.
		log.Debug("Skipping tag tombstone")
	}

	return data, nil
}
