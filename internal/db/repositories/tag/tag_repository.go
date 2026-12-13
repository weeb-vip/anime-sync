package tag

import (
	"fmt"

	"github.com/weeb-vip/anime-sync/internal/db"
	"gorm.io/gorm"
)

type TagRepositoryImpl interface {
	FindOrCreate(name string) (*Tag, error)
	FindByName(name string) (*Tag, error)
	FindByNames(names []string) ([]Tag, error)
	Create(tag *Tag) error

	// The scraper's taxonomy, synced from its `tag` table.
	UpsertFromWriteSide(t WriteSideTag) (*Tag, error)
	DeleteByWriteSideID(writeSideID int64) error
	FindIDByWriteSideID(writeSideID int64) (int64, bool, error)
	// FindByWriteSideID is the synced row for the scraper's tag, or nil.
	FindByWriteSideID(writeSideID int64) (*Tag, error)
}

type TagRepository struct {
	db *db.DB
}

func NewTagRepository(db *db.DB) TagRepositoryImpl {
	return &TagRepository{db: db}
}

func (r *TagRepository) FindOrCreate(name string) (*Tag, error) {
	var tag Tag
	err := r.db.DB.Where("name = ?", name).FirstOrCreate(&tag, Tag{Name: name}).Error
	if err != nil {
		return nil, err
	}
	return &tag, nil
}

func (r *TagRepository) FindByName(name string) (*Tag, error) {
	var tag Tag
	err := r.db.DB.Where("name = ?", name).First(&tag).Error
	if err != nil {
		return nil, err
	}
	return &tag, nil
}

func (r *TagRepository) FindByNames(names []string) ([]Tag, error) {
	var tags []Tag
	err := r.db.DB.Where("name IN ?", names).Find(&tags).Error
	if err != nil {
		return nil, err
	}
	return tags, nil
}

func (r *TagRepository) Create(tag *Tag) error {
	return r.db.DB.Create(tag).Error
}

// FindIDByWriteSideID returns this store's id for the scraper's tag id, and
// false if that tag has not been synced.
func (r *TagRepository) FindIDByWriteSideID(writeSideID int64) (int64, bool, error) {
	var ids []int64
	err := r.db.DB.Model(&Tag{}).Where("write_side_id = ?", writeSideID).Limit(1).Pluck("id", &ids).Error
	if err != nil || len(ids) == 0 {
		return 0, false, err
	}

	return ids[0], true, nil
}

func (r *TagRepository) FindByWriteSideID(writeSideID int64) (*Tag, error) {
	var rows []Tag
	if err := r.db.DB.Where("write_side_id = ?", writeSideID).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}

	return &rows[0], nil
}

// UpsertFromWriteSide writes a scraper tag into tags and returns the row.
//
// The row it writes, in order of preference:
//
//  1. The one already synced for this tag (same write_side_id).
//  2. A name-only row from anime.genres with exactly this name, adopted: it
//     gains the slug, category and write_side_id. Without this "Action" would
//     exist twice -- once per path -- and Anime.tags would list it twice.
//  3. A new row.
//
// When 1 exists and a name-only row also holds the name (a tag renamed onto a
// genre name), the name-only row is merged in: its links move across and it
// is deleted, so the name stays unique and the genres path finds this row.
//
// tags.name is unique here and not in the scraper, so a name another synced
// tag already holds is disambiguated with the category, then the slug.
func (r *TagRepository) UpsertFromWriteSide(in WriteSideTag) (*Tag, error) {
	var out Tag

	err := r.db.DB.Transaction(func(tx *gorm.DB) error {
		var self Tag
		found := false
		res := tx.Where("write_side_id = ?", in.ID).Limit(1).Find(&self)
		if res.Error != nil {
			return res.Error
		}
		found = res.RowsAffected > 0

		var legacy Tag
		res = tx.Where("name = ? AND write_side_id IS NULL AND slug IS NULL", in.Name).Limit(1).Find(&legacy)
		if res.Error != nil {
			return res.Error
		}
		legacyFound := res.RowsAffected > 0

		switch {
		case !found && legacyFound:
			self = legacy
			found = true
		case found && legacyFound && legacy.ID != self.ID:
			if err := mergeInto(tx, legacy.ID, self.ID); err != nil {
				return err
			}
		}

		name, err := availableName(tx, in, self.ID)
		if err != nil {
			return err
		}

		var parentID *int64
		if in.ParentID != nil {
			var ids []int64
			if err := tx.Model(&Tag{}).Where("write_side_id = ?", *in.ParentID).Limit(1).Pluck("id", &ids).Error; err != nil {
				return err
			}
			// A parent not synced yet stays NULL until this tag's next event.
			// Tag events share one subject, and the scraper's foreign key means
			// the parent's insert committed first, so this is rare.
			if len(ids) > 0 {
				parentID = &ids[0]
			}
		}

		slug, category, writeSideID := in.Slug, in.Category, in.ID
		values := map[string]interface{}{
			"name":          name,
			"slug":          &slug,
			"category":      &category,
			"description":   in.Description,
			"is_adult":      in.IsAdult,
			"parent_id":     parentID,
			"write_side_id": &writeSideID,
		}

		if found {
			if err := tx.Model(&Tag{}).Where("id = ?", self.ID).Updates(values).Error; err != nil {
				return err
			}

			return tx.First(&out, self.ID).Error
		}

		out = Tag{
			Name:        name,
			Slug:        &slug,
			Category:    &category,
			Description: in.Description,
			IsAdult:     in.IsAdult,
			ParentID:    parentID,
			WriteSideID: &writeSideID,
		}

		return tx.Create(&out).Error
	})
	if err != nil {
		return nil, err
	}

	return &out, nil
}

// availableName is in.Name unless a row other than selfID holds it, then
// "Name (category)", then "Name (slug)". The slug is unique in the scraper, so
// the last is only ever taken by a tag deliberately named that way.
func availableName(tx *gorm.DB, in WriteSideTag, selfID int64) (string, error) {
	candidates := []string{
		in.Name,
		fmt.Sprintf("%s (%s)", in.Name, in.Category),
		fmt.Sprintf("%s (%s)", in.Name, in.Slug),
	}

	for _, candidate := range candidates {
		var count int64
		if err := tx.Model(&Tag{}).Where("name = ? AND id <> ?", candidate, selfID).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return candidate, nil
		}
	}

	return "", fmt.Errorf("no free name for tag %q (slug %q)", in.Name, in.Slug)
}

// mergeInto moves every link and child of tag `from` onto tag `to` and
// deletes `from`. A title linked to both keeps the link it already had to
// `to`.
func mergeInto(tx *gorm.DB, from, to int64) error {
	statements := []string{
		`INSERT INTO anime_tags (anime_id, tag_id, created_at, score, is_spoiler, sources)
		 SELECT anime_id, @to, created_at, score, is_spoiler, sources FROM anime_tags WHERE tag_id = @from
		 ON CONFLICT (anime_id, tag_id) DO NOTHING`,
		`DELETE FROM anime_tags WHERE tag_id = @from`,
		`INSERT INTO work_tags (work_id, tag_id, created_at, score, is_spoiler, sources)
		 SELECT work_id, @to, created_at, score, is_spoiler, sources FROM work_tags WHERE tag_id = @from
		 ON CONFLICT (work_id, tag_id) DO NOTHING`,
		`DELETE FROM work_tags WHERE tag_id = @from`,
		`UPDATE tags SET parent_id = @to WHERE parent_id = @from`,
		`DELETE FROM tags WHERE id = @from`,
	}

	args := map[string]interface{}{"from": from, "to": to}
	for _, statement := range statements {
		if err := tx.Exec(statement, args).Error; err != nil {
			return err
		}
	}

	return nil
}

// DeleteByWriteSideID removes a scraper tag that was deleted.
//
// Its media_tag links go with it: the scraper cascades those deletes and they
// arrive as events of their own, but on another subject and in no particular
// order, so this does not wait for them. Links derived from anime.genres do
// not belong to the scraper, so a tag that still has some is not deleted but
// demoted back to name-only, and the genres path carries on using it.
//
// Deleting a tag that was never synced is not an error.
func (r *TagRepository) DeleteByWriteSideID(writeSideID int64) error {
	return r.db.DB.Transaction(func(tx *gorm.DB) error {
		var ids []int64
		if err := tx.Model(&Tag{}).Where("write_side_id = ?", writeSideID).Limit(1).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		id := ids[0]

		if err := tx.Exec("DELETE FROM anime_tags WHERE tag_id = ? AND sources IS NOT NULL", id).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM work_tags WHERE tag_id = ?", id).Error; err != nil {
			return err
		}
		// The scraper sets its children's parent_id to NULL too; this just
		// does not wait for those events.
		if err := tx.Exec("UPDATE tags SET parent_id = NULL WHERE parent_id = ?", id).Error; err != nil {
			return err
		}

		var genreLinks int64
		if err := tx.Table("anime_tags").Where("tag_id = ?", id).Count(&genreLinks).Error; err != nil {
			return err
		}

		if genreLinks > 0 {
			return tx.Model(&Tag{}).Where("id = ?", id).Updates(map[string]interface{}{
				"slug":          nil,
				"category":      nil,
				"description":   nil,
				"is_adult":      false,
				"parent_id":     nil,
				"write_side_id": nil,
			}).Error
		}

		return tx.Exec("DELETE FROM tags WHERE id = ?", id).Error
	})
}
