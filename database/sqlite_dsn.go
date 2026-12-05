package database

import (
	"net/url"
	"strconv"
	"strings"
)

// DefaultSQLiteBusyTimeout is the busy_timeout, in milliseconds, every
// SQLite connection gets unless its DSN sets one: how long a statement
// waits for another connection's lock - a second queue worker, a
// request racing a scheduled task - before failing with SQLITE_BUSY.
const DefaultSQLiteBusyTimeout = 5000

// sqliteDSN adds the framework's connection defaults to a SQLite DSN -
// a bare path ("storage/app.db", ":memory:") or a URI ("file:app.db?
// mode=rwc"). Each is added only when the DSN does not set it already,
// so a parameter the application chose always wins:
//
//   - _time_format=sqlite and _timezone=UTC write time.Time values as
//     "2006-01-02 15:04:05.999999999+00:00" in UTC - text SQLite's date
//     functions understand and that compares correctly as a string -
//     instead of Go's time.String() form in whatever zone the value had.
//   - _busy_timeout waits out another connection's lock (see
//     DefaultSQLiteBusyTimeout).
//   - _foreign_keys=1 when foreignKeys is set, on every pooled
//     connection rather than the one an Exec happened to use.
//
// The user's own query text is kept byte for byte; the defaults are
// appended to it.
func sqliteDSN(dsn string, foreignKeys bool) string {
	if dsn == "" {
		// An empty name is a private temporary database; the driver only
		// reads parameters after a non-empty name, so give it one that
		// means the same.
		dsn = ":memory:"
	}

	rawQuery := ""
	if i := strings.IndexByte(dsn, '?'); i >= 0 {
		rawQuery = dsn[i+1:]
	}
	set, _ := url.ParseQuery(rawQuery) // a malformed query is the driver's to report
	has := func(keys ...string) bool {
		for _, key := range keys {
			if _, ok := set[key]; ok {
				return true
			}
		}
		return false
	}
	hasPragma := func(name string) bool {
		for _, p := range set["_pragma"] {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(p)), name) {
				return true
			}
		}
		return false
	}

	// _dqs is left alone: turning SQLite's double-quoted-string fallback
	// off would break views and triggers that existing database files
	// define with "string" literals, and raw SQL that relies on it. The
	// grammars quote identifiers with backticks instead, which an unknown
	// name never falls back from. A new application can still opt in with
	// _dqs=0.
	var add []string
	if !has("_time_format") {
		add = append(add, "_time_format=sqlite")
	}
	if !has("_timezone") {
		add = append(add, "_timezone=UTC")
	}
	if !has("_busy_timeout", "_timeout") && !hasPragma("busy_timeout") {
		add = append(add, "_busy_timeout="+strconv.Itoa(DefaultSQLiteBusyTimeout))
	}
	if foreignKeys && !has("_foreign_keys", "_fk") && !hasPragma("foreign_keys") {
		add = append(add, "_foreign_keys=1")
	}
	if len(add) == 0 {
		return dsn
	}

	sep := "?"
	switch {
	case !strings.Contains(dsn, "?"):
		// A bare path; a trailing "&" is part of the file's name.
	case strings.HasSuffix(dsn, "?") || strings.HasSuffix(dsn, "&"):
		sep = ""
	default:
		sep = "&"
	}
	return dsn + sep + strings.Join(add, "&")
}
