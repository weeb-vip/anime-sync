// Package search_tags reads the tags a title is indexed for search under.
//
// Which tags count: links synced from the scraper's media_tag (sources not
// NULL) that are not spoilers. Genres-derived links (sources NULL) are left
// out even while they still exist -- the anime consumer only removes them anime
// by anime as events arrive -- so search shows the normalised tags as soon as
// it is switched over, not once every anime has had an event. Adult tags are
// included like any other: they are ordinary tags here.
//
// Tags are ordered by score, strongest first, then by name: the frontend shows
// the first few of a result's tags, and those should be the ones that most
// describe it.
package search_tags

import (
	"fmt"

	"github.com/lib/pq"
	"github.com/weeb-vip/anime-sync/internal/db"
)

// TitleTags is one title's search tags: display names and, separately, slugs.
//
// Names are the read store's tags.name, which is what anime-api shows -- so a
// search facet and the tag on the title's page always read the same, even
// where a clashing name had to be disambiguated here.
type TitleTags struct {
	ID    string         `gorm:"column:id"`
	Names pq.StringArray `gorm:"column:names;type:text[]"`
	Slugs pq.StringArray `gorm:"column:slugs;type:text[]"`
}

type SearchTagRepositoryImpl interface {
	ForAnime(animeID string) (TitleTags, error)
	ForWork(workID string) (TitleTags, error)

	// AnimeWithTag and WorksWithTag return every title carrying tagID (as a
	// search tag), each with its full list: what a rename has to re-send.
	AnimeWithTag(tagID int64) ([]TitleTags, error)
	WorksWithTag(tagID int64) ([]TitleTags, error)

	// AnimePage and WorkPage walk every title, those with no tags included,
	// in id order after afterID ("" for the first page).
	AnimePage(afterID string, limit int) ([]TitleTags, error)
	WorkPage(afterID string, limit int) ([]TitleTags, error)
}

type SearchTagRepository struct {
	db *db.DB
}

func NewSearchTagRepository(database *db.DB) SearchTagRepositoryImpl {
	return &SearchTagRepository{db: database}
}

// kind names one title table and its link table. Fixed identifiers, never
// input, so formatting them into SQL is safe.
type kind struct {
	titles string
	links  string
	key    string
}

var (
	animeKind = kind{titles: "anime", links: "anime_tags", key: "anime_id"}
	workKind  = kind{titles: "work", links: "work_tags", key: "work_id"}
)

// aggregates is the select list shared by every query: the names and slugs of
// the search tags joined in as l (links) and t (tags). FILTER keeps a title
// with no tags (all NULLs from the outer join) as two empty arrays.
const aggregates = `
	COALESCE(array_agg(t.name ORDER BY l.score DESC, t.name) FILTER (WHERE t.id IS NOT NULL), '{}') AS names,
	COALESCE(array_agg(t.slug ORDER BY l.score DESC, t.name) FILTER (WHERE t.slug IS NOT NULL), '{}') AS slugs`

// searchLink is the join condition that makes a link a search tag.
const searchLink = `l.sources IS NOT NULL AND NOT l.is_spoiler`

func (r *SearchTagRepository) ForAnime(animeID string) (TitleTags, error) {
	return r.forTitle(animeKind, animeID)
}

func (r *SearchTagRepository) ForWork(workID string) (TitleTags, error) {
	return r.forTitle(workKind, workID)
}

func (r *SearchTagRepository) forTitle(k kind, id string) (TitleTags, error) {
	out := TitleTags{ID: id, Names: pq.StringArray{}, Slugs: pq.StringArray{}}

	var rows []TitleTags
	err := r.db.DB.Raw(fmt.Sprintf(`
		SELECT l.%[2]s AS id, %[3]s
		FROM %[1]s l JOIN tags t ON t.id = l.tag_id
		WHERE l.%[2]s = ? AND %[4]s
		GROUP BY l.%[2]s`, k.links, k.key, aggregates, searchLink), id).Scan(&rows).Error
	if err != nil {
		return out, err
	}
	if len(rows) > 0 {
		out.Names, out.Slugs = rows[0].Names, rows[0].Slugs
	}

	return out, nil
}

func (r *SearchTagRepository) AnimeWithTag(tagID int64) ([]TitleTags, error) {
	return r.withTag(animeKind, tagID)
}

func (r *SearchTagRepository) WorksWithTag(tagID int64) ([]TitleTags, error) {
	return r.withTag(workKind, tagID)
}

func (r *SearchTagRepository) withTag(k kind, tagID int64) ([]TitleTags, error) {
	var rows []TitleTags
	err := r.db.DB.Raw(fmt.Sprintf(`
		SELECT l.%[2]s AS id, %[3]s
		FROM %[1]s l JOIN tags t ON t.id = l.tag_id
		WHERE %[4]s AND l.%[2]s IN (
			SELECT l.%[2]s FROM %[1]s l WHERE l.tag_id = ? AND %[4]s
		)
		GROUP BY l.%[2]s
		ORDER BY l.%[2]s`, k.links, k.key, aggregates, searchLink), tagID).Scan(&rows).Error

	return rows, err
}

func (r *SearchTagRepository) AnimePage(afterID string, limit int) ([]TitleTags, error) {
	return r.page(animeKind, afterID, limit)
}

func (r *SearchTagRepository) WorkPage(afterID string, limit int) ([]TitleTags, error) {
	return r.page(workKind, afterID, limit)
}

// page is keyset pagination over the titles table, so a walk of the whole
// catalogue costs the same per page at the end as at the start.
func (r *SearchTagRepository) page(k kind, afterID string, limit int) ([]TitleTags, error) {
	var rows []TitleTags
	err := r.db.DB.Raw(fmt.Sprintf(`
		WITH page AS (
			SELECT id FROM %[1]s WHERE id > ? ORDER BY id LIMIT ?
		)
		SELECT p.id, %[4]s
		FROM page p
		LEFT JOIN %[2]s l ON l.%[3]s = p.id AND %[5]s
		LEFT JOIN tags t ON t.id = l.tag_id
		GROUP BY p.id
		ORDER BY p.id`, k.titles, k.links, k.key, aggregates, searchLink), afterID, limit).Scan(&rows).Error

	return rows, err
}
