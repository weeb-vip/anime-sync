package media_tag_processor

// Which table a media_tag row belongs to, as the scraper's media_tag_kind
// constraint spells it.
const (
	MediaKindAnime = "anime"
	MediaKindWork  = "work"
)

// Schema mirrors the scraper's `media_tag` table as Debezium emits it.
//
// The primary key is (media_kind, media_id, tag_id), and a delete's "before"
// image carries only those three under the default replica identity -- which
// is all a delete needs.
type Schema struct {
	MediaKind string `json:"media_kind"`
	// uuid, sent as its string form.
	MediaID string `json:"media_id"`
	// The scraper's tag.id, not this store's: resolved through
	// tags.write_side_id.
	TagID   int64    `json:"tag_id"`
	Sources []string `json:"sources"`
	// real, sent as a JSON number.
	Score     float32 `json:"score"`
	IsSpoiler bool    `json:"is_spoiler"`
	UpdatedAt *string `json:"updated_at"`
}

type Source struct {
	Version   string      `json:"version"`
	Connector string      `json:"connector"`
	Name      string      `json:"name"`
	TsMs      int64       `json:"ts_ms"`
	Snapshot  string      `json:"snapshot"`
	Db        string      `json:"db"`
	Sequence  string      `json:"sequence"`
	Schema    string      `json:"schema"`
	Table     string      `json:"table"`
	TxId      int         `json:"txId"`
	Lsn       int         `json:"lsn"`
	Xmin      interface{} `json:"xmin"`
}

type Payload struct {
	Before *Schema `json:"before"`
	After  *Schema `json:"after"`
	Source Source  `json:"source"`
}
