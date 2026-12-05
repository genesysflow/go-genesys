package query

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// CursorPage is one page of cursor-paginated rows. Cursor pagination
// scales to arbitrary depth (no OFFSET scan) and stays stable while
// rows are inserted, at the cost of only paging forward.
type CursorPage struct {
	Data       []map[string]any `json:"data"`
	PerPage    int              `json:"per_page"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

// EncodeCursor encodes a cursor value for the client.
//
// A time.Time is marked as one, so DecodeCursor gives it back as a
// time.Time - bound as a time, which the driver formats the way it stores
// the column - rather than as RFC 3339 text, which SQLite would compare,
// as text, with "2026-12-03 23:30:00+00:00" and page wrongly.
func EncodeCursor(value any) string {
	switch t := value.(type) {
	case time.Time:
		value = timeCursor{Time: t.Format(time.RFC3339Nano)}
	case *time.Time:
		if t != nil {
			value = timeCursor{Time: t.Format(time.RFC3339Nano)}
		}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(encoded)
}

// timeCursor is how EncodeCursor writes a time: {"time": "<RFC 3339>"}.
type timeCursor struct {
	Time string `json:"time"`
}

// ErrMalformedCursor is the error DecodeCursor - and so every
// CursorPaginate - returns for a cursor the client tampered with or
// truncated. It answers the request with 400 Bad Request rather than a
// 500, through the HTTP error handler; check for it with errors.Is.
var ErrMalformedCursor = errors.New("query: malformed cursor")

// malformedCursorError is a malformed cursor with what was wrong with it.
// Its StatusCode and Message make it an HTTP error the framework's error
// handler answers with 400.
type malformedCursorError struct{ cause error }

func (e *malformedCursorError) Error() string {
	return ErrMalformedCursor.Error() + ": " + e.cause.Error()
}
func (e *malformedCursorError) Is(target error) bool { return target == ErrMalformedCursor }
func (e *malformedCursorError) Unwrap() error        { return e.cause }
func (e *malformedCursorError) StatusCode() int      { return http.StatusBadRequest }
func (e *malformedCursorError) Message() string      { return "The pagination cursor is malformed." }

// DecodeCursor decodes a client-supplied cursor. A time EncodeCursor
// encoded comes back as a time.Time. A cursor that is not one
// EncodeCursor produced - bad base64, bad JSON, or a JSON object or array,
// which no keyset column holds, other than the form a time takes - is an
// ErrMalformedCursor.
func DecodeCursor(cursor string) (any, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, &malformedCursorError{cause: err}
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, &malformedCursorError{cause: err}
	}
	switch v := value.(type) {
	case map[string]any:
		if text, ok := v["time"].(string); ok && len(v) == 1 {
			at, err := time.Parse(time.RFC3339Nano, text)
			if err != nil {
				return nil, &malformedCursorError{cause: err}
			}
			return at, nil
		}
		return nil, &malformedCursorError{cause: fmt.Errorf("%s is not a column value", raw)}
	case []any:
		return nil, &malformedCursorError{cause: fmt.Errorf("%s is not a column value", raw)}
	}
	return value, nil
}

// CursorPaginate pages forward through rows ordered by a unique column
// (default "id"). Pass the previous page's NextCursor to continue; an
// empty NextCursor means the last page:
//
//	page, _ := db.Table("users").Where("active", true).CursorPaginate(25, cursor)
func (b *Builder) CursorPaginate(perPage int, cursor string, column ...string) (*CursorPage, error) {
	if perPage < 1 {
		perPage = 15
	}
	col := "id"
	if len(column) > 0 && column[0] != "" {
		col = column[0]
	}

	builder := b.Clone().OrderBy(col).Limit(perPage + 1)
	if cursor != "" {
		after, err := DecodeCursor(cursor)
		if err != nil {
			return nil, err
		}
		builder.Where(col, ">", after)
	}

	rows, err := builder.Get()
	if err != nil {
		return nil, err
	}

	page := &CursorPage{PerPage: perPage}
	if len(rows) > perPage {
		rows = rows[:perPage]
		page.NextCursor = EncodeCursor(rows[len(rows)-1][col])
	}
	page.Data = rows
	return page, nil
}
