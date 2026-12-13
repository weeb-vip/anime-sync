package anime_tag

import (
	"github.com/lib/pq"
	"github.com/weeb-vip/anime-sync/internal/db"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AnimeTagRepositoryImpl interface {
	SetTagsForAnime(animeID string, tagIDs []int64) error
	GetTagIDsForAnime(animeID string) ([]int64, error)
	AddTagToAnime(animeID string, tagID int64) error
	RemoveTagFromAnime(animeID string, tagID int64) error
	DeleteAllTagsForAnime(animeID string) error

	// UpsertMediaTag writes one link from the scraper's media_tag, replacing
	// score, spoiler flag and sources if the link exists -- including a
	// genres-derived one, which becomes a media_tag link.
	UpsertMediaTag(animeID string, tagID int64, score float32, isSpoiler bool, sources []string) error
	// DeleteGenreTagsForAnime removes the links derived from anime.genres,
	// leaving those from media_tag.
	DeleteGenreTagsForAnime(animeID string) error
}

type AnimeTagRepository struct {
	db *db.DB
}

func NewAnimeTagRepository(db *db.DB) AnimeTagRepositoryImpl {
	return &AnimeTagRepository{db: db}
}

// SetTagsForAnime replaces the anime's genres-derived tags with tagIDs.
//
// Only links with NULL sources are replaced: those are the ones this path
// writes. Links synced from media_tag carry their sources and are left as they
// are, and a tag already linked from media_tag is not linked a second time.
func (r *AnimeTagRepository) SetTagsForAnime(animeID string, tagIDs []int64) error {
	return r.db.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("anime_id = ? AND sources IS NULL", animeID).Delete(&AnimeTag{}).Error; err != nil {
			return err
		}

		if len(tagIDs) == 0 {
			return nil
		}

		animeTags := make([]AnimeTag, len(tagIDs))
		for i, tagID := range tagIDs {
			animeTags[i] = genreLink(animeID, tagID)
		}

		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&animeTags).Error
	})
}

// genreLink is a link as the genres path writes it. Score is set explicitly:
// GORM sends a zero float rather than leaving the column to its default.
func genreLink(animeID string, tagID int64) AnimeTag {
	return AnimeTag{
		AnimeID: animeID,
		TagID:   tagID,
		Score:   1,
	}
}

// GetTagIDsForAnime returns all tag IDs associated with an anime
func (r *AnimeTagRepository) GetTagIDsForAnime(animeID string) ([]int64, error) {
	var animeTags []AnimeTag
	err := r.db.DB.Where("anime_id = ?", animeID).Find(&animeTags).Error
	if err != nil {
		return nil, err
	}

	tagIDs := make([]int64, len(animeTags))
	for i, at := range animeTags {
		tagIDs[i] = at.TagID
	}
	return tagIDs, nil
}

// AddTagToAnime adds a single tag to an anime
func (r *AnimeTagRepository) AddTagToAnime(animeID string, tagID int64) error {
	animeTag := genreLink(animeID, tagID)
	return r.db.DB.Create(&animeTag).Error
}

// RemoveTagFromAnime removes a single tag from an anime
func (r *AnimeTagRepository) RemoveTagFromAnime(animeID string, tagID int64) error {
	return r.db.DB.Where("anime_id = ? AND tag_id = ?", animeID, tagID).Delete(&AnimeTag{}).Error
}

// DeleteAllTagsForAnime removes all tags for an anime
func (r *AnimeTagRepository) DeleteAllTagsForAnime(animeID string) error {
	return r.db.DB.Where("anime_id = ?", animeID).Delete(&AnimeTag{}).Error
}

func (r *AnimeTagRepository) UpsertMediaTag(animeID string, tagID int64, score float32, isSpoiler bool, sources []string) error {
	if sources == nil {
		// Never NULL from here: NULL is what marks a genres-derived link.
		sources = []string{}
	}

	return r.db.DB.Exec(`
		INSERT INTO anime_tags (anime_id, tag_id, score, is_spoiler, sources)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (anime_id, tag_id) DO UPDATE
		SET score = EXCLUDED.score, is_spoiler = EXCLUDED.is_spoiler, sources = EXCLUDED.sources`,
		animeID, tagID, score, isSpoiler, pq.StringArray(sources)).Error
}

func (r *AnimeTagRepository) DeleteGenreTagsForAnime(animeID string) error {
	return r.db.DB.Where("anime_id = ? AND sources IS NULL", animeID).Delete(&AnimeTag{}).Error
}
