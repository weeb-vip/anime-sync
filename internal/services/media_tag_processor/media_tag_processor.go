// Package media_tag_processor copies the scraper's normalised per-title tags
// (its `media_tag` table) into anime_tags or work_tags.
package media_tag_processor

import (
	"context"
	"errors"
	"fmt"

	"github.com/ThatCatDev/ep/v2/event"
	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/anime_tag"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/tag"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/work_tag"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"go.uber.org/zap"
)

// ErrTagNotSynced is returned for a link whose tag has not reached the read
// store yet.
//
// Tags and links arrive on separate subjects with no ordering between them,
// so during a backfill a link can overtake its tag. Unlike a link to a missing
// anime, this one fixes itself within seconds -- the tag's insert committed
// before the link's, so its event is already in the stream -- which is why it
// is an error and not a skip: the retry middleware republishes the event to
// the retry subject, by when the tag is there.
var ErrTagNotSynced = errors.New("tag not synced yet")

type MediaTagProcessor[DM any] interface {
	Process(ctx context.Context, data event.Event[DM, Payload]) (event.Event[DM, Payload], error)
}

type MediaTagProcessorImpl[DM any] struct {
	Tags      tag.TagRepositoryImpl
	AnimeTags anime_tag.AnimeTagRepositoryImpl
	WorkTags  work_tag.WorkTagRepositoryImpl
}

func NewMediaTagProcessor[DM any](database *db.DB) MediaTagProcessor[DM] {
	return &MediaTagProcessorImpl[DM]{
		Tags:      tag.NewTagRepository(database),
		AnimeTags: anime_tag.NewAnimeTagRepository(database),
		WorkTags:  work_tag.NewWorkTagRepository(database),
	}
}

func (p *MediaTagProcessorImpl[DM]) Process(ctx context.Context, data event.Event[DM, Payload]) (event.Event[DM, Payload], error) {
	log := logger.FromCtx(ctx)
	payload := data.Payload

	switch {
	case payload.After != nil:
		after := *payload.After
		tagID, ok, err := p.Tags.FindIDByWriteSideID(after.TagID)
		if err != nil {
			return data, err
		}
		if !ok {
			log.Warn("Tag for media_tag not synced yet; retrying later",
				zap.String("media_kind", after.MediaKind), zap.String("media_id", after.MediaID), zap.Int64("tag_id", after.TagID))
			return data, fmt.Errorf("%w: write-side tag %d", ErrTagNotSynced, after.TagID)
		}

		switch after.MediaKind {
		case MediaKindAnime:
			err = p.AnimeTags.UpsertMediaTag(after.MediaID, tagID, after.Score, after.IsSpoiler, after.Sources)
		case MediaKindWork:
			err = p.WorkTags.Upsert(after.MediaID, tagID, after.Score, after.IsSpoiler, after.Sources)
		default:
			// The scraper's check constraint allows only the two, so this is a
			// new kind this service does not know yet. Retrying will not help.
			log.Warn("Skipping media_tag of unknown media_kind", zap.String("media_kind", after.MediaKind), zap.String("media_id", after.MediaID))
			return data, nil
		}
		if err != nil {
			log.Error("Error upserting media_tag", zap.String("media_kind", after.MediaKind), zap.String("media_id", after.MediaID), zap.Int64("tag_id", after.TagID), zap.Error(err))
			return data, err
		}

	case payload.Before != nil:
		before := *payload.Before
		tagID, ok, err := p.Tags.FindIDByWriteSideID(before.TagID)
		if err != nil {
			return data, err
		}
		if !ok {
			// The tag itself is gone -- deleting a tag cascades to its links,
			// and the tag consumer removes them along with it -- or it never
			// arrived. Either way there is no link left to delete.
			return data, nil
		}

		switch before.MediaKind {
		case MediaKindAnime:
			err = p.AnimeTags.RemoveTagFromAnime(before.MediaID, tagID)
		case MediaKindWork:
			err = p.WorkTags.Delete(before.MediaID, tagID)
		default:
			log.Warn("Skipping media_tag delete of unknown media_kind", zap.String("media_kind", before.MediaKind))
			return data, nil
		}
		if err != nil {
			log.Error("Error deleting media_tag", zap.String("media_kind", before.MediaKind), zap.String("media_id", before.MediaID), zap.Int64("tag_id", before.TagID), zap.Error(err))
			return data, err
		}

	default:
		// A Debezium tombstone, following a delete.
		log.Debug("Skipping media_tag tombstone")
	}

	return data, nil
}
