package anime_processor_test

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
	"github.com/weeb-vip/anime-sync/internal/db/repositories/anime"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"github.com/weeb-vip/anime-sync/internal/services/anime_processor"
)

// What goes to the search subject: the bare row with genres, the row plus its
// normalised search tags with media_tag.
func TestSearchPayload(t *testing.T) {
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
		database.DB.Exec("DELETE FROM anime_tags WHERE anime_id LIKE 'search-payload-%'")
		database.DB.Exec("DELETE FROM tags WHERE name LIKE 'search-payload-%'")
		database.DB.Where("id LIKE ?", "search-payload-%").Delete(&anime.Anime{})
	}
	cleanup()
	defer cleanup()

	ctx := logger.WithCtx(context.Background(), zap.NewNop())
	noop := func(context.Context, []byte) error { return nil }

	var isekai, twist int64
	require.NoError(t, database.DB.Raw(
		"INSERT INTO tags (name, slug, category, write_side_id) VALUES ('search-payload-Isekai', 'search-payload-isekai', 'theme', -990101) RETURNING id").
		Scan(&isekai).Error)
	require.NoError(t, database.DB.Raw(
		"INSERT INTO tags (name, slug, category, write_side_id) VALUES ('search-payload-Twist', 'search-payload-twist', 'theme', -990102) RETURNING id").
		Scan(&twist).Error)

	publish := func(source string, schema anime_processor.Schema) []byte {
		var sent []byte
		capture := func(_ context.Context, value []byte) error {
			sent = value
			return nil
		}
		p := anime_processor.NewAnimeProcessor[*epNats.Message](anime_processor.Options{TagsSource: source}, database, capture, noop)
		_, err := p.Process(ctx, event.Event[*epNats.Message, anime_processor.Payload]{Payload: anime_processor.Payload{After: &schema}})
		require.NoError(t, err)
		require.NotNil(t, sent, "nothing published")
		return sent
	}

	t.Run("genres: exactly the row, as before", func(t *testing.T) {
		title, genres := "Search Payload G", `["search-payload-Action"]`
		schema := anime_processor.Schema{ID: "search-payload-g", TitleEn: &title, Genres: &genres}

		got := publish(config.TagsSourceGenres, schema)

		want, err := json.Marshal(anime_processor.ProducerPayload{Action: anime_processor.CreateAction, Data: &schema})
		require.NoError(t, err)
		assert.Equal(t, string(want), string(got))
		assert.NotContains(t, string(got), `"tags"`)
	})

	t.Run("media_tag: the row plus its search tags", func(t *testing.T) {
		id := "search-payload-mt"
		require.NoError(t, database.DB.Exec(
			"INSERT INTO anime_tags (anime_id, tag_id, score, is_spoiler, sources) VALUES (?, ?, 0.8, false, '{anilist}')", id, isekai).Error)
		require.NoError(t, database.DB.Exec(
			"INSERT INTO anime_tags (anime_id, tag_id, score, is_spoiler, sources) VALUES (?, ?, 0.9, true, '{anilist}')", id, twist).Error)
		title, genres := "Search Payload MT", `["search-payload-Action"]`

		got := publish(config.TagsSourceMediaTag, anime_processor.Schema{ID: id, TitleEn: &title, Genres: &genres})

		var decoded struct {
			Action string `json:"action"`
			Data   struct {
				ID       string    `json:"id"`
				TitleEn  string    `json:"title_en"`
				Genres   string    `json:"genres"`
				Tags     *[]string `json:"tags"`
				TagSlugs *[]string `json:"tag_slugs"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(got, &decoded))
		assert.Equal(t, anime_processor.CreateAction, decoded.Action)
		assert.Equal(t, title, decoded.Data.TitleEn, "the row's own fields are all still there")
		require.NotNil(t, decoded.Data.Tags)
		assert.Equal(t, []string{"search-payload-Isekai"}, *decoded.Data.Tags, "spoilers left out")
		assert.Equal(t, []string{"search-payload-isekai"}, *decoded.Data.TagSlugs)
	})

	t.Run("media_tag: an anime with no tags says so with empty lists", func(t *testing.T) {
		title := "Search Payload Empty"

		got := publish(config.TagsSourceMediaTag, anime_processor.Schema{ID: "search-payload-empty", TitleEn: &title})

		assert.Contains(t, string(got), `"tags":[]`)
		assert.Contains(t, string(got), `"tag_slugs":[]`)
	})
}
