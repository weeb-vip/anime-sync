// Package tag_processor copies the scraper's tag taxonomy (its `tag` table)
// into the read store's tags.
package tag_processor

import (
	"context"

	"github.com/ThatCatDev/ep/v2/event"
	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/tag"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"github.com/weeb-vip/anime-sync/internal/services/search_tag_service"
	"go.uber.org/zap"
)

// Generic over the driver message, like the other processors: only Payload is
// read, and the transform middleware has already filled it in.
type TagProcessor[DM any] interface {
	Process(ctx context.Context, data event.Event[DM, Payload]) (event.Event[DM, Payload], error)
}

type TagProcessorImpl[DM any] struct {
	Repository tag.TagRepositoryImpl
	// SearchTags re-sends the search tags of every title carrying a tag that
	// was renamed. Nil while tags come from genres.
	SearchTags search_tag_service.SearchTagService
}

func NewTagProcessor[DM any](database *db.DB, searchTags search_tag_service.SearchTagService) TagProcessor[DM] {
	return &TagProcessorImpl[DM]{Repository: tag.NewTagRepository(database), SearchTags: searchTags}
}

func (p *TagProcessorImpl[DM]) Process(ctx context.Context, data event.Event[DM, Payload]) (event.Event[DM, Payload], error) {
	log := logger.FromCtx(ctx)
	payload := data.Payload

	switch {
	case payload.After != nil:
		// Create, update and snapshot read are one write: the scraper owns the
		// taxonomy, so the event is the whole truth about the tag.
		after := *payload.After
		// Read before the write to tell a rename from any other update. The
		// event cannot say: the table keeps the default replica identity, so
		// an update's "before" is empty.
		previous, err := p.Repository.FindByWriteSideID(after.ID)
		if err != nil {
			return data, err
		}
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
		if renamed(previous, saved) && p.SearchTags != nil {
			// Every title carrying the tag shows its name in search. Their
			// links did not change, so no media_tag event will re-send them.
			n, err := p.SearchTags.RefreshTag(ctx, saved.ID)
			if err != nil {
				log.Error("Error republishing search tags for renamed tag", zap.Int64("write_side_id", after.ID), zap.Int("published", n), zap.Error(err))
				return data, err
			}
			log.Info("Republished search tags for renamed tag",
				zap.Int64("write_side_id", after.ID), zap.String("from", previous.Name), zap.String("to", saved.Name), zap.Int("titles", n))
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

// renamed reports whether a synced tag's name or slug changed -- the two
// things search records hold. A tag synced for the first time is not a rename:
// nothing carries it yet, or, if it adopted a genres-derived row, only genres
// links do, and those are not search tags.
func renamed(previous, saved *tag.Tag) bool {
	if previous == nil || saved == nil {
		return false
	}
	if previous.Name != saved.Name {
		return true
	}

	return deref(previous.Slug) != deref(saved.Slug)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}
