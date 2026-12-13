package media_tag_processor_test

import (
	"context"
	"errors"
	"testing"

	epNats "github.com/ThatCatDev/ep/v2/drivers/nats"
	"github.com/ThatCatDev/ep/v2/event"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/weeb-vip/anime-sync/config"
	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"github.com/weeb-vip/anime-sync/internal/services/media_tag_processor"
	"github.com/weeb-vip/anime-sync/internal/services/tag_processor"
)

// Both processors end to end against the read store, in the order Debezium
// would deliver them: the tag, then the links to it. The schema is anime-api's
// (migration 000070); run its migrations first. Skipped with -short.
func TestTagAndMediaTagWorkflow(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test")
	}

	database := db.NewDB(config.DBConfig{
		Host: "localhost", Port: 3306, User: "weeb", Password: "mysecretpassword", DataBase: "weeb", SSLMode: "disable",
	})
	sqlDB, err := database.DB.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Ping(), "Database should be accessible")

	const tagWS = int64(-880001)
	const animeID = "00000000-0000-0000-0000-00000000a001"
	const workID = "00000000-0000-0000-0000-00000000b001"

	cleanup := func() {
		database.DB.Exec("DELETE FROM anime_tags WHERE anime_id = ?", animeID)
		database.DB.Exec("DELETE FROM work_tags WHERE work_id = ?", workID)
		database.DB.Exec("DELETE FROM tags WHERE write_side_id BETWEEN -880100 AND -880000 OR name LIKE 'test-wf-%'")
	}
	cleanup()
	defer cleanup()

	ctx := logger.WithCtx(context.Background(), zap.NewNop())
	tags := tag_processor.NewTagProcessor[*epNats.Message](database, nil)
	links := media_tag_processor.NewMediaTagProcessor[*epNats.Message](database, nil)

	tagEvent := func(p tag_processor.Payload) error {
		_, err := tags.Process(ctx, event.Event[*epNats.Message, tag_processor.Payload]{Payload: p})
		return err
	}
	linkEvent := func(p media_tag_processor.Payload) error {
		_, err := links.Process(ctx, event.Event[*epNats.Message, media_tag_processor.Payload]{Payload: p})
		return err
	}
	readTagID := func() int64 {
		var id int64
		require.NoError(t, database.DB.Raw("SELECT id FROM tags WHERE write_side_id = ?", tagWS).Scan(&id).Error)
		return id
	}
	animeLinks := func() (n int64) {
		database.DB.Table("anime_tags").Where("anime_id = ?", animeID).Count(&n)
		return
	}
	workLinks := func() (n int64) {
		database.DB.Table("work_tags").Where("work_id = ?", workID).Count(&n)
		return
	}

	link := media_tag_processor.Schema{
		MediaKind: media_tag_processor.MediaKindAnime, MediaID: animeID, TagID: tagWS,
		Sources: []string{"anilist"}, Score: 0.6, IsSpoiler: true,
	}

	t.Run("a link that overtakes its tag is retried, not dropped", func(t *testing.T) {
		err := linkEvent(media_tag_processor.Payload{After: &link})

		assert.True(t, errors.Is(err, media_tag_processor.ErrTagNotSynced))
		assert.Zero(t, animeLinks())
	})

	t.Run("tag create", func(t *testing.T) {
		require.NoError(t, tagEvent(tag_processor.Payload{After: &tag_processor.Schema{
			ID: tagWS, Slug: "test-wf-time-travel", Name: "test-wf-Time Travel", Category: "theme",
		}}))

		assert.NotZero(t, readTagID())
	})

	t.Run("anime link create and update", func(t *testing.T) {
		require.NoError(t, linkEvent(media_tag_processor.Payload{After: &link}))
		updated := link
		updated.Score = 0.9
		updated.Sources = []string{"anilist", "kitsu"}
		require.NoError(t, linkEvent(media_tag_processor.Payload{Before: &link, After: &updated}))

		var row struct {
			TagID     int64
			Score     float32
			IsSpoiler bool
			Sources   string
		}
		require.NoError(t, database.DB.Raw(
			"SELECT tag_id, score, is_spoiler, sources::text AS sources FROM anime_tags WHERE anime_id = ?", animeID).Scan(&row).Error)
		assert.Equal(t, readTagID(), row.TagID, "stored against this store's tag id")
		assert.Equal(t, float32(0.9), row.Score)
		assert.True(t, row.IsSpoiler)
		assert.Equal(t, "{anilist,kitsu}", row.Sources)
	})

	t.Run("work link goes to work_tags", func(t *testing.T) {
		work := link
		work.MediaKind = media_tag_processor.MediaKindWork
		work.MediaID = workID
		require.NoError(t, linkEvent(media_tag_processor.Payload{After: &work}))

		assert.Equal(t, int64(1), workLinks())
		assert.Equal(t, int64(1), animeLinks(), "and not to anime_tags")
	})

	t.Run("unknown media_kind is skipped", func(t *testing.T) {
		odd := link
		odd.MediaKind = "podcast"
		assert.NoError(t, linkEvent(media_tag_processor.Payload{After: &odd}))
	})

	t.Run("tombstones are skipped", func(t *testing.T) {
		assert.NoError(t, linkEvent(media_tag_processor.Payload{}))
		assert.NoError(t, tagEvent(tag_processor.Payload{}))
	})

	t.Run("link delete, with only the key in before", func(t *testing.T) {
		key := media_tag_processor.Schema{MediaKind: media_tag_processor.MediaKindAnime, MediaID: animeID, TagID: tagWS}
		require.NoError(t, linkEvent(media_tag_processor.Payload{Before: &key}))

		assert.Zero(t, animeLinks())
		assert.Equal(t, int64(1), workLinks())
	})

	t.Run("tag delete takes its remaining links with it", func(t *testing.T) {
		require.NoError(t, tagEvent(tag_processor.Payload{Before: &tag_processor.Schema{ID: tagWS}}))

		var n int64
		database.DB.Table("tags").Where("write_side_id = ?", tagWS).Count(&n)
		assert.Zero(t, n)
		assert.Zero(t, workLinks())
	})

	t.Run("the cascaded link delete arriving after its tag's is a no-op", func(t *testing.T) {
		key := media_tag_processor.Schema{MediaKind: media_tag_processor.MediaKindWork, MediaID: workID, TagID: tagWS}
		assert.NoError(t, linkEvent(media_tag_processor.Payload{Before: &key}))
	})
}
