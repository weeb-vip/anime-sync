package tag_processor

// Schema mirrors the scraper's `tag` table as Debezium emits it.
//
// On a delete only the primary key is certain to be filled: the table keeps
// Postgres' default replica identity, so the "before" image carries id and
// leaves the rest null. Nothing here needs more than the id to delete.
type Schema struct {
	ID          int64   `json:"id"`
	Slug        string  `json:"slug"`
	Name        string  `json:"name"`
	Category    string  `json:"category"`
	Description *string `json:"description"`
	IsAdult     bool    `json:"is_adult"`
	ParentID    *int64  `json:"parent_id"`
	// timestamptz, which Debezium sends as an ISO string
	// (io.debezium.time.ZonedTimestamp), not epoch micros. Not read; declared
	// so the payload unmarshals.
	CreatedAt *string `json:"created_at"`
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
