// Package query provides a fluent, Laravel-style SQL query builder.
package query

import (
	"strconv"
	"strings"
)

// Grammar compiles builder state into SQL for a specific database driver.
//
// Statements are written into a single strings.Builder: identifiers are
// quoted and placeholders numbered straight into it, rather than built as
// separate strings and joined, since a query is compiled on every call.
type Grammar struct {
	driver   string
	postgres bool // $N placeholders rather than ?
}

// NewGrammar creates a grammar for the given driver name
// (pgsql/postgres/postgresql, mysql, sqlite/sqlite3).
func NewGrammar(driver string) *Grammar {
	if driver == "mariadb" {
		driver = "mysql" // MariaDB speaks the MySQL dialect
	}
	switch driver {
	case "pgsql", "postgres", "postgresql":
		return &Grammar{driver: driver, postgres: true}
	}
	return &Grammar{driver: driver}
}

// Grammars shared by the builders New makes for the common drivers, so a
// query does not allocate one. They stay inside the package: NewGrammar
// hands out its own, since a caller holding one of these could overwrite
// it through the pointer and change every builder's SQL.
var (
	sqliteGrammar   = NewGrammar("sqlite")
	mysqlGrammar    = NewGrammar("mysql")
	postgresGrammar = NewGrammar("pgsql")
)

// grammarFor returns the shared grammar for a common driver, or a new one.
func grammarFor(driver string) *Grammar {
	switch driver {
	case "sqlite":
		return sqliteGrammar
	case "mysql", "mariadb":
		return mysqlGrammar
	case "pgsql":
		return postgresGrammar
	}
	return NewGrammar(driver)
}

// Driver returns the driver name the grammar compiles for.
func (g *Grammar) Driver() string {
	return g.driver
}

// isPostgres reports whether the driver uses $N placeholders.
func (g *Grammar) isPostgres() bool {
	return g.postgres
}

// quote is the driver's identifier quote character. SQLite takes the
// backtick, as MySQL does, rather than the standard double quote: under
// SQLite's double-quoted-string fallback a "column" that names no column
// is read as the string 'column', so a misspelt column silently matched
// nothing, while an unknown `column` is always an error.
func (g *Grammar) quote() byte {
	switch g.driver {
	case "mysql", "sqlite", "sqlite3":
		return '`'
	}
	return '"'
}

// postgresPlaceholders holds "$0" to "$127", so the placeholders of all
// but the largest statements cost nothing to produce.
var postgresPlaceholders = func() (p [128]string) {
	for i := range p {
		p[i] = "$" + strconv.Itoa(i)
	}
	return p
}()

// Placeholder returns the bind placeholder for the given 1-based position.
func (g *Grammar) Placeholder(position int) string {
	if !g.postgres {
		return "?"
	}
	if position >= 0 && position < len(postgresPlaceholders) {
		return postgresPlaceholders[position]
	}
	return "$" + strconv.Itoa(position)
}

func (g *Grammar) placeholderTo(sb *strings.Builder, position int) {
	if !g.postgres {
		sb.WriteByte('?')
		return
	}
	writeDollar(sb, position)
}

func writeDollar(sb *strings.Builder, position int) {
	if position >= 0 && position < len(postgresPlaceholders) {
		sb.WriteString(postgresPlaceholders[position])
		return
	}
	var digits [20]byte
	sb.WriteByte('$')
	sb.Write(strconv.AppendInt(digits[:0], int64(position), 10))
}

// Parameterize renders count placeholders starting at the given 1-based position.
func (g *Grammar) Parameterize(start, count int) string {
	var sb strings.Builder
	g.parameterizeTo(&sb, start, count)
	return sb.String()
}

func (g *Grammar) parameterizeTo(sb *strings.Builder, start, count int) {
	for i := 0; i < count; i++ {
		if i > 0 {
			sb.WriteString(", ")
		}
		g.placeholderTo(sb, start+i)
	}
}

// Wrap quotes an identifier, honouring dots ("users.name") and aliases ("u.name as author").
func (g *Grammar) Wrap(identifier string) string {
	var sb strings.Builder
	sb.Grow(len(identifier) + 8)
	g.wrapTo(&sb, identifier)
	return sb.String()
}

func (g *Grammar) wrapTo(sb *strings.Builder, identifier string) {
	if idx := indexAlias(identifier); idx >= 0 {
		g.wrapTo(sb, identifier[:idx])
		sb.WriteString(" AS ")
		g.wrapSegmentTo(sb, identifier[idx+4:])
		return
	}
	for {
		dot := strings.IndexByte(identifier, '.')
		if dot < 0 {
			g.wrapSegmentTo(sb, identifier)
			return
		}
		g.wrapSegmentTo(sb, identifier[:dot])
		sb.WriteByte('.')
		identifier = identifier[dot+1:]
	}
}

// indexAlias returns the index of the first " as " in an identifier, in
// any letter case, or -1.
func indexAlias(identifier string) int {
	for i := 0; i+4 <= len(identifier); i++ {
		if identifier[i] == ' ' && identifier[i+1]|0x20 == 'a' &&
			identifier[i+2]|0x20 == 's' && identifier[i+3] == ' ' {
			return i
		}
	}
	return -1
}

// wrapSegmentTo quotes one dot-separated part of an identifier, doubling
// any quote character inside it.
func (g *Grammar) wrapSegmentTo(sb *strings.Builder, segment string) {
	segment = strings.TrimSpace(segment)
	if segment == "*" {
		sb.WriteByte('*')
		return
	}
	q := g.quote()
	sb.WriteByte(q)
	for {
		i := strings.IndexByte(segment, q)
		if i < 0 {
			break
		}
		sb.WriteString(segment[:i+1])
		sb.WriteByte(q)
		segment = segment[i+1:]
	}
	sb.WriteString(segment)
	sb.WriteByte(q)
}

// WrapTable quotes a table name.
func (g *Grammar) WrapTable(table string) string {
	return g.Wrap(table)
}

// CompileSelect compiles the builder into a SELECT statement and its bindings.
func (g *Grammar) CompileSelect(b *Builder) (string, []any) {
	var sb strings.Builder
	sb.Grow(64 + 24*(len(b.columns)+len(b.wheres)+len(b.joins)+len(b.orders)))
	var bindings []any

	sb.WriteString("SELECT ")
	if b.distinct {
		sb.WriteString("DISTINCT ")
	}
	if len(b.columns) == 0 {
		sb.WriteByte('*')
	}
	for i, c := range b.columns {
		if i > 0 {
			sb.WriteString(", ")
		}
		if c.raw {
			sb.WriteString(c.expr)
			continue
		}
		g.wrapTo(&sb, c.expr)
	}
	sb.WriteString(" FROM ")
	g.wrapTo(&sb, b.table)

	for _, j := range b.joins {
		if j.kind == "CROSS" {
			sb.WriteString(" CROSS JOIN ")
			g.wrapTo(&sb, j.table)
			continue
		}
		sb.WriteByte(' ')
		sb.WriteString(j.kind)
		sb.WriteString(" JOIN ")
		g.wrapTo(&sb, j.table)
		sb.WriteString(" ON ")
		g.wrapTo(&sb, j.first)
		sb.WriteByte(' ')
		sb.WriteString(j.operator)
		sb.WriteByte(' ')
		g.wrapTo(&sb, j.second)
	}

	if !wheresCompileEmpty(b.wheres) {
		sb.WriteString(" WHERE ")
		bindings = g.compileWheresTo(&sb, b.wheres, len(bindings), bindings)
	}

	if len(b.groups) > 0 {
		sb.WriteString(" GROUP BY ")
		for i, c := range b.groups {
			if i > 0 {
				sb.WriteString(", ")
			}
			if c.raw == "" {
				g.wrapTo(&sb, c.column)
				continue
			}
			if g.postgres {
				g.renumberTo(&sb, c.raw, len(bindings))
			} else {
				sb.WriteString(c.raw)
			}
			bindings = append(bindings, c.values...)
		}
	}

	if !wheresCompileEmpty(b.havings) {
		sb.WriteString(" HAVING ")
		bindings = g.compileWheresTo(&sb, b.havings, len(bindings), bindings)
	}

	// Unions come before ORDER BY / LIMIT, which then apply to the
	// combined result (standard SQL and Laravel semantics).
	for _, u := range b.unions {
		unionSQL, unionBindings := u.builder.grammar.CompileSelect(u.builder)
		if u.all {
			sb.WriteString(" UNION ALL ")
		} else {
			sb.WriteString(" UNION ")
		}
		// The union part is compiled with its own numbering. SQL compiled
		// for PostgreSQL has its $N turned back into ?, and only on
		// PostgreSQL are the ? renumbered to follow the bindings already
		// written; the other drivers take plain ? (MySQL rejects $N). SQL
		// that already uses ? is left as it is, so literal text such as
		// '$1' in it survives.
		if u.builder.grammar.postgres {
			unionSQL = neutralizePlaceholders(unionSQL)
		}
		if g.postgres {
			g.renumberTo(&sb, unionSQL, len(bindings))
		} else {
			sb.WriteString(unionSQL)
		}
		bindings = append(bindings, unionBindings...)
	}

	if len(b.orders) > 0 {
		sb.WriteString(" ORDER BY ")
		for i, o := range b.orders {
			if i > 0 {
				sb.WriteString(", ")
			}
			if o.raw != "" {
				sb.WriteString(o.raw)
				continue
			}
			g.wrapTo(&sb, o.column)
			if strings.EqualFold(o.direction, "desc") {
				sb.WriteString(" DESC")
			} else {
				sb.WriteString(" ASC")
			}
		}
	}

	if b.limit >= 0 {
		sb.WriteString(" LIMIT ")
		sb.WriteString(strconv.Itoa(b.limit))
	} else if b.offset > 0 && !g.postgres {
		// SQLite and MySQL reject OFFSET without LIMIT; emit the
		// driver's "no limit" sentinel so Skip() alone still works.
		if g.driver == "mysql" {
			sb.WriteString(" LIMIT 18446744073709551615")
		} else {
			sb.WriteString(" LIMIT -1")
		}
	}
	if b.offset > 0 {
		sb.WriteString(" OFFSET ")
		sb.WriteString(strconv.Itoa(b.offset))
	}

	if lock := g.compileLock(b.lock); lock != "" {
		sb.WriteByte(' ')
		sb.WriteString(lock)
	}

	return sb.String(), bindings
}

// wheresCompileEmpty reports whether a where list compiles to no SQL at
// all, so its WHERE or HAVING keyword is left out. Every clause writes
// something except a raw one with empty SQL, and every clause after the
// first writes its AND/OR, so only an empty list or a lone empty raw
// clause compiles to nothing.
func wheresCompileEmpty(wheres []where) bool {
	switch len(wheres) {
	case 0:
		return true
	case 1:
		return wheres[0].kind == whereRaw && wheres[0].rawSQL == ""
	}
	return false
}

// compileWheres compiles a list of where clauses; offset is the number of
// bindings already consumed (for positional placeholders).
func (g *Grammar) compileWheres(wheres []where, offset int) (string, []any) {
	if len(wheres) == 0 {
		return "", nil
	}
	var sb strings.Builder
	bindings := g.compileWheresTo(&sb, wheres, offset, nil)
	return sb.String(), bindings
}

// compileWheresTo writes a list of where clauses to sb and returns
// bindings with theirs appended; offset is the number of bindings already
// consumed (for positional placeholders).
func (g *Grammar) compileWheresTo(sb *strings.Builder, wheres []where, offset int, bindings []any) []any {
	position := offset

	for i, w := range wheres {
		if i > 0 {
			sb.WriteByte(' ')
			sb.WriteString(w.boolean)
			sb.WriteByte(' ')
		}

		switch w.kind {
		case whereBasic:
			g.wrapTo(sb, w.column)
			sb.WriteByte(' ')
			sb.WriteString(w.operator)
			sb.WriteByte(' ')
			g.placeholderTo(sb, position+1)
			bindings = append(bindings, w.value)
			position++
		case whereColumn:
			g.wrapTo(sb, w.column)
			sb.WriteByte(' ')
			sb.WriteString(w.operator)
			sb.WriteByte(' ')
			g.wrapTo(sb, w.valueColumn)
		case whereIn, whereNotIn:
			if len(w.values) == 0 {
				// An empty IN list matches nothing; NOT IN matches everything.
				if w.kind == whereIn {
					sb.WriteString("1 = 0")
				} else {
					sb.WriteString("1 = 1")
				}
				continue
			}
			g.wrapTo(sb, w.column)
			if w.kind == whereNotIn {
				sb.WriteString(" NOT IN (")
			} else {
				sb.WriteString(" IN (")
			}
			g.parameterizeTo(sb, position+1, len(w.values))
			sb.WriteByte(')')
			bindings = append(bindings, w.values...)
			position += len(w.values)
		case whereNull:
			g.wrapTo(sb, w.column)
			sb.WriteString(" IS NULL")
		case whereNotNull:
			g.wrapTo(sb, w.column)
			sb.WriteString(" IS NOT NULL")
		case whereBetween:
			g.wrapTo(sb, w.column)
			sb.WriteString(" BETWEEN ")
			g.placeholderTo(sb, position+1)
			sb.WriteString(" AND ")
			g.placeholderTo(sb, position+2)
			bindings = append(bindings, w.values[0], w.values[1])
			position += 2
		case whereRaw:
			if g.postgres {
				g.renumberTo(sb, w.rawSQL, position)
			} else {
				sb.WriteString(w.rawSQL)
			}
			bindings = append(bindings, w.values...)
			position += len(w.values)
		case whereNested:
			before := len(bindings)
			sb.WriteByte('(')
			bindings = g.compileWheresTo(sb, w.nested, position, bindings)
			sb.WriteByte(')')
			position += len(bindings) - before
		}
	}

	return bindings
}

// renumberTo writes raw SQL to sb with each ? rewritten to $N, numbered
// on from offset. A ? byte is never part of a multi-byte UTF-8 sequence,
// so the scan can go byte by byte and copy everything else unchanged.
func (g *Grammar) renumberTo(sb *strings.Builder, raw string, offset int) {
	n := offset
	for {
		i := strings.IndexByte(raw, '?')
		if i < 0 {
			sb.WriteString(raw)
			return
		}
		sb.WriteString(raw[:i])
		n++
		writeDollar(sb, n)
		raw = raw[i+1:]
	}
}

// CompileInsert compiles an INSERT for one or more rows sharing the same columns.
func (g *Grammar) CompileInsert(table string, columns []string, rows int) string {
	var sb strings.Builder
	sb.Grow(32 + 16*len(columns) + rows*(4+5*len(columns)))
	sb.WriteString("INSERT INTO ")
	g.wrapTo(&sb, table)
	sb.WriteString(" (")
	for i, c := range columns {
		if i > 0 {
			sb.WriteString(", ")
		}
		g.wrapTo(&sb, c)
	}
	sb.WriteString(") VALUES ")
	position := 0
	for r := 0; r < rows; r++ {
		if r > 0 {
			sb.WriteString(", ")
		}
		sb.WriteByte('(')
		g.parameterizeTo(&sb, position+1, len(columns))
		sb.WriteByte(')')
		position += len(columns)
	}
	return sb.String()
}

// CompileUpdate compiles an UPDATE statement; where bindings follow set bindings.
func (g *Grammar) CompileUpdate(b *Builder, columns []string) (string, []any) {
	var sb strings.Builder
	sb.WriteString("UPDATE ")
	g.wrapTo(&sb, b.table)
	sb.WriteString(" SET ")
	for i, c := range columns {
		if i > 0 {
			sb.WriteString(", ")
		}
		g.wrapTo(&sb, c)
		sb.WriteString(" = ")
		g.placeholderTo(&sb, i+1)
	}

	bindings := g.compileWriteWheresTo(&sb, b.wheres, len(columns))
	return sb.String(), bindings
}

// CompileDelete compiles a DELETE statement.
func (g *Grammar) CompileDelete(b *Builder) (string, []any) {
	var sb strings.Builder
	sb.WriteString("DELETE FROM ")
	g.wrapTo(&sb, b.table)
	bindings := g.compileWriteWheresTo(&sb, b.wheres, 0)
	return sb.String(), bindings
}

// compileWriteWheresTo writes the WHERE clause of an UPDATE or DELETE.
// A where list that compiles to nothing still returns its bindings: a
// lone raw clause with empty SQL but bindings then fails at the driver
// over the binding count, where dropping them would run the statement
// against every row.
func (g *Grammar) compileWriteWheresTo(sb *strings.Builder, wheres []where, offset int) []any {
	if wheresCompileEmpty(wheres) {
		if len(wheres) == 1 {
			return append([]any(nil), wheres[0].values...)
		}
		return nil
	}
	sb.WriteString(" WHERE ")
	return g.compileWheresTo(sb, wheres, offset, nil)
}
