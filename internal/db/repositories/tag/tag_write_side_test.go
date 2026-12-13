package tag_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/weeb-vip/anime-sync/config"
	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/tag"
)

// The read store's schema is anime-api's (migration 000070 and earlier); run
// those migrations against the database first. Skipped with -short.
func setupWriteSideTestDB(t *testing.T) *db.DB {
	database := db.NewDB(config.DBConfig{
		Host:     "localhost",
		Port:     3306,
		User:     "weeb",
		Password: "mysecretpassword",
		DataBase: "weeb",
		SSLMode:  "disable",
	})
	sqlDB, err := database.DB.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Ping(), "Database should be accessible")

	return database
}

// Write-side ids far from anything real, so cleanup can find them.
const wsBase = int64(-770000)

func strp(s string) *string { return &s }
func i64p(i int64) *int64   { return &i }

func cleanupWriteSide(database *db.DB) {
	database.DB.Exec("DELETE FROM anime_tags WHERE anime_id LIKE 'test-ws-%'")
	database.DB.Exec("DELETE FROM work_tags WHERE work_id LIKE 'test-ws-%'")
	database.DB.Exec("DELETE FROM tags WHERE name LIKE 'test-ws-%' OR write_side_id BETWEEN ? AND ?", wsBase-100, wsBase)
}

func TestTagRepository_UpsertFromWriteSide(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test")
	}

	database := setupWriteSideTestDB(t)
	repo := tag.NewTagRepository(database)
	cleanupWriteSide(database)
	defer cleanupWriteSide(database)

	t.Run("inserts a new tag", func(t *testing.T) {
		got, err := repo.UpsertFromWriteSide(tag.WriteSideTag{
			ID: wsBase - 1, Slug: "test-ws-isekai", Name: "test-ws-Isekai", Category: "theme",
			Description: strp("Transported to another world"),
		})
		require.NoError(t, err)

		assert.NotZero(t, got.ID)
		assert.Equal(t, "test-ws-Isekai", got.Name)
		assert.Equal(t, "test-ws-isekai", *got.Slug)
		assert.Equal(t, "theme", *got.Category)
		assert.Equal(t, wsBase-1, *got.WriteSideID)

		id, ok, err := repo.FindIDByWriteSideID(wsBase - 1)
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, got.ID, id)
	})

	t.Run("updates in place on the next event", func(t *testing.T) {
		first, _, err := repo.FindIDByWriteSideID(wsBase - 1)
		require.NoError(t, err)

		got, err := repo.UpsertFromWriteSide(tag.WriteSideTag{
			ID: wsBase - 1, Slug: "test-ws-isekai", Name: "test-ws-Isekai World", Category: "setting", IsAdult: true,
		})
		require.NoError(t, err)

		assert.Equal(t, first, got.ID)
		assert.Equal(t, "test-ws-Isekai World", got.Name)
		assert.Equal(t, "setting", *got.Category)
		assert.True(t, got.IsAdult)
		assert.Nil(t, got.Description)
	})

	t.Run("adopts the genres row of the same name", func(t *testing.T) {
		legacy, err := repo.FindOrCreate("test-ws-Action")
		require.NoError(t, err)
		require.NoError(t, database.DB.Exec(
			"INSERT INTO anime_tags (anime_id, tag_id, score) VALUES ('test-ws-a1', ?, 1)", legacy.ID).Error)

		got, err := repo.UpsertFromWriteSide(tag.WriteSideTag{
			ID: wsBase - 2, Slug: "test-ws-action", Name: "test-ws-Action", Category: "genre",
		})
		require.NoError(t, err)

		// Same row, so the anime's existing link and the genres path's
		// FindOrCreate both keep pointing at it: no duplicate name.
		assert.Equal(t, legacy.ID, got.ID)
		assert.Equal(t, "test-ws-action", *got.Slug)

		again, err := repo.FindOrCreate("test-ws-Action")
		require.NoError(t, err)
		assert.Equal(t, legacy.ID, again.ID)
	})

	t.Run("renamed onto a genres name, merges that row in", func(t *testing.T) {
		legacy, err := repo.FindOrCreate("test-ws-Sci-Fi")
		require.NoError(t, err)
		require.NoError(t, database.DB.Exec(
			"INSERT INTO anime_tags (anime_id, tag_id, score) VALUES ('test-ws-a2', ?, 1)", legacy.ID).Error)

		synced, err := repo.UpsertFromWriteSide(tag.WriteSideTag{
			ID: wsBase - 3, Slug: "test-ws-sci-fi", Name: "test-ws-Science Fiction", Category: "genre",
		})
		require.NoError(t, err)

		got, err := repo.UpsertFromWriteSide(tag.WriteSideTag{
			ID: wsBase - 3, Slug: "test-ws-sci-fi", Name: "test-ws-Sci-Fi", Category: "genre",
		})
		require.NoError(t, err)

		assert.Equal(t, synced.ID, got.ID)
		assert.Equal(t, "test-ws-Sci-Fi", got.Name)

		var legacyLeft int64
		database.DB.Table("tags").Where("id = ?", legacy.ID).Count(&legacyLeft)
		assert.Zero(t, legacyLeft, "the name-only row is merged away")

		var moved int64
		database.DB.Table("anime_tags").Where("anime_id = 'test-ws-a2' AND tag_id = ?", got.ID).Count(&moved)
		assert.Equal(t, int64(1), moved, "its links move to the synced row")
	})

	t.Run("a name another synced tag holds is disambiguated", func(t *testing.T) {
		_, err := repo.UpsertFromWriteSide(tag.WriteSideTag{
			ID: wsBase - 4, Slug: "test-ws-military-theme", Name: "test-ws-Military", Category: "theme",
		})
		require.NoError(t, err)

		got, err := repo.UpsertFromWriteSide(tag.WriteSideTag{
			ID: wsBase - 5, Slug: "test-ws-military-setting", Name: "test-ws-Military", Category: "setting",
		})
		require.NoError(t, err)

		assert.Equal(t, "test-ws-Military (setting)", got.Name)
	})

	t.Run("resolves the parent to this store's id", func(t *testing.T) {
		parent, _, err := repo.FindIDByWriteSideID(wsBase - 1)
		require.NoError(t, err)

		got, err := repo.UpsertFromWriteSide(tag.WriteSideTag{
			ID: wsBase - 6, Slug: "test-ws-reincarnation", Name: "test-ws-Reincarnation", Category: "theme",
			ParentID: i64p(wsBase - 1),
		})
		require.NoError(t, err)

		require.NotNil(t, got.ParentID)
		assert.Equal(t, parent, *got.ParentID)

		orphan, err := repo.UpsertFromWriteSide(tag.WriteSideTag{
			ID: wsBase - 7, Slug: "test-ws-orphan", Name: "test-ws-Orphan", Category: "theme",
			ParentID: i64p(wsBase - 99),
		})
		require.NoError(t, err)
		assert.Nil(t, orphan.ParentID, "a parent not synced yet stays NULL")
	})
}

func TestTagRepository_DeleteByWriteSideID(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test")
	}

	database := setupWriteSideTestDB(t)
	repo := tag.NewTagRepository(database)
	cleanupWriteSide(database)
	defer cleanupWriteSide(database)

	t.Run("deletes the tag and its media_tag links", func(t *testing.T) {
		got, err := repo.UpsertFromWriteSide(tag.WriteSideTag{ID: wsBase - 10, Slug: "test-ws-gone", Name: "test-ws-Gone", Category: "theme"})
		require.NoError(t, err)
		require.NoError(t, database.DB.Exec(
			"INSERT INTO anime_tags (anime_id, tag_id, sources) VALUES ('test-ws-d1', ?, '{anilist}')", got.ID).Error)
		require.NoError(t, database.DB.Exec(
			"INSERT INTO work_tags (work_id, tag_id, sources) VALUES ('test-ws-w1', ?, '{anilist}')", got.ID).Error)

		require.NoError(t, repo.DeleteByWriteSideID(wsBase-10))

		_, ok, err := repo.FindIDByWriteSideID(wsBase - 10)
		require.NoError(t, err)
		assert.False(t, ok)
		var links int64
		database.DB.Table("anime_tags").Where("tag_id = ?", got.ID).Count(&links)
		assert.Zero(t, links)
		database.DB.Table("work_tags").Where("tag_id = ?", got.ID).Count(&links)
		assert.Zero(t, links)
	})

	t.Run("keeps a tag genres still uses, as name-only", func(t *testing.T) {
		got, err := repo.UpsertFromWriteSide(tag.WriteSideTag{ID: wsBase - 11, Slug: "test-ws-drama", Name: "test-ws-Drama", Category: "genre"})
		require.NoError(t, err)
		require.NoError(t, database.DB.Exec(
			"INSERT INTO anime_tags (anime_id, tag_id) VALUES ('test-ws-d2', ?)", got.ID).Error)

		require.NoError(t, repo.DeleteByWriteSideID(wsBase-11))

		var kept tag.Tag
		require.NoError(t, database.DB.First(&kept, got.ID).Error)
		assert.Equal(t, "test-ws-Drama", kept.Name)
		assert.Nil(t, kept.Slug)
		assert.Nil(t, kept.WriteSideID)
	})

	t.Run("an unknown tag is not an error", func(t *testing.T) {
		assert.NoError(t, repo.DeleteByWriteSideID(wsBase-55))
	})
}
