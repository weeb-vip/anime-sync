package work_processor_test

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
	"github.com/weeb-vip/anime-sync/internal/logger"
	"github.com/weeb-vip/anime-sync/internal/services/work_processor"
)

// Skipped with -short; needs anime-api's migrations applied to the local
// database, like the other integration tests here.
func TestWorkSearchPayload(t *testing.T) {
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
		database.DB.Exec("DELETE FROM work_tags WHERE work_id LIKE 'work-payload-%'")
		database.DB.Exec("DELETE FROM work WHERE id LIKE 'work-payload-%'")
		database.DB.Exec("DELETE FROM tags WHERE name LIKE 'work-payload-%'")
	}
	cleanup()
	defer cleanup()

	ctx := logger.WithCtx(context.Background(), zap.NewNop())

	var romance int64
	require.NoError(t, database.DB.Raw(
		"INSERT INTO tags (name, slug, category, write_side_id) VALUES ('work-payload-Romance', 'work-payload-romance', 'genre', -990201) RETURNING id").
		Scan(&romance).Error)
	require.NoError(t, database.DB.Exec(
		"INSERT INTO work_tags (work_id, tag_id, score, sources) VALUES ('work-payload-1', ?, 0.7, '{anilist}')", romance).Error)

	publish := func(source string, payload work_processor.Payload) []byte {
		var sent []byte
		capture := func(_ context.Context, value []byte) error {
			sent = value
			return nil
		}
		p := work_processor.NewWorkProcessor[*epNats.Message](work_processor.Options{TagsSource: source}, database, nil, capture)
		_, err := p.Process(ctx, event.Event[*epNats.Message, work_processor.Payload]{Payload: payload})
		require.NoError(t, err)
		require.NotNil(t, sent)
		return sent
	}

	title := "Work Payload"
	row := work_processor.Schema{ID: "work-payload-1", Type: "MANGA", TitleEn: &title}

	t.Run("genres: the bare row", func(t *testing.T) {
		got := publish(config.TagsSourceGenres, work_processor.Payload{After: &row})

		want, _ := json.Marshal(&work_processor.ProducerPayload{Action: work_processor.UpdateAction, Data: &row})
		assert.Equal(t, string(want), string(got))
	})

	t.Run("media_tag: the row and its tags", func(t *testing.T) {
		got := publish(config.TagsSourceMediaTag, work_processor.Payload{After: &row})

		assert.Contains(t, string(got), `"title_en":"Work Payload"`)
		assert.Contains(t, string(got), `"tags":["work-payload-Romance"]`)
		assert.Contains(t, string(got), `"tag_slugs":["work-payload-romance"]`)
	})

	t.Run("media_tag: a delete carries no tags", func(t *testing.T) {
		got := publish(config.TagsSourceMediaTag, work_processor.Payload{Before: &row})

		assert.Contains(t, string(got), `"action":"delete"`)
		assert.NotContains(t, string(got), `"tags"`)
	})
}
