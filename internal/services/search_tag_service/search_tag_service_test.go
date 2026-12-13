package search_tag_service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/weeb-vip/anime-sync/internal/db/repositories/search_tags"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"github.com/weeb-vip/anime-sync/internal/services/search_tag_service"
)

type fakeRepo struct {
	anime []search_tags.TitleTags
	pages []string // afterIDs asked for
	err   error
}

func (f *fakeRepo) ForAnime(id string) (search_tags.TitleTags, error) {
	return search_tags.TitleTags{ID: id, Names: pq.StringArray{"Isekai"}, Slugs: pq.StringArray{"isekai"}}, f.err
}
func (f *fakeRepo) ForWork(id string) (search_tags.TitleTags, error) {
	// What a title with no rows comes back as if a caller forgot to fill it.
	return search_tags.TitleTags{ID: id}, f.err
}
func (f *fakeRepo) AnimeWithTag(int64) ([]search_tags.TitleTags, error) { return f.anime, f.err }
func (f *fakeRepo) WorksWithTag(int64) ([]search_tags.TitleTags, error) {
	return []search_tags.TitleTags{{ID: "w1"}}, f.err
}
func (f *fakeRepo) AnimePage(after string, limit int) ([]search_tags.TitleTags, error) {
	f.pages = append(f.pages, after)
	var out []search_tags.TitleTags
	for _, t := range f.anime {
		if t.ID > after && len(out) < limit {
			out = append(out, t)
		}
	}
	return out, f.err
}
func (f *fakeRepo) WorkPage(string, int) ([]search_tags.TitleTags, error) { return nil, f.err }

type recorder struct{ sent []search_tag_service.Message }

func (r *recorder) publish(_ context.Context, value []byte) error {
	var m search_tag_service.Message
	if err := json.Unmarshal(value, &m); err != nil {
		return err
	}
	r.sent = append(r.sent, m)
	return nil
}

func ctx() context.Context { return logger.WithCtx(context.Background(), zap.NewNop()) }

func TestRefreshPublishesTheTagsAction(t *testing.T) {
	anime, works := &recorder{}, &recorder{}
	svc := search_tag_service.NewSearchTagService(&fakeRepo{}, anime.publish, works.publish)

	require.NoError(t, svc.RefreshAnime(ctx(), "a1"))
	require.NoError(t, svc.RefreshWork(ctx(), "w1"))

	require.Len(t, anime.sent, 1)
	assert.Equal(t, search_tag_service.Message{
		Action: "tags",
		Data:   search_tag_service.Record{ID: "a1", Tags: []string{"Isekai"}, TagSlugs: []string{"isekai"}},
	}, anime.sent[0])
	require.Len(t, works.sent, 1)
	assert.Equal(t, "w1", works.sent[0].Data.ID)
}

// Null would not clear the attribute the way an empty list does.
func TestNoTagsIsSentAsEmptyLists(t *testing.T) {
	var raw []byte
	svc := search_tag_service.NewSearchTagService(&fakeRepo{}, nil, func(_ context.Context, v []byte) error {
		raw = v
		return nil
	})

	require.NoError(t, svc.RefreshWork(ctx(), "w1"))

	assert.JSONEq(t, `{"action":"tags","data":{"id":"w1","tags":[],"tag_slugs":[]}}`, string(raw))
}

func TestRefreshTagCoversAnimeAndWorks(t *testing.T) {
	anime, works := &recorder{}, &recorder{}
	repo := &fakeRepo{anime: []search_tags.TitleTags{{ID: "a1"}, {ID: "a2"}}}
	svc := search_tag_service.NewSearchTagService(repo, anime.publish, works.publish)

	n, err := svc.RefreshTag(ctx(), 7)

	require.NoError(t, err)
	assert.Equal(t, 3, n)
	assert.Len(t, anime.sent, 2)
	assert.Len(t, works.sent, 1)
}

func TestRepublishAllWalksEveryPage(t *testing.T) {
	anime := &recorder{}
	repo := &fakeRepo{anime: []search_tags.TitleTags{{ID: "a"}, {ID: "b"}, {ID: "c"}, {ID: "d"}}}
	svc := search_tag_service.NewSearchTagService(repo, anime.publish, nil)

	n, err := svc.RepublishAll(ctx(), search_tag_service.KindAnime, 2)

	require.NoError(t, err)
	assert.Equal(t, 4, n)
	assert.Equal(t, []string{"", "b", "d"}, repo.pages, "keyset on the last id of each full page")
	assert.Len(t, anime.sent, 4)
}

func TestRepublishAllStopsOnTheFirstError(t *testing.T) {
	failing := func(context.Context, []byte) error { return errors.New("nats down") }
	repo := &fakeRepo{anime: []search_tags.TitleTags{{ID: "a"}, {ID: "b"}}}
	svc := search_tag_service.NewSearchTagService(repo, failing, nil)

	n, err := svc.RepublishAll(ctx(), search_tag_service.KindAnime, 10)

	assert.Error(t, err)
	assert.Zero(t, n)
}

func TestRepublishAllRejectsBadArguments(t *testing.T) {
	svc := search_tag_service.NewSearchTagService(&fakeRepo{}, nil, nil)

	_, err := svc.RepublishAll(ctx(), "podcast", 10)
	assert.Error(t, err)
	_, err = svc.RepublishAll(ctx(), search_tag_service.KindAnime, 0)
	assert.Error(t, err)
}
