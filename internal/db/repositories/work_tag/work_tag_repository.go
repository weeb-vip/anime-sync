// Package work_tag writes work_tags: the scraper's media_tag rows for works
// (manga, light novels). Unlike anime_tags there is no genres-derived
// counterpart, so every row here came from media_tag.
package work_tag

import (
	"github.com/lib/pq"
	"github.com/weeb-vip/anime-sync/internal/db"
)

type WorkTagRepositoryImpl interface {
	Upsert(workID string, tagID int64, score float32, isSpoiler bool, sources []string) error
	Delete(workID string, tagID int64) error
}

type WorkTagRepository struct {
	db *db.DB
}

func NewWorkTagRepository(database *db.DB) WorkTagRepositoryImpl {
	return &WorkTagRepository{db: database}
}

func (r *WorkTagRepository) Upsert(workID string, tagID int64, score float32, isSpoiler bool, sources []string) error {
	if sources == nil {
		sources = []string{}
	}

	return r.db.DB.Exec(`
		INSERT INTO work_tags (work_id, tag_id, score, is_spoiler, sources)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (work_id, tag_id) DO UPDATE
		SET score = EXCLUDED.score, is_spoiler = EXCLUDED.is_spoiler, sources = EXCLUDED.sources`,
		workID, tagID, score, isSpoiler, pq.StringArray(sources)).Error
}

func (r *WorkTagRepository) Delete(workID string, tagID int64) error {
	return r.db.DB.Exec("DELETE FROM work_tags WHERE work_id = ? AND tag_id = ?", workID, tagID).Error
}
