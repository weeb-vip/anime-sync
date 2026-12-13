package anime_processor_test

import (
	"context"
	"testing"

	epNats "github.com/ThatCatDev/ep/v2/drivers/nats"
	"github.com/ThatCatDev/ep/v2/event"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/weeb-vip/anime-sync/config"
	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"github.com/weeb-vip/anime-sync/internal/services/anime_processor"
)

// TAGS_SOURCE decides whether anime events still derive tags from genres.
// Either way, links synced from media_tag (non-NULL sources) are left alone.
func TestTagsSource(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test")
	}

	database := db.NewDB(config.DBConfig{
		Host: "localhost", Port: 3306, User: "weeb", Password: "mysecretpassword", DataBase: "weeb", SSLMode: "disable",
	})
	sqlDB, err := database.DB.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Ping(), "Database should be accessible")

	cleanup := func() {
		database.DB.Exec("DELETE FROM anime_tags WHERE anime_id LIKE 'tags-source-%'")
		database.DB.Exec("DELETE FROM tags WHERE name LIKE 'tags-source-%'")
		database.DB.Where("id LIKE ?", "tags-source-%").Delete(&anime.Anime{})
	}
	cleanup()
	defer cleanup()

	ctx := logger.WithCtx(context.Background(), zap.NewNop())
	noop := func(context.Context, []byte) error { return nil }

	var mediaTagID int64
	require.NoError(t, database.DB.Raw(
		"INSERT INTO tags (name, slug, category, write_side_id) VALUES ('tags-source-Isekai', 'tags-source-isekai', 'theme', -990001) RETURNING id").
		Scan(&mediaTagID).Error)

	names := func(animeID string) []string {
		var out []string
		require.NoError(t, database.DB.Table("tags").
			Joins("JOIN anime_tags ON anime_tags.tag_id = tags.id").
			Where("anime_tags.anime_id = ?", animeID).Order("tags.name").Pluck("tags.name", &out).Error)
		return out
	}

	run := func(source, animeID, genres string) {
		p := anime_processor.NewAnimeProcessor[*epNats.Message](anime_processor.Options{TagsSource: source}, database, noop, noop)
		title := "Tags Source " + animeID
		_, err := p.Process(ctx, event.Event[*epNats.Message, anime_processor.Payload]{Payload: anime_processor.Payload{
			After: &anime_processor.Schema{ID: animeID, TitleEn: &title, Genres: &genres},
		}})
		require.NoError(t, err)
	}

	for _, source := range []string{"", config.TagsSourceGenres} {
		t.Run("genres ("+source+") derives tags and keeps media_tag links", func(t *testing.T) {
			id := "tags-source-genres" + source
			require.NoError(t, database.DB.Exec(
				"INSERT INTO anime_tags (anime_id, tag_id, score, sources) VALUES (?, ?, 0.5, '{anilist}')", id, mediaTagID).Error)

			run(source, id, `["tags-source-Action","tags-source-Comedy"]`)
			assert.Equal(t, []string{"tags-source-Action", "tags-source-Comedy", "tags-source-Isekai"}, names(id))

			run(source, id, `["tags-source-Action"]`)
			assert.Equal(t, []string{"tags-source-Action", "tags-source-Isekai"}, names(id))
		})
	}

	t.Run("media_tag ignores genres and clears the links they made", func(t *testing.T) {
		id := "tags-source-mt"
		run(config.TagsSourceGenres, id, `["tags-source-Action"]`)
		require.NoError(t, database.DB.Exec(
			"INSERT INTO anime_tags (anime_id, tag_id, score, sources) VALUES (?, ?, 0.5, '{anilist}')", id, mediaTagID).Error)

		run(config.TagsSourceMediaTag, id, `["tags-source-Action","tags-source-Drama"]`)

		assert.Equal(t, []string{"tags-source-Isekai"}, names(id))
		var created int64
		database.DB.Table("tags").Where("name = 'tags-source-Drama'").Count(&created)
		assert.Zero(t, created, "no tag is created from genres")
	})
}
