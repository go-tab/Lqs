package engine

import "errors"

// ErrBusy is returned when the worker queue is full.
var ErrBusy = errors.New("duckdb worker is busy")

// ErrUnsafeSQL is returned when the SQL guard rejects a statement.
var ErrUnsafeSQL = errors.New("SQL contains forbidden statements or file reads")

// Attachment describes a remote database or file that should be available to the query.
type Attachment struct {
	Alias    string `json:"alias"`
	Type     string `json:"type"`
	DSN      string `json:"dsn,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	// Query is the source-side SQL used by generic ODBC attachments (DM / SQL Server).
	// The worker exposes its result as a view named Alias.
	Query       string `json:"query,omitempty"`
	Path        string `json:"path,omitempty"`
	Sheet       string `json:"sheet,omitempty"`
	Range       string `json:"range,omitempty"`
	Header      bool   `json:"header,omitempty"`
	Materialize bool   `json:"materialize,omitempty"`
}

// QueryRequest is the payload accepted by the worker.
type QueryRequest struct {
	SQL         string       `json:"sql"`
	Attachments []Attachment `json:"attachments,omitempty"`
	Extensions  []string     `json:"extensions,omitempty"`
	TimeoutMS   int          `json:"timeout_ms,omitempty"`
	MaxRows     int          `json:"max_rows,omitempty"`
}

// QueryResult is the normalized result returned to the main backend.
type QueryResult struct {
	Columns    []string         `json:"columns"`
	Rows       []map[string]any `json:"rows"`
	RowCount   int              `json:"row_count"`
	Truncated  bool             `json:"truncated"`
	DurationMS int64            `json:"duration_ms"`
}
