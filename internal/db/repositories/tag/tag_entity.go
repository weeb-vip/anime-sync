package tag

import (
	"time"
)

// Tag is a row of the read store's tags.
//
// Two kinds share the table. Name-only tags come from anime.genres and have
// no slug, category or write_side_id. Tags synced from the scraper's
// taxonomy carry all of them; WriteSideID is the scraper's tag.id.
type Tag struct {
	ID          int64     `gorm:"column:id;primaryKey;autoIncrement" json:"id"`
	Name        string    `gorm:"column:name;type:varchar(100);uniqueIndex;not null" json:"name"`
	Slug        *string   `gorm:"column:slug" json:"slug"`
	Category    *string   `gorm:"column:category" json:"category"`
	Description *string   `gorm:"column:description" json:"description"`
	IsAdult     bool      `gorm:"column:is_adult" json:"is_adult"`
	ParentID    *int64    `gorm:"column:parent_id" json:"parent_id"`
	WriteSideID *int64    `gorm:"column:write_side_id" json:"write_side_id"`
	CreatedAt   time.Time `gorm:"column:created_at" json:"created_at"`
	UpdatedAt   time.Time `gorm:"column:updated_at" json:"updated_at"`
}

// TableName sets table name
func (Tag) TableName() string {
	return "tags"
}

// WriteSideTag is a tag as the scraper's `tag` table holds it.
type WriteSideTag struct {
	ID          int64
	Slug        string
	Name        string
	Category    string
	Description *string
	IsAdult     bool
	// ParentID is the scraper's id of the parent, not this store's.
	ParentID *int64
}
