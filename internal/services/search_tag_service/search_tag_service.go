// Package search_tag_service tells the search index when a title's tags
// change, without re-sending the title.
//
// A tag change is far more frequent than a change to the title itself -- a
// retag is a handful of media_tag events, a tag rename touches every title
// carrying it -- and the consumers that see them (media_tag and tag) hold no
// title row to rebuild a whole document from. So they publish a small record
// instead: the title's id and its search tags as they now stand, read back
// from this store after the write. algolia-sync applies it as a partial update
// of tags and tag_slugs.
//
// It goes on the same subject as the title's full documents (algolia-sync for
// anime, algolia-sync-work for works), not one of its own. algolia-sync
// consumes a subject in order and queues it in order, so a tags record and a
// full document for the same title are applied in the order they were
// published -- and each was read from this store just before it was
// published. On separate subjects the two could be consumed at different
// speeds and an older tag list could land after a newer document.
//
// Only used with TAGS_SOURCE=media_tag. With genres the index's anime tags are
// MyAnimeList's genre names, and these records would overwrite them.
package search_tag_service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/weeb-vip/anime-sync/internal/db/repositories/search_tags"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"go.uber.org/zap"
)

// TagsAction is the action algolia-sync applies as a partial tags update.
const TagsAction = "tags"

// Kind is which index a title belongs to.
type Kind string

const (
	KindAnime Kind = "anime"
	KindWork  Kind = "work"
)

// Message is what goes onto the search subject. The envelope is the one full
// documents use, so algolia-sync's consumer reads both with one type.
type Message struct {
	Action string `json:"action"`
	Data   Record `json:"data"`
}

// Record is a title's search tags. Both lists are always present, empty
// rather than null, so "no tags" clears the attribute.
type Record struct {
	ID       string   `json:"id"`
	Tags     []string `json:"tags"`
	TagSlugs []string `json:"tag_slugs"`
}

// NewRecord builds a Record from what the repository read.
func NewRecord(t search_tags.TitleTags) Record {
	r := Record{ID: t.ID, Tags: []string(t.Names), TagSlugs: []string(t.Slugs)}
	if r.Tags == nil {
		r.Tags = []string{}
	}
	if r.TagSlugs == nil {
		r.TagSlugs = []string{}
	}

	return r
}

// Publisher sends an encoded message to one subject.
type Publisher func(ctx context.Context, value []byte) error

type SearchTagService interface {
	// RefreshAnime and RefreshWork publish one title's current search tags.
	RefreshAnime(ctx context.Context, animeID string) error
	RefreshWork(ctx context.Context, workID string) error
	// RefreshTag publishes the current search tags of every title carrying
	// tagID (this store's id), for a rename. Returns how many it published.
	RefreshTag(ctx context.Context, tagID int64) (int, error)
	// RepublishAll publishes every title of kind, pageSize at a time,
	// including titles with no tags. Returns how many it published.
	RepublishAll(ctx context.Context, kind Kind, pageSize int) (int, error)
}

type SearchTagServiceImpl struct {
	Repository   search_tags.SearchTagRepositoryImpl
	PublishAnime Publisher
	PublishWork  Publisher
}

func NewSearchTagService(repository search_tags.SearchTagRepositoryImpl, publishAnime, publishWork Publisher) SearchTagService {
	return &SearchTagServiceImpl{
		Repository:   repository,
		PublishAnime: publishAnime,
		PublishWork:  publishWork,
	}
}

func (s *SearchTagServiceImpl) RefreshAnime(ctx context.Context, animeID string) error {
	t, err := s.Repository.ForAnime(animeID)
	if err != nil {
		return err
	}

	return s.publish(ctx, s.PublishAnime, t)
}

func (s *SearchTagServiceImpl) RefreshWork(ctx context.Context, workID string) error {
	t, err := s.Repository.ForWork(workID)
	if err != nil {
		return err
	}

	return s.publish(ctx, s.PublishWork, t)
}

// RefreshTag reads every affected title's list in one query per kind and then
// publishes them one by one: a widely used tag can be on thousands of titles,
// and a query each would make a rename take minutes.
func (s *SearchTagServiceImpl) RefreshTag(ctx context.Context, tagID int64) (int, error) {
	anime, err := s.Repository.AnimeWithTag(tagID)
	if err != nil {
		return 0, err
	}
	works, err := s.Repository.WorksWithTag(tagID)
	if err != nil {
		return 0, err
	}

	published := 0
	for _, t := range anime {
		if err := s.publish(ctx, s.PublishAnime, t); err != nil {
			return published, err
		}
		published++
	}
	for _, t := range works {
		if err := s.publish(ctx, s.PublishWork, t); err != nil {
			return published, err
		}
		published++
	}

	return published, nil
}

func (s *SearchTagServiceImpl) RepublishAll(ctx context.Context, kind Kind, pageSize int) (int, error) {
	log := logger.FromCtx(ctx)

	var (
		page    func(afterID string, limit int) ([]search_tags.TitleTags, error)
		publish Publisher
	)
	switch kind {
	case KindAnime:
		page, publish = s.Repository.AnimePage, s.PublishAnime
	case KindWork:
		page, publish = s.Repository.WorkPage, s.PublishWork
	default:
		return 0, fmt.Errorf("unknown kind %q", kind)
	}
	if pageSize <= 0 {
		return 0, fmt.Errorf("page size must be positive, got %d", pageSize)
	}

	published := 0
	after := ""
	for {
		titles, err := page(after, pageSize)
		if err != nil {
			return published, err
		}
		for _, t := range titles {
			if err := s.publish(ctx, publish, t); err != nil {
				return published, err
			}
			published++
		}
		if len(titles) < pageSize {
			break
		}
		after = titles[len(titles)-1].ID
		log.Info("Republished search tags", zap.String("kind", string(kind)), zap.Int("published", published), zap.String("after", after))
	}

	return published, nil
}

func (s *SearchTagServiceImpl) publish(ctx context.Context, publish Publisher, t search_tags.TitleTags) error {
	encoded, err := json.Marshal(Message{Action: TagsAction, Data: NewRecord(t)})
	if err != nil {
		return err
	}

	return publish(ctx, encoded)
}
