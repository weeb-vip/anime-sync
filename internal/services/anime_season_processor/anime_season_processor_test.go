package anime_season_processor_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ThatCatDev/ep/v2/event"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/anime_season"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"github.com/weeb-vip/anime-sync/internal/services/anime_season_processor"
)

type fakeRepository struct {
	upserted  []*anime_season.AnimeSeason
	deleted   []*anime_season.AnimeSeason
	upsertErr error
	deleteErr error
}

func (f *fakeRepository) Upsert(s *anime_season.AnimeSeason) error {
	f.upserted = append(f.upserted, s)
	return f.upsertErr
}

func (f *fakeRepository) Delete(s *anime_season.AnimeSeason) error {
	f.deleted = append(f.deleted, s)
	return f.deleteErr
}

// The driver message type is irrelevant to the processor; any type will do.
type driverMessage struct{}

func newProcessor(repo *fakeRepository, opt anime_season_processor.Options) anime_season_processor.AnimeSeasonProcessor[driverMessage] {
	return &anime_season_processor.AnimeSeasonProcessorImpl[driverMessage]{
		Repository: repo,
		Options:    opt,
	}
}

func ctx() context.Context {
	return logger.WithCtx(context.Background(), zap.NewNop())
}

func season(id, animeID, name string) *anime_season_processor.Schema {
	return &anime_season_processor.Schema{
		ID:      id,
		Season:  name,
		Status:  "confirmed",
		AnimeID: &animeID,
	}
}

func run(t *testing.T, p anime_season_processor.AnimeSeasonProcessor[driverMessage], payload anime_season_processor.Payload) error {
	t.Helper()
	_, err := p.Process(ctx(), event.Event[driverMessage, anime_season_processor.Payload]{Payload: payload})
	return err
}

func TestProcess_CreateUpsertsTheSeason(t *testing.T) {
	repo := &fakeRepository{}
	p := newProcessor(repo, anime_season_processor.Options{})

	require.NoError(t, run(t, p, anime_season_processor.Payload{After: season("s-1", "a-1", "WINTER_2026")}))

	require.Len(t, repo.upserted, 1)
	assert.Equal(t, "s-1", repo.upserted[0].ID)
	assert.Equal(t, "WINTER_2026", repo.upserted[0].Season)
	assert.Equal(t, anime_season.StatusConfirmed, repo.upserted[0].Status)
	require.NotNil(t, repo.upserted[0].AnimeID)
	assert.Equal(t, "a-1", *repo.upserted[0].AnimeID)
	assert.Empty(t, repo.deleted)
}

func TestProcess_UpdateUpsertsTheNewRow(t *testing.T) {
	repo := &fakeRepository{}
	p := newProcessor(repo, anime_season_processor.Options{})

	require.NoError(t, run(t, p, anime_season_processor.Payload{
		Before: season("s-1", "a-1", "WINTER_2026"),
		After:  season("s-1", "a-1", "SPRING_2026"),
	}))

	require.Len(t, repo.upserted, 1)
	assert.Equal(t, "SPRING_2026", repo.upserted[0].Season)
	assert.Empty(t, repo.deleted)
}

func TestProcess_DeleteRemovesTheSeason(t *testing.T) {
	repo := &fakeRepository{}
	p := newProcessor(repo, anime_season_processor.Options{})

	require.NoError(t, run(t, p, anime_season_processor.Payload{Before: season("s-1", "a-1", "WINTER_2026")}))

	require.Len(t, repo.deleted, 1)
	assert.Equal(t, "s-1", repo.deleted[0].ID)
	assert.Empty(t, repo.upserted)
}

func TestProcess_RepositoryErrorsPropagate(t *testing.T) {
	boom := errors.New("boom")

	t.Run("create", func(t *testing.T) {
		p := newProcessor(&fakeRepository{upsertErr: boom}, anime_season_processor.Options{})
		assert.ErrorIs(t, run(t, p, anime_season_processor.Payload{After: season("s-1", "a-1", "WINTER_2026")}), boom)
	})
	t.Run("update", func(t *testing.T) {
		p := newProcessor(&fakeRepository{upsertErr: boom}, anime_season_processor.Options{})
		assert.ErrorIs(t, run(t, p, anime_season_processor.Payload{
			Before: season("s-1", "a-1", "WINTER_2026"),
			After:  season("s-1", "a-1", "SPRING_2026"),
		}), boom)
	})
	t.Run("delete", func(t *testing.T) {
		p := newProcessor(&fakeRepository{deleteErr: boom}, anime_season_processor.Options{})
		assert.ErrorIs(t, run(t, p, anime_season_processor.Payload{Before: season("s-1", "a-1", "WINTER_2026")}), boom)
	})
	t.Run("delete tolerated with NoErrorOnDelete", func(t *testing.T) {
		p := newProcessor(&fakeRepository{deleteErr: boom}, anime_season_processor.Options{NoErrorOnDelete: true})
		assert.NoError(t, run(t, p, anime_season_processor.Payload{Before: season("s-1", "a-1", "WINTER_2026")}))
	})
}

// A season row is not an anime. It used to be published onto the anime search
// feed, where it became a record with no title, slug or type keyed by the
// season's id. The constructor taking no producer is what stops that; this
// pins the constructor's shape so a producer cannot be wired back in without
// this test being revisited.
func TestNewAnimeSeasonProcessor_TakesNoSearchProducer(t *testing.T) {
	var _ func(anime_season_processor.Options, *db.DB) anime_season_processor.AnimeSeasonProcessor[driverMessage] = anime_season_processor.NewAnimeSeasonProcessor[driverMessage]
}
