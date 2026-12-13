package anime_processor

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/ThatCatDev/ep/v2/event"
	"github.com/weeb-vip/anime-sync/config"
	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/anime_tag"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/search_tags"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/tag"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"go.uber.org/zap"
)

type Options struct {
	NoErrorOnDelete bool
	// TagsSource is config.TagsSourceGenres or config.TagsSourceMediaTag. Empty
	// means genres, so a caller that predates the setting keeps today's
	// behaviour.
	TagsSource string
}

// The driver message type is a parameter because the processor never looks at
// it. Nothing here reads DriverMessage, RawData or Headers -- only Payload,
// which the transform middleware has already filled in. Hard-coding
// *kafka.Message meant this could not be reused over NATS despite none of the
// logic being Kafka-specific.
//
// Producers take the encoded value rather than a driver message for the same
// reason: every call site only ever set Value, so building the transport's
// message belongs in the handler that knows which transport it is.
type AnimeProcessor[DM any] interface {
	Process(ctx context.Context, data event.Event[DM, Payload]) (event.Event[DM, Payload], error)
}

type AnimeProcessorImpl[DM any] struct {
	Repository         anime.AnimeRepositoryImpl
	TagRepository      tag.TagRepositoryImpl
	AnimeTagRepository anime_tag.AnimeTagRepositoryImpl
	// Read only with TagsSource media_tag, to put the anime's normalised tags
	// on the record it publishes for search.
	SearchTagRepository search_tags.SearchTagRepositoryImpl
	Options             Options
	AlgoliaProducer     func(ctx context.Context, value []byte) error
	Producer            func(ctx context.Context, value []byte) error
}

func NewAnimeProcessor[DM any](opt Options, db *db.DB, algoliaProducer func(ctx context.Context, value []byte) error, producer func(ctx context.Context, value []byte) error) AnimeProcessor[DM] {
	return &AnimeProcessorImpl[DM]{
		Repository:          anime.NewAnimeRepository(db),
		TagRepository:       tag.NewTagRepository(db),
		AnimeTagRepository:  anime_tag.NewAnimeTagRepository(db),
		SearchTagRepository: search_tags.NewSearchTagRepository(db),
		Options:             opt,
		AlgoliaProducer:     algoliaProducer,
		Producer:            producer,
	}
}

func (p *AnimeProcessorImpl[DM]) Process(ctx context.Context, data event.Event[DM, Payload]) (event.Event[DM, Payload], error) {
	log := logger.FromCtx(ctx)

	payload := data.Payload

	return p.processPayload(ctx, data, payload, log)
}

// processPayload handles the main processing logic
func (p *AnimeProcessorImpl[DM]) processPayload(ctx context.Context, data event.Event[DM, Payload], payload Payload, log *zap.Logger) (event.Event[DM, Payload], error) {
	// log the payload
	log.Debug("Payload", zap.Any("payload", payload))

	if payload.Before == nil && payload.After != nil {
		// add to db
		// Log the incoming payload for debugging
		if payload.After.TheTVDBID != nil {
			log.Info("Create operation with TheTVDBID", zap.String("id", payload.After.ID), zap.String("thetvdbid", *payload.After.TheTVDBID))
		} else {
			log.Info("Create operation without TheTVDBID", zap.String("id", payload.After.ID))
		}

		newAnime, err := p.ParseToEntity(ctx, *payload.After)
		if err != nil {
			return data, err
		}

		// Log the anime entity before saving
		if newAnime.TheTVDBID != nil {
			log.Info("Creating anime with TheTVDBID", zap.String("id", newAnime.ID), zap.String("thetvdbid", *newAnime.TheTVDBID))
		} else {
			log.Info("Creating anime without TheTVDBID", zap.String("id", newAnime.ID))
		}

		err = p.Repository.Upsert(newAnime, nil)
		if err != nil {
			return data, err
		}

		// Handle tag associations
		err = p.syncAnimeTags(ctx, newAnime.ID, payload.After.Genres)
		if err != nil {
			log.Warn("Failed to sync tags", zap.Error(err))
		}

		jsonAnime, err := p.searchPayload(CreateAction, payload.After)
		if err != nil {
			log.Error("Error marshalling payload", zap.Error(err))
			return data, err
		}
		var title string
		if payload.After.TitleEn != nil {
			title = strings.ToLower(*payload.After.TitleEn)
			title = strings.ReplaceAll(title, " ", "_")
		} else if payload.After.TitleJp != nil {
			title = strings.ToLower(*payload.After.TitleJp)
			title = strings.ReplaceAll(title, " ", "_")
		} else {
			return data, nil
		}
		imageURL := ""
		if payload.After.ImageUrl != nil {
			imageURL = *payload.After.ImageUrl
		}
		imagePayload := &ImagePayload{
			Data: ImageSchema{
				ID:   payload.After.ID,
				Name: title,
				URL:  imageURL,
				Type: DataTypeAnime,
			},
		}

		jsonImage, err := json.Marshal(imagePayload)
		if err != nil {
			log.Error("Error marshalling image payload", zap.Error(err))
			return data, err
		}

		err = p.AlgoliaProducer(ctx, jsonAnime)
		if err != nil {
			log.Error("Error sending message to algolia producer", zap.Error(err))
			return data, err
		}

		if payload.After.ImageUrl != nil {
			log.Info("Sending update to producer", zap.String("title", title), zap.String("imageURL", imageURL))
			log.Info("Sending image to Kafka", zap.String("imageURL", *payload.After.ImageUrl))
			err = p.Producer(ctx, jsonImage)

			if err != nil {
				log.Error("Error sending message to Kafka producer", zap.Error(err))
				return data, err
			}

		} else {
			log.Warn("ImageURL is nil, skipping image producer")
		}
	}

	if payload.After == nil && payload.Before != nil {
		// delete from db
		oldAnime, err := p.ParseToEntity(ctx, *payload.Before)
		if err != nil {
			return data, err
		}

		err = p.Repository.Delete(oldAnime)
		if err != nil {
			if p.Options.NoErrorOnDelete {
				log.Warn("WARN: error deleting from db: ", zap.Error(err))
				return data, nil
			} else {
				return data, err
			}
		}

		// Tell the search index too. Removing the row from MySQL and returning
		// left the anime searchable forever: the search index is fed by these
		// events, and there is no later event for a row that no longer exists,
		// so nothing would ever revisit it. That is how ~2,860 anime merged
		// away as duplicates stayed in Algolia, each one a result leading to a
		// 404.
		jsonDelete, err := json.Marshal(ProducerPayload{
			Action: DeleteAction,
			Data:   payload.Before,
		})
		if err != nil {
			log.Error("Error marshalling delete payload", zap.Error(err))
			return data, err
		}
		if err := p.AlgoliaProducer(ctx, jsonDelete); err != nil {
			log.Error("Error sending delete to algolia producer", zap.Error(err))
			return data, err
		}
		log.Info("Published delete to algolia", zap.String("id", payload.Before.ID))

		return data, nil

	}

	if payload.Before != nil && payload.After != nil {
		// update db
		// Log the incoming payload for debugging
		if payload.After.TheTVDBID != nil {
			log.Info("Update operation with TheTVDBID", zap.String("id", payload.After.ID), zap.String("thetvdbid", *payload.After.TheTVDBID))
		} else {
			log.Info("Update operation without TheTVDBID", zap.String("id", payload.After.ID))
		}

		newAnime, err := p.ParseToEntity(ctx, *payload.After)
		if err != nil {
			return data, err
		}
		var oldTitle *string
		if payload.Before.TitleEn != nil && *payload.Before.TitleEn != *payload.After.TitleEn {
			oldTitle = payload.Before.TitleEn
		}
		if payload.Before.TitleEn == nil && payload.Before.TitleJp != nil && *payload.Before.TitleJp != *payload.After.TitleJp {
			oldTitle = payload.Before.TitleJp
		}

		// Log the anime entity before saving
		if newAnime.TheTVDBID != nil {
			log.Info("Saving anime with TheTVDBID", zap.String("id", newAnime.ID), zap.String("thetvdbid", *newAnime.TheTVDBID))
		} else {
			log.Info("Saving anime without TheTVDBID", zap.String("id", newAnime.ID))
		}

		err = p.Repository.Upsert(newAnime, oldTitle)
		if err != nil {
			return data, err
		}

		// Handle tag associations
		err = p.syncAnimeTags(ctx, newAnime.ID, payload.After.Genres)
		if err != nil {
			log.Warn("Failed to sync tags", zap.Error(err))
		}

		// convert new anime to json
		jsonAnime, err := p.searchPayload(CreateAction, payload.After)
		if err != nil {
			return data, err
		}
		var title string
		if payload.After.TitleEn != nil {
			title = strings.ToLower(*payload.After.TitleEn)
			title = strings.ReplaceAll(title, " ", "_")
		} else if payload.After.TitleJp != nil {
			title = strings.ToLower(*payload.After.TitleJp)
			title = strings.ReplaceAll(title, " ", "_")
		} else {
			return data, nil
		}
		imageURL := ""
		if payload.After.ImageUrl != nil {
			imageURL = *payload.After.ImageUrl
		}
		imagePayload := &ImagePayload{
			Data: ImageSchema{
				ID:   payload.After.ID,
				Name: title,
				URL:  imageURL,
				Type: DataTypeAnime,
			},
		}

		jsonImage, err := json.Marshal(imagePayload)
		if err != nil {
			return data, err
		}
		err = p.AlgoliaProducer(ctx, jsonAnime)
		if err != nil {
			return data, err
		}
		if payload.After.ImageUrl != nil {
			log.Info("Sending update to producer", zap.String("title", title), zap.String("imageURL", imageURL))

			log.Info("Sending image to Kafka producer", zap.String("title", title), zap.String("imageURL", imageURL))
			err = p.Producer(ctx, jsonImage)

			if err != nil {
				return data, err
			}
		} else {
			log.Warn("ImageURL is nil, skipping image producer")
		}
	}

	if payload.Before != nil && payload.After == nil {
		log.Warn("WARN: payload.After is nil, skipping update")
	}

	return data, nil
}

// searchPayload encodes the record published to the search subject.
//
// With tags from genres it is exactly what it always was: the row, which
// algolia-sync turns genres into tags from. With tags from media_tag it is the
// row plus the anime's normalised tags, read from this store after this
// event's own tag write -- so the document never goes out with genres-derived
// tags once the switch is made, and carries every media_tag link synced so
// far. Links that arrive later publish their own tags update.
func (p *AnimeProcessorImpl[DM]) searchPayload(action Action, after *Schema) ([]byte, error) {
	if p.Options.TagsSource != config.TagsSourceMediaTag {
		return json.Marshal(ProducerPayload{Action: action, Data: after})
	}

	t, err := p.SearchTagRepository.ForAnime(after.ID)
	if err != nil {
		return nil, err
	}
	tags, slugs := []string(t.Names), []string(t.Slugs)
	if tags == nil {
		tags = []string{}
	}
	if slugs == nil {
		slugs = []string{}
	}

	return json.Marshal(SearchProducerPayload{
		Action: action,
		Data:   &SearchSchema{Schema: after, Tags: &tags, TagSlugs: &slugs},
	})
}

func (p *AnimeProcessorImpl[DM]) ParseToEntity(ctx context.Context, data Schema) (*anime.Anime, error) {
	log := logger.FromCtx(ctx)
	var newAnime anime.Anime

	var animeStartDate *string
	if data.StartDate != nil {
		startDate, err := time.Parse(time.RFC3339, *data.StartDate)
		if err != nil {
			return nil, err
		}
		animeStartDateFormatted := startDate.Format("2006-01-02 15:04:05")
		animeStartDate = &animeStartDateFormatted

	}

	var animeEndDate *string
	if data.EndDate != nil {
		endDate, err := time.Parse(time.RFC3339, *data.EndDate)
		if err != nil {
			return nil, err
		}
		animeEndDateFormatted := endDate.Format("2006-01-02 15:04:05")
		animeEndDate = &animeEndDateFormatted
	}
	var record_type *anime.RECORD_TYPE
	if data.Type != nil {
		record := anime.RECORD_TYPE(*data.Type)
		record_type = &record

	}

	newAnime.ID = data.ID
	newAnime.Ranking = data.Ranking
	newAnime.AnidbID = data.AnidbID
	newAnime.MalID = data.MalID
	newAnime.TheTVDBID = data.TheTVDBID
	newAnime.SourceWorkID = data.SourceWorkID
	newAnime.UrlSlug = data.UrlSlug
	newAnime.Type = record_type
	newAnime.TitleEn = data.TitleEn
	newAnime.TitleJp = data.TitleJp
	newAnime.TitleRomaji = data.TitleRomaji
	newAnime.TitleKanji = data.TitleKanji
	newAnime.TitleSynonyms = data.TitleSynonyms
	newAnime.ImageURL = data.ImageUrl
	newAnime.Synopsis = data.Synopsis
	newAnime.Episodes = data.Episodes
	newAnime.SeasonNumber = data.SeasonNumber
	newAnime.Status = data.Status
	newAnime.StartDate = animeStartDate
	newAnime.EndDate = animeEndDate
	newAnime.Genres = data.Genres
	newAnime.Duration = data.Duration
	newAnime.Broadcast = data.Broadcast
	newAnime.Source = data.Source
	newAnime.Licensors = data.Licensors
	newAnime.Studios = data.Studios

	// Convert rating from string to float64
	var animeRating *float64
	if data.Rating != nil {
		if ratingFloat, err := strconv.ParseFloat(*data.Rating, 64); err == nil {
			animeRating = &ratingFloat
		} else {
			log.Warn("Failed to parse rating as float", zap.String("rating", *data.Rating), zap.Error(err))
		}
	}
	newAnime.Rating = animeRating

	newAnime.CreatedAt = time.Now()
	newAnime.UpdatedAt = time.Now()

	// Debug logging for TheTVDBID
	if data.TheTVDBID != nil {
		log.Info("TheTVDBID received in parseToEntity", zap.String("id", data.ID), zap.String("thetvdbid", *data.TheTVDBID))
	} else {
		log.Info("TheTVDBID is nil for anime", zap.String("id", data.ID))
	}

	return &newAnime, nil
}

// syncAnimeTags keeps the anime's genres-derived tags in step, or -- once tags
// come from media_tag -- removes the ones it wrote before.
//
// Either way it only ever touches links with NULL sources, the ones this path
// writes. Links synced from media_tag carry their sources and are left alone,
// which is what lets both writers share anime_tags while media_tag backfills.
func (p *AnimeProcessorImpl[DM]) syncAnimeTags(ctx context.Context, animeID string, genres *string) error {
	if p.Options.TagsSource == config.TagsSourceMediaTag {
		// Every event, not once: it is cheap (an indexed delete that usually
		// matches nothing) and it clears the leftovers anime by anime with no
		// separate cleanup job to remember.
		return p.AnimeTagRepository.DeleteGenreTagsForAnime(animeID)
	}

	return p.syncTags(ctx, animeID, genres)
}

func (p *AnimeProcessorImpl[DM]) syncTags(ctx context.Context, animeID string, genres *string) error {
	log := logger.FromCtx(ctx)

	if genres == nil || *genres == "" {
		// No genres, clear all tags
		return p.AnimeTagRepository.SetTagsForAnime(animeID, []int64{})
	}

	// Parse genres JSON array into tag names
	var genreList []string
	if err := json.Unmarshal([]byte(*genres), &genreList); err != nil {
		log.Warn("Failed to parse genres as JSON array", zap.String("genres", *genres), zap.Error(err))
		return p.AnimeTagRepository.SetTagsForAnime(animeID, []int64{})
	}

	var tagIDs []int64
	for _, genreName := range genreList {
		trimmedName := strings.TrimSpace(genreName)
		if trimmedName != "" {
			t, err := p.TagRepository.FindOrCreate(trimmedName)
			if err != nil {
				log.Warn("Failed to find or create tag", zap.String("tag", trimmedName), zap.Error(err))
				continue
			}
			tagIDs = append(tagIDs, t.ID)
		}
	}

	return p.AnimeTagRepository.SetTagsForAnime(animeID, tagIDs)
}
