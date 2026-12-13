package search_tags_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/weeb-vip/anime-sync/config"
	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/search_tags"
)

// The read store's schema is anime-api's (migration 000070 and earlier); run
// those migrations against the database first. Skipped with -short.
func setupDB(t *testing.T) *db.DB {
	database := db.NewDB(config.DBConfig{
		Host: "localhost", Port: 3306, User: "weeb", Password: "mysecretpassword", DataBase: "weeb", SSLMode: "disable",
	})
	sqlDB, err := database.DB.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Ping(), "Database should be accessible")

	return database
}

// Ids sort after every uuid, so a page starting at "test-st-" begins with these.
const (
	animeA = "test-st-anime-a"
	animeB = "test-st-anime-b"
	animeC = "test-st-anime-c" // no tags at all
	workA  = "test-st-work-a"
)

func seed(t *testing.T, database *db.DB) (isekai, romance, action, spoiler int64) {
	cleanup(database)

	insertTag := func(name string, slug *string, writeSide *int64) int64 {
		var id int64
		require.NoError(t, database.DB.Raw(
			"INSERT INTO tags (name, slug, write_side_id, is_adult) VALUES (?, ?, ?, ?) RETURNING id",
			name, slug, writeSide, name == "test-st-Romance").Scan(&id).Error)
		return id
	}
	s := func(v string) *string { return &v }
	w := func(v int64) *int64 { return &v }

	isekai = insertTag("test-st-Isekai", s("test-st-isekai"), w(-660001))
	romance = insertTag("test-st-Romance", s("test-st-romance"), w(-660002))
	action = insertTag("test-st-Action", nil, nil) // name-only, from genres
	spoiler = insertTag("test-st-Twist", s("test-st-twist"), w(-660003))

	for _, id := range []string{animeA, animeB, animeC} {
		require.NoError(t, database.DB.Exec("INSERT INTO anime (id) VALUES (?)", id).Error)
	}
	require.NoError(t, database.DB.Exec("INSERT INTO work (id) VALUES (?)", workA).Error)

	exec := func(q string, args ...interface{}) { require.NoError(t, database.DB.Exec(q, args...).Error) }
	// A: two media_tag links (romance weaker), a genres link and a spoiler.
	exec("INSERT INTO anime_tags (anime_id, tag_id, score, is_spoiler, sources) VALUES (?, ?, 0.9, false, '{anilist}')", animeA, isekai)
	exec("INSERT INTO anime_tags (anime_id, tag_id, score, is_spoiler, sources) VALUES (?, ?, 0.4, false, '{}')", animeA, romance)
	exec("INSERT INTO anime_tags (anime_id, tag_id, score) VALUES (?, ?, 1)", animeA, action)
	exec("INSERT INTO anime_tags (anime_id, tag_id, score, is_spoiler, sources) VALUES (?, ?, 1, true, '{anilist}')", animeA, spoiler)
	// B: romance only.
	exec("INSERT INTO anime_tags (anime_id, tag_id, score, is_spoiler, sources) VALUES (?, ?, 0.5, false, '{kitsu}')", animeB, romance)
	exec("INSERT INTO work_tags (work_id, tag_id, score, is_spoiler, sources) VALUES (?, ?, 0.7, false, '{anilist}')", workA, romance)

	return
}

func cleanup(database *db.DB) {
	database.DB.Exec("DELETE FROM anime_tags WHERE anime_id LIKE 'test-st-%'")
	database.DB.Exec("DELETE FROM work_tags WHERE work_id LIKE 'test-st-%'")
	database.DB.Exec("DELETE FROM anime WHERE id LIKE 'test-st-%'")
	database.DB.Exec("DELETE FROM work WHERE id LIKE 'test-st-%'")
	database.DB.Exec("DELETE FROM tags WHERE name LIKE 'test-st-%'")
}

func TestSearchTagRepository(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test")
	}

	database := setupDB(t)
	_, romance, _, _ := seed(t, database)
	defer cleanup(database)

	repo := search_tags.NewSearchTagRepository(database)

	t.Run("a title's search tags: media_tag only, no spoilers, strongest first", func(t *testing.T) {
		got, err := repo.ForAnime(animeA)
		require.NoError(t, err)

		assert.Equal(t, []string{"test-st-Isekai", "test-st-Romance"}, []string(got.Names))
		assert.Equal(t, []string{"test-st-isekai", "test-st-romance"}, []string(got.Slugs))
	})

	t.Run("a title with no search tags gets empty lists, not nil", func(t *testing.T) {
		got, err := repo.ForAnime(animeC)
		require.NoError(t, err)

		assert.Equal(t, animeC, got.ID)
		assert.NotNil(t, got.Names)
		assert.Empty(t, got.Names)
		assert.NotNil(t, got.Slugs)
	})

	t.Run("works read work_tags", func(t *testing.T) {
		got, err := repo.ForWork(workA)
		require.NoError(t, err)

		assert.Equal(t, []string{"test-st-Romance"}, []string(got.Names))
	})

	t.Run("every title carrying a tag, each with its whole list", func(t *testing.T) {
		got, err := repo.AnimeWithTag(romance)
		require.NoError(t, err)

		require.Len(t, got, 2)
		assert.Equal(t, animeA, got[0].ID)
		assert.Equal(t, []string{"test-st-Isekai", "test-st-Romance"}, []string(got[0].Names))
		assert.Equal(t, animeB, got[1].ID)

		works, err := repo.WorksWithTag(romance)
		require.NoError(t, err)
		require.Len(t, works, 1)
		assert.Equal(t, workA, works[0].ID)
	})

	t.Run("pages walk every title, untagged ones included", func(t *testing.T) {
		first, err := repo.AnimePage("test-st-", 2)
		require.NoError(t, err)
		require.Len(t, first, 2)
		assert.Equal(t, animeA, first[0].ID)
		assert.Equal(t, animeB, first[1].ID)
		assert.Equal(t, []string{"test-st-Romance"}, []string(first[1].Names))

		// Limit 1: other tests' rows can sort after these.
		second, err := repo.AnimePage(first[1].ID, 1)
		require.NoError(t, err)
		require.Len(t, second, 1)
		assert.Equal(t, animeC, second[0].ID)
		assert.Empty(t, second[0].Names)

		works, err := repo.WorkPage("test-st-", 1)
		require.NoError(t, err)
		require.Len(t, works, 1)
		assert.Equal(t, workA, works[0].ID)
	})
}
