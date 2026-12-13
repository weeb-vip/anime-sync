package anime_tag

import (
	"time"

	"github.com/lib/pq"
)

type AnimeTag struct {
	AnimeID   string    `gorm:"column:anime_id;type:varchar(36);primaryKey" json:"anime_id"`
	TagID     int64     `gorm:"column:tag_id;primaryKey" json:"tag_id"`
	CreatedAt time.Time `gorm:"column:created_at" json:"created_at"`
	// 0..1. Always 1 for links derived from anime.genres.
	Score     float32 `gorm:"column:score" json:"score"`
	IsSpoiler bool    `gorm:"column:is_spoiler" json:"is_spoiler"`
	// Which sources carry the tag, from media_tag. NULL (nil) marks a link
	// derived from anime.genres: the genres path replaces only those, and
	// media_tag never writes one.
	Sources pq.StringArray `gorm:"column:sources;type:text[]" json:"sources"`
}

// TableName sets table name
func (AnimeTag) TableName() string {
	return "anime_tags"
}
