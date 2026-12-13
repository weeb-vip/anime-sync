package media_tag_processor_test

import (
	"context"
	"encoding/json"
	"testing"

	epNats "github.com/ThatCatDev/ep/v2/drivers/nats"
	"github.com/ThatCatDev/ep/v2/event"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/weeb-vip/anime-sync/config"
	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/search_tags"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"github.com/weeb-vip/anime-sync/internal/services/media_tag_processor"
	"github.com/weeb-vip/anime-sync/internal/services/search_tag_service"
	"github.com/weeb-vip/anime-sync/internal/services/tag_processor"
)

// The real service against the read store, publishing into slices: what the
// search subjects would receive as tags and links change.
func TestTagChangesReachSearch(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test")
	}

	database := db.NewDB(config.DBConfig{
		Host: "localhost", Port: 3306, User: "weeb", Password: "mysecretpassword", DataBase: "weeb", SSLMode: "disable",
	})
	sqlDB, err := database.DB.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Ping(), "Database should be accessible")

	const tagWS = int64(-880201)
	const otherWS = int64(-880202)
	const animeID = "00000000-0000-0000-0000-00000000a201"
	const animeID2 = "00000000-0000-0000-0000-00000000a202"
	const workID = "00000000-0000-0000-0000-00000000b201"

	cleanup := func() {
		database.DB.Exec("DELETE FROM anime_tags WHERE anime_id IN (?, ?)", animeID, animeID2)
		database.DB.Exec("DELETE FROM work_tags WHERE work_id = ?", workID)
		database.DB.Exec("DELETE FROM tags WHERE write_side_id BETWEEN -880300 AND -880200 OR name LIKE 'test-sr-%'")
	}
	cleanup()
	defer cleanup()

	type sent struct {
		subject string
		msg     search_tag_service.Message
	}
	var published []sent
	publisher := func(subject string) search_tag_service.Publisher {
		return func(_ context.Context, value []byte) error {
			var m search_tag_service.Message
			require.NoError(t, json.Unmarshal(value, &m))
			published = append(published, sent{subject, m})
			return nil
		}
	}
	service := search_tag_service.NewSearchTagService(
		search_tags.NewSearchTagRepository(database), publisher("algolia-sync"), publisher("algolia-sync-work"))

	ctx := logger.WithCtx(context.Background(), zap.NewNop())
	tags := tag_processor.NewTagProcessor[*epNats.Message](database, service)
	links := media_tag_processor.NewMediaTagProcessor[*epNats.Message](database, service)
	tagEvent := func(p tag_processor.Payload) {
		_, err := tags.Process(ctx, event.Event[*epNats.Message, tag_processor.Payload]{Payload: p})
		require.NoError(t, err)
	}
	linkEvent := func(p media_tag_processor.Payload) {
		_, err := links.Process(ctx, event.Event[*epNats.Message, media_tag_processor.Payload]{Payload: p})
		require.NoError(t, err)
	}
	take := func() []sent {
		out := published
		published = nil
		return out
	}

	tagEvent(tag_processor.Payload{After: &tag_processor.Schema{ID: tagWS, Slug: "test-sr-isekai", Name: "test-sr-Isekai", Category: "theme"}})
	tagEvent(tag_processor.Payload{After: &tag_processor.Schema{ID: otherWS, Slug: "test-sr-twist", Name: "test-sr-Twist", Category: "content"}})
	assert.Empty(t, take(), "a new tag is on no title yet")

	isekai := media_tag_processor.Schema{MediaKind: media_tag_processor.MediaKindAnime, MediaID: animeID, TagID: tagWS, Sources: []string{"anilist"}, Score: 0.9}

	t.Run("a new link publishes the title's whole list", func(t *testing.T) {
		linkEvent(media_tag_processor.Payload{After: &isekai})

		got := take()
		require.Len(t, got, 1)
		assert.Equal(t, "algolia-sync", got[0].subject)
		assert.Equal(t, search_tag_service.TagsAction, got[0].msg.Action)
		assert.Equal(t, animeID, got[0].msg.Data.ID)
		assert.Equal(t, []string{"test-sr-Isekai"}, got[0].msg.Data.Tags)
		assert.Equal(t, []string{"test-sr-isekai"}, got[0].msg.Data.TagSlugs)
	})

	t.Run("a spoiler link is published as no change to the visible tags", func(t *testing.T) {
		twist := media_tag_processor.Schema{MediaKind: media_tag_processor.MediaKindAnime, MediaID: animeID, TagID: otherWS, Sources: []string{"anilist"}, Score: 1, IsSpoiler: true}
		linkEvent(media_tag_processor.Payload{After: &twist})

		got := take()
		require.Len(t, got, 1)
		assert.Equal(t, []string{"test-sr-Isekai"}, got[0].msg.Data.Tags)
	})

	t.Run("work links go to the works subject", func(t *testing.T) {
		work := isekai
		work.MediaKind = media_tag_processor.MediaKindWork
		work.MediaID = workID
		linkEvent(media_tag_processor.Payload{After: &work})

		got := take()
		require.Len(t, got, 1)
		assert.Equal(t, "algolia-sync-work", got[0].subject)
		assert.Equal(t, workID, got[0].msg.Data.ID)
	})

	t.Run("a rename re-sends every title carrying the tag", func(t *testing.T) {
		second := isekai
		second.MediaID = animeID2
		linkEvent(media_tag_processor.Payload{After: &second})
		take()

		tagEvent(tag_processor.Payload{After: &tag_processor.Schema{ID: tagWS, Slug: "test-sr-isekai", Name: "test-sr-Another World", Category: "theme"}})

		got := take()
		require.Len(t, got, 3)
		ids := map[string]string{}
		for _, s := range got {
			ids[s.msg.Data.ID] = s.subject
			assert.Equal(t, []string{"test-sr-Another World"}, s.msg.Data.Tags)
		}
		assert.Equal(t, map[string]string{animeID: "algolia-sync", animeID2: "algolia-sync", workID: "algolia-sync-work"}, ids)
	})

	t.Run("an update that renames nothing publishes nothing", func(t *testing.T) {
		desc := "now with a description"
		tagEvent(tag_processor.Payload{After: &tag_processor.Schema{ID: tagWS, Slug: "test-sr-isekai", Name: "test-sr-Another World", Category: "theme", Description: &desc}})

		assert.Empty(t, take())
	})

	t.Run("removing the last link publishes empty lists", func(t *testing.T) {
		key := media_tag_processor.Schema{MediaKind: media_tag_processor.MediaKindAnime, MediaID: animeID2, TagID: tagWS}
		linkEvent(media_tag_processor.Payload{Before: &key})

		got := take()
		require.Len(t, got, 1)
		assert.Equal(t, animeID2, got[0].msg.Data.ID)
		assert.NotNil(t, got[0].msg.Data.Tags)
		assert.Empty(t, got[0].msg.Data.Tags)
	})

	t.Run("a tag delete's cascaded link deletes still reach search", func(t *testing.T) {
		tagEvent(tag_processor.Payload{Before: &tag_processor.Schema{ID: tagWS}})
		assert.Empty(t, take(), "the tag consumer itself publishes nothing")

		// The scraper's cascade arrives after the tag is already gone here.
		key := media_tag_processor.Schema{MediaKind: media_tag_processor.MediaKindAnime, MediaID: animeID, TagID: tagWS}
		linkEvent(media_tag_processor.Payload{Before: &key})

		got := take()
		require.Len(t, got, 1)
		assert.Equal(t, animeID, got[0].msg.Data.ID)
		assert.Empty(t, got[0].msg.Data.Tags)
	})

	t.Run("without a search service nothing is published", func(t *testing.T) {
		quiet := media_tag_processor.NewMediaTagProcessor[*epNats.Message](database, nil)
		tagEvent(tag_processor.Payload{After: &tag_processor.Schema{ID: tagWS, Slug: "test-sr-isekai", Name: "test-sr-Isekai", Category: "theme"}})
		take()

		_, err := quiet.Process(ctx, event.Event[*epNats.Message, media_tag_processor.Payload]{Payload: media_tag_processor.Payload{After: &isekai}})
		require.NoError(t, err)
		assert.Empty(t, take())
	})
}
