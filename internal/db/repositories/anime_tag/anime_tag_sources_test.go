package anime_tag_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/weeb-vip/anime-sync/config"
	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/anime_tag"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/tag"
)

func setupSourcesTestDB(t *testing.T) *db.DB {
	database := db.NewDB(config.DBConfig{
		Host: "localhost", Port: 3306, User: "weeb", Password: "mysecretpassword", DataBase: "weeb", SSLMode: "disable",
	})
	sqlDB, err := database.DB.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Ping(), "Database should be accessible")

	return database
}

type link struct {
	TagID   int64
	Score   float32
	Sources *string
}

func linksFor(t *testing.T, database *db.DB, animeID string) map[int64]link {
	var rows []link
	require.NoError(t, database.DB.Raw(
		"SELECT tag_id, score, sources::text AS sources FROM anime_tags WHERE anime_id = ?", animeID).Scan(&rows).Error)
	out := map[int64]link{}
	for _, r := range rows {
		out[r.TagID] = r
	}
	return out
}

// Genres-derived links (NULL sources) and media_tag links share anime_tags
// while media_tag backfills; each path must leave the other's alone.
func TestAnimeTagRepository_GenresAndMediaTagCoexist(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test")
	}

	database := setupSourcesTestDB(t)
	tags := tag.NewTagRepository(database)
	repo := anime_tag.NewAnimeTagRepository(database)

	cleanup := func() {
		database.DB.Exec("DELETE FROM anime_tags WHERE anime_id LIKE 'test-src-%'")
		database.DB.Exec("DELETE FROM tags WHERE name LIKE 'test-src-%'")
	}
	cleanup()
	defer cleanup()

	action, err := tags.FindOrCreate("test-src-Action")
	require.NoError(t, err)
	comedy, err := tags.FindOrCreate("test-src-Comedy")
	require.NoError(t, err)
	isekai, err := tags.FindOrCreate("test-src-Isekai")
	require.NoError(t, err)

	const anime = "test-src-a1"

	require.NoError(t, repo.SetTagsForAnime(anime, []int64{action.ID, comedy.ID}))
	got := linksFor(t, database, anime)
	require.Len(t, got, 2)
	assert.Nil(t, got[action.ID].Sources, "genres links have NULL sources")
	assert.Equal(t, float32(1), got[action.ID].Score, "and score 1, not GORM's zero")

	// media_tag takes over Action and adds Isekai.
	require.NoError(t, repo.UpsertMediaTag(anime, action.ID, 0.75, false, []string{"myanimelist", "anilist"}))
	require.NoError(t, repo.UpsertMediaTag(anime, isekai.ID, 0.5, true, nil))

	got = linksFor(t, database, anime)
	require.Len(t, got, 3)
	require.NotNil(t, got[action.ID].Sources)
	assert.Equal(t, "{myanimelist,anilist}", *got[action.ID].Sources)
	assert.Equal(t, float32(0.75), got[action.ID].Score)
	require.NotNil(t, got[isekai.ID].Sources)
	assert.Equal(t, "{}", *got[isekai.ID].Sources, "never NULL from media_tag")

	// Genres drop Action and Comedy: only the genres-owned Comedy goes.
	require.NoError(t, repo.SetTagsForAnime(anime, []int64{action.ID}))
	got = linksFor(t, database, anime)
	assert.Len(t, got, 2)
	assert.Contains(t, got, action.ID)
	assert.Contains(t, got, isekai.ID)
	assert.Equal(t, float32(0.75), got[action.ID].Score, "a genre already linked from media_tag is not rewritten")

	require.NoError(t, repo.SetTagsForAnime(anime, []int64{comedy.ID}))
	require.NoError(t, repo.DeleteGenreTagsForAnime(anime))
	got = linksFor(t, database, anime)
	assert.Len(t, got, 2)
	assert.NotContains(t, got, comedy.ID)
}
