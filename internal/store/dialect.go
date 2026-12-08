package store

import (
	"encoding/json"
	"fmt"
	"strings"
)

// DriverType identifies the database backend.
type DriverType string

const (
	DriverSQLite   DriverType = "sqlite"
	DriverPostgres DriverType = "postgres"
)

// Dialect encapsulates SQL syntax differences between database backends.
// The Store calls dialect methods to generate backend-specific SQL fragments.
type Dialect interface {
	// Driver returns the driver type.
	Driver() DriverType

	// Placeholder returns the nth parameter placeholder (1-indexed).
	// SQLite: "?", PostgreSQL: "$1", "$2", etc.
	Placeholder(n int) string

	// Rebind converts a query with "?" placeholders to the dialect's format.
	// For SQLite this is a no-op. For PostgreSQL, "?" becomes "$1", "$2", etc.
	Rebind(query string) string

	// JSONExtractText returns SQL to extract a text value from a JSON column.
	// SQLite: json_extract(col, '$.key')
	// PostgreSQL: col->>'key'
	JSONExtractText(column, key string) string

	// JSONExtractPath returns SQL to extract a value at a dotted path from a JSON column.
	// SQLite: json_extract(col, '$.path.to.key')
	// PostgreSQL: col #>> '{path,to,key}'
	JSONExtractPath(column, path string) string

	// JSONFieldText, JSONFieldEquals and JSONFieldOrder read an item field
	// value by its JSON type, identically on both dialects (BUG-3221; the
	// rule is in dialect_fieldvalue.go). Use them, not JSONExtractText,
	// wherever a field value is compared, counted, grouped, sorted or shown.
	JSONFieldText(column, key string) string
	JSONFieldEquals(column, key, arg string) (string, []any)
	// JSONFieldEqualsParts is JSONFieldEquals in two halves: the STRING
	// branch, which leads with the bare extract compared to the argument so an
	// expression index on that extract stays usable, and the non-string
	// branch (numbers, booleans), "" when the argument can match neither.
	JSONFieldEqualsParts(column, key, arg string) (str string, strArgs []any, other string, otherArgs []any)
	JSONFieldOrder(column, key, dir string) string

	// JSONSet returns SQL to set a value at a path in a JSON column.
	// SQLite: json_set(col, '$.key', ?)
	// PostgreSQL: jsonb_set(col::jsonb, '{key}', ?::jsonb)
	// Returns the SQL fragment and any extra placeholders used.
	JSONSet(column, key string) string

	// JSONRemove returns SQL to remove a key from a JSON column.
	// SQLite: json_remove(col, '$.key')
	// PostgreSQL: col::jsonb - 'key'
	JSONRemove(column, key string) string

	// Now returns the SQL expression for the current UTC timestamp.
	// SQLite: datetime('now')
	// PostgreSQL: NOW() AT TIME ZONE 'UTC'
	Now() string

	// NowRFC3339 returns the SQL expression for current UTC time in RFC3339 format.
	// SQLite: strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
	// PostgreSQL: TO_CHAR(NOW() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
	NowRFC3339() string

	// GroupConcat returns SQL for string aggregation with a separator.
	// SQLite: GROUP_CONCAT(DISTINCT expr)
	// PostgreSQL: STRING_AGG(DISTINCT expr, ',')
	GroupConcat(expr string, distinct bool) string

	// OctetLength returns SQL for the BYTE length of a text-ish column, as the
	// driver will hand it to Scan.
	//
	// The distinction matters here rather than being pedantry: event_outbox
	// payload is TEXT on SQLite and JSONB on Postgres, and JSONB is a parsed
	// representation whose ::text rendering is normalized (whitespace stripped,
	// object keys reordered, duplicate keys collapsed). So the stored byte count
	// and the scanned byte count are not the same number on Postgres. This
	// measures the SCANNED one on both dialects — octet_length of the TEXT for
	// SQLite, octet_length of the ::text rendering for Postgres — because every
	// caller of this is deciding whether it can afford to Scan the value, not
	// how much disk it occupies.
	//
	// SQLite's octet_length() requires 3.43+; the bundled library is 3.53.3.
	OctetLength(column string) string

	// BoolToInt converts a Go bool to a query parameter value.
	// SQLite: 0/1 (integers)
	// PostgreSQL: true/false (native booleans)
	BoolToInt(b bool) interface{}

	// ILike returns the case-insensitive LIKE operator.
	// SQLite: LIKE (case-insensitive by default)
	// PostgreSQL: ILIKE
	ILike() string

	// Concat returns SQL to concatenate string expressions.
	// SQLite: expr1 || expr2
	// PostgreSQL: expr1 || expr2 (same, but useful as abstraction point)
	Concat(exprs ...string) string

	// FTSMatch returns the full-text search predicate and its arguments.
	// SQLite quotes tokens and prefixes the last eligible part. PostgreSQL
	// preserves both whole-word legs (BUG-842) and adds an eligible prefix leg.
	FTSMatch(table, column, query string) (string, []interface{})

	// FTSSnippet returns highlighted snippet SQL and its arguments.
	// PostgreSQL uses the same tsquery as FTSMatch; SQLite uses the MATCH context.
	FTSSnippet(ftsTable string, colIndex int, sourceColumn, query string) (string, []interface{})

	// FTSColumnMatched returns SQL that is 1 when one indexed column matches
	// the query and 0 otherwise, so a search can say which column matched
	// without reading the snippet text, which stored text can imitate.
	// SQLite compares the column snippet with and without highlight markers
	// inside the MATCH context: they differ in length only when a marker was
	// inserted. PostgreSQL does the same with two headlines whose markers
	// differ in length, using the same tsquery as FTSMatch; sourceColumn must
	// be the expression the search vector indexes for that column.
	FTSColumnMatched(ftsTable string, colIndex int, sourceColumn, query string) (string, []interface{})

	// FTSRank returns relevance SQL and its arguments.
	// PostgreSQL uses the same tsquery as FTSMatch; SQLite uses the MATCH context.
	FTSRank(table, column, query string) (string, []interface{})

	// JSONArrayContains returns SQL + the arg to check if a JSON array column
	// contains a given text value, compared exactly (case and all).
	// SQLite: a json_each element of type text equal to the arg, on a valid
	// JSON array (a malformed row matches nothing rather than erroring).
	// PostgreSQL: "column::jsonb @> ?::jsonb" with the arg json-encoded as a
	// one-element array.
	// BUG-3706: SQLite used LIKE '%"value"%', so % and _ in a tag were
	// wildcards, case was ignored, and a tag holding a quote never matched;
	// Postgres built the JSON by hand, so a quote made invalid JSON and
	// `a","b` asked for two elements.
	JSONArrayContains(column, value string) (string, interface{})

	// JSONArrayElements returns a FROM-clause table-function fragment that
	// unnests a JSON text-array column into one row per element, plus the
	// expression yielding each element's text value. Intended as a comma
	// cross-join: `FROM items i, <fromExpr> WHERE ...` selecting <valueExpr>.
	// SQLite:   fromExpr "json_each(i.tags) je",                                valueExpr "je.value"
	// PostgreSQL: fromExpr "jsonb_array_elements_text(i.tags::jsonb) AS je(value)", valueExpr "je.value"
	JSONArrayElements(column, alias string) (fromExpr, valueExpr string)

	// DateBucket returns a SQL expression that truncates an RFC3339 UTC
	// timestamp TEXT column to the start of its bucket, as a sortable TEXT
	// label, for GROUP BY in time-series reports (PLAN-1628). granularity is
	// "hour" or "day".
	//
	// Implemented via fixed-width substring on both engines: every timestamp
	// in the schema is stored as UTC RFC3339 ("YYYY-MM-DDTHH:MM:SSZ", see
	// dialect.NowRFC3339), so "day" = chars 1-10 and "hour" = chars 1-13 are
	// exact and identical across SQLite and Postgres — and avoid SQLite's
	// fragile parsing of the trailing 'Z'. Coarser granularities (week/month)
	// need real date math and would diverge here to strftime (SQLite) vs
	// date_trunc/to_char (Postgres); they're added when a window needs them.
	DateBucket(column, granularity string) string

	// EpochSeconds returns a SQL expression that is the UTC whole-second Unix
	// epoch of an RFC3339 TEXT column (TASK-4689). A numeric offset ("+02:00")
	// and fractional seconds are honoured, so two stamps naming the same second
	// compare equal whatever their spelling; fractions are dropped, not rounded.
	// SQLite:     CAST(strftime('%s', col) AS INTEGER). NULL on text strftime
	//             cannot read; it also reads forms beyond RFC3339 (a space for
	//             the T, no zone), as UTC.
	// PostgreSQL: the timestamptz cast, guarded by an RFC3339 shape regex, so
	//             text of any other shape is NULL. The regex checks shape, not
	//             range: a well-shaped impossible instant (month 13, Feb 30)
	//             still reaches the cast and fails the query. Only server-minted
	//             stamps reach these columns, so none exists.
	EpochSeconds(column string) string

	// ForUpdate returns the row-lock clause for SELECT queries:
	// SQLite: "" (single-writer transactions; FOR UPDATE is a syntax error)
	// PostgreSQL: " FOR UPDATE"
	ForUpdate() string

	// LowerText returns SQL that lowercases expr with Unicode case folding so
	// comparisons against Go strings.ToLower arguments match identically on
	// SQLite and PostgreSQL.
	// SQLite: pad_lower(expr) (built-in LOWER folds ASCII only)
	// PostgreSQL: LOWER(expr)
	LowerText(expr string) string
}

// ---------- SQLite dialect ----------

type sqliteDialect struct{}

func (d *sqliteDialect) Driver() DriverType { return DriverSQLite }

func (d *sqliteDialect) Placeholder(_ int) string { return "?" }

func (d *sqliteDialect) Rebind(query string) string { return query }

func (d *sqliteDialect) JSONExtractText(column, key string) string {
	return fmt.Sprintf("json_extract(%s, '$.%s')", column, key)
}

func (d *sqliteDialect) JSONExtractPath(column, path string) string {
	return fmt.Sprintf("json_extract(%s, '$.%s')", column, path)
}

func (d *sqliteDialect) JSONSet(column, key string) string {
	return fmt.Sprintf("json_set(%s, '$.%s', ?)", column, key)
}

func (d *sqliteDialect) JSONRemove(column, key string) string {
	return fmt.Sprintf("json_remove(%s, '$.%s')", column, key)
}

func (d *sqliteDialect) Now() string {
	return "datetime('now')"
}

func (d *sqliteDialect) NowRFC3339() string {
	return "strftime('%Y-%m-%dT%H:%M:%SZ', 'now')"
}

func (d *sqliteDialect) GroupConcat(expr string, distinct bool) string {
	if distinct {
		return fmt.Sprintf("GROUP_CONCAT(DISTINCT %s)", expr)
	}
	return fmt.Sprintf("GROUP_CONCAT(%s)", expr)
}

func (d *sqliteDialect) OctetLength(column string) string {
	return fmt.Sprintf("octet_length(%s)", column)
}

func (d *sqliteDialect) BoolToInt(b bool) interface{} {
	if b {
		return 1
	}
	return 0
}

func (d *sqliteDialect) ILike() string { return "LIKE" }

func (d *sqliteDialect) Concat(exprs ...string) string {
	return strings.Join(exprs, " || ")
}

func (d *sqliteDialect) FTSMatch(table, _, query string) (string, []interface{}) {
	return fmt.Sprintf("%s MATCH ?", table), []interface{}{sanitizeFTSQuery(query)}
}

func (d *sqliteDialect) FTSSnippet(ftsTable string, colIndex int, _, _ string) (string, []interface{}) {
	return fmt.Sprintf("snippet(%s, %d, '<mark>', '</mark>', '...', 32)", ftsTable, colIndex), nil
}

func (d *sqliteDialect) FTSColumnMatched(ftsTable string, colIndex int, _, _ string) (string, []interface{}) {
	return fmt.Sprintf("(length(snippet(%[1]s, %[2]d, '<mark>', '</mark>', '...', 32)) <> length(snippet(%[1]s, %[2]d, '', '', '...', 32)))", ftsTable, colIndex), nil
}

func (d *sqliteDialect) FTSRank(_, _, _ string) (string, []interface{}) {
	return "rank", nil
}

func (d *sqliteDialect) JSONArrayContains(column, value string) (string, interface{}) {
	// The CASE keeps json_type/json_each away from a malformed row, which
	// would otherwise fail the whole query.
	return "(CASE WHEN json_valid(" + column + ") THEN (json_type(" + column + ") = 'array' AND EXISTS (SELECT 1 FROM json_each(" + column + ") je_tag WHERE je_tag.type = 'text' AND je_tag.value = ?)) ELSE 0 END)", value
}

func (d *sqliteDialect) JSONArrayElements(column, alias string) (string, string) {
	return "json_each(" + column + ") " + alias, alias + ".value"
}

func (d *sqliteDialect) DateBucket(column, granularity string) string {
	return dateBucketSubstr(column, granularity)
}

// ---------- PostgreSQL dialect ----------

type postgresDialect struct{}

func (d *postgresDialect) Driver() DriverType { return DriverPostgres }

func (d *postgresDialect) Placeholder(n int) string {
	return fmt.Sprintf("$%d", n)
}

func (d *postgresDialect) Rebind(query string) string {
	return rebindQuery(query)
}

func (d *postgresDialect) JSONExtractText(column, key string) string {
	return fmt.Sprintf("%s->>'%s'", column, key)
}

func (d *postgresDialect) JSONExtractPath(column, path string) string {
	parts := strings.Split(path, ".")
	return fmt.Sprintf("%s #>> '{%s}'", column, strings.Join(parts, ","))
}

func (d *postgresDialect) JSONSet(column, key string) string {
	return fmt.Sprintf("jsonb_set(COALESCE(%s, '{}')::jsonb, '{%s}', to_jsonb(?::text))", column, key)
}

func (d *postgresDialect) JSONRemove(column, key string) string {
	return fmt.Sprintf("(%s::jsonb - '%s')", column, key)
}

func (d *postgresDialect) Now() string {
	return "(NOW() AT TIME ZONE 'UTC')"
}

func (d *postgresDialect) NowRFC3339() string {
	return "TO_CHAR(NOW() AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS\"Z\"')"
}

func (d *postgresDialect) GroupConcat(expr string, distinct bool) string {
	if distinct {
		return fmt.Sprintf("STRING_AGG(DISTINCT %s, ',')", expr)
	}
	return fmt.Sprintf("STRING_AGG(%s, ',')", expr)
}

func (d *postgresDialect) OctetLength(column string) string {
	// The ::text cast is load-bearing, not defensive: octet_length has no jsonb
	// overload, so without it this is a type error rather than a wrong number.
	return fmt.Sprintf("octet_length(%s::text)", column)
}

func (d *postgresDialect) BoolToInt(b bool) interface{} {
	return b
}

func (d *postgresDialect) ILike() string { return "ILIKE" }

func (d *postgresDialect) Concat(exprs ...string) string {
	return strings.Join(exprs, " || ")
}

// PG FTS uses an OR-combined plainto_tsquery to handle hyphenated user
// queries correctly. For an indexed title `task-five-distinctive`, the
// english parser writes `task-five-distinct, task, five, distinct`. A
// raw `plainto_tsquery('english', 'task-five')` produces
// `task-fiv & task & five` — the stemmed asciihword `task-fiv` is NOT in
// the vector, so the AND fails and the search returns 0 rows. Replacing
// the hyphen with a space (`'task five'`) makes plainto emit
// `task & five`, which DOES match. We can't unconditionally do that,
// though: titles like `BUG-842` are indexed as `bug, -842` (negative
// number lexeme) — `plainto_tsquery('BUG-842')` matches them via `-842`,
// but `plainto_tsquery('BUG 842')` would search for the lexeme `842` and
// miss. ORing the two query variants together covers both cases. See
// BUG-842 and sanitizePGFTSQuery.
//
// postgresFTSQuery builds the shared tsquery and its arguments together so
// matching, snippets, and ranking cannot choose different query shapes.
func postgresFTSQuery(query string) (string, []interface{}) {
	query = dropOverlongFTSWords(query)
	sql := "plainto_tsquery('english', ?) || plainto_tsquery('english', ?)"
	args := []interface{}{query, sanitizePGFTSQuery(query)}
	if head, part := splitFTSPrefix(query); part != "" {
		// Normalize the prefix through the English dictionary and also keep its
		// literal lexeme, so stop words such as "the" can prefix-match "thesis".
		// The tsquery cast does not fold case the way the parser does, so the
		// literal leg lowercases first, or "The" would match nothing. The head
		// gets the same two whole-word variants as the query itself, so a
		// hyphenated earlier word ("task-five wid") still matches its parts.
		sql += " || ((plainto_tsquery('english', ?) || plainto_tsquery('english', ?)) && (to_tsquery('english', quote_literal(?) || ':*') || (quote_literal(lower(?)) || ':*')::tsquery))"
		args = append(args, head, sanitizePGFTSQuery(head), part, part)
	}
	return sql, args
}

func (d *postgresDialect) FTSMatch(table, column, query string) (string, []interface{}) {
	tsquery, args := postgresFTSQuery(query)
	return fmt.Sprintf("%s.%s @@ (%s)", table, column, tsquery), args
}

func (d *postgresDialect) FTSSnippet(_ string, _ int, sourceColumn, query string) (string, []interface{}) {
	tsquery, args := postgresFTSQuery(query)
	return fmt.Sprintf(
		"ts_headline('english', %s, %s, 'StartSel=<mark>,StopSel=</mark>,MaxFragments=1,MaxWords=32')",
		sourceColumn, tsquery,
	), args
}

// The PostgreSQL flag compares two headlines of the column that differ only in
// the length of their markers. The fragment chosen does not depend on the
// markers, so the lengths differ exactly when a query word was highlighted in
// this column. That is a per-word hit, as on SQLite: a query whose words fall
// in different columns still names the column holding one of them, which a
// whole-query `@@` on the column alone would not.
func (d *postgresDialect) FTSColumnMatched(_ string, _ int, sourceColumn, query string) (string, []interface{}) {
	tsquery, args := postgresFTSQuery(query)
	headline := func(start, stop string) string {
		return fmt.Sprintf(
			"ts_headline('english', %s, %s, 'StartSel=%s,StopSel=%s,MaxFragments=1,MaxWords=32')",
			sourceColumn, tsquery, start, stop,
		)
	}
	return fmt.Sprintf("(CASE WHEN length(%s) <> length(%s) THEN 1 ELSE 0 END)",
		headline("<mark>", "</mark>"), headline("<b>", "</b>")), append(append([]interface{}{}, args...), args...)
}

func (d *postgresDialect) FTSRank(table, column, query string) (string, []interface{}) {
	tsquery, args := postgresFTSQuery(query)
	return fmt.Sprintf("ts_rank(%s.%s, %s)", table, column, tsquery), args
}

func (d *postgresDialect) JSONArrayContains(column, value string) (string, interface{}) {
	arg, _ := json.Marshal([]string{value}) // a []string always marshals
	return column + "::jsonb @> ?::jsonb", string(arg)
}

func (d *postgresDialect) JSONArrayElements(column, alias string) (string, string) {
	return "jsonb_array_elements_text(" + column + "::jsonb) AS " + alias + "(value)", alias + ".value"
}

func (d *postgresDialect) DateBucket(column, granularity string) string {
	return dateBucketSubstr(column, granularity)
}

// dateBucketSubstr truncates a UTC RFC3339 TEXT timestamp to its day ("hour"
// → chars 1-13 "YYYY-MM-DDTHH"; otherwise → chars 1-10 "YYYY-MM-DD"). The
// SUBSTR(text, from, count) form is valid and identical on SQLite and
// Postgres, so both dialects delegate here for these granularities.
func dateBucketSubstr(column, granularity string) string {
	if granularity == "hour" {
		return fmt.Sprintf("SUBSTR(%s, 1, 13)", column)
	}
	// "YYYY-MM-DDTHH:MM", for a zoned report in a zone whose offset is not a
	// whole hour (TASK-3524, reports_tz.go).
	if granularity == "minute" {
		return fmt.Sprintf("SUBSTR(%s, 1, 16)", column)
	}
	return fmt.Sprintf("SUBSTR(%s, 1, 10)", column)
}

func (d *sqliteDialect) EpochSeconds(column string) string {
	return "CAST(strftime('%s', " + column + ") AS INTEGER)"
}

func (d *sqliteDialect) ForUpdate() string {
	return ""
}

func (d *sqliteDialect) LowerText(expr string) string {
	return fmt.Sprintf("pad_lower(%s)", expr)
}

// pgRFC3339Pattern is the shape the Postgres EpochSeconds accepts. It sits
// inside a single-quoted literal, so rebindQuery copies its "?" unchanged.
const pgRFC3339Pattern = `^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$`

func (d *postgresDialect) EpochSeconds(column string) string {
	return "(CASE WHEN " + column + " ~ '" + pgRFC3339Pattern + "' THEN FLOOR(EXTRACT(EPOCH FROM " + column + "::timestamptz))::bigint END)"
}

func (d *postgresDialect) ForUpdate() string {
	return " FOR UPDATE"
}

func (d *postgresDialect) LowerText(expr string) string {
	return fmt.Sprintf("LOWER(%s)", expr)
}

// ---------- Helper ----------

// rebindQuery converts "?" placeholders to PostgreSQL's "$1", "$2", etc.
// A "?" is a placeholder only in plain SQL text: it is copied unchanged inside
// a 'string literal' (where ” is an escaped quote), a "quoted identifier", a
// -- line comment or a /* block comment */.
//
// Comments are lexed for BUG-3430. A quote inside a comment ("the
// collection's items") used to flip the string state, so every later "?" was
// left unbound and the query failed on Postgres only; SQLite takes "?"
// natively and never comes here.
//
// NOT handled, deliberately: Postgres dollar-quoted strings ($$...$$,
// $tag$...$tag$) and E'...' escape strings (where \' does not close). A "?"
// inside either would be bound. No store SQL uses either form (audited for
// BUG-3430); write a plain '...' literal, or bind the value as an argument.
func rebindQuery(query string) string {
	var buf strings.Builder
	buf.Grow(len(query) + 16)
	n := 0
	for i := 0; i < len(query); i++ {
		ch := query[i]
		switch {
		case ch == '\'' || ch == '"':
			// Copy through the closing quote. A doubled quote ('' or "")
			// closes and reopens, which copies the same bytes.
			j := strings.IndexByte(query[i+1:], ch)
			if j < 0 {
				buf.WriteString(query[i:])
				return buf.String()
			}
			buf.WriteString(query[i : i+j+2])
			i += j + 1
		case ch == '-' && i+1 < len(query) && query[i+1] == '-':
			j := strings.IndexByte(query[i:], '\n')
			if j < 0 {
				buf.WriteString(query[i:])
				return buf.String()
			}
			buf.WriteString(query[i : i+j]) // the newline is copied next turn
			i += j - 1
		case ch == '/' && i+1 < len(query) && query[i+1] == '*':
			// Postgres block comments NEST: /* a /* b */ c */ is one comment.
			end := blockCommentEnd(query, i)
			if end < 0 {
				buf.WriteString(query[i:])
				return buf.String()
			}
			buf.WriteString(query[i:end])
			i = end - 1
		case ch == '?':
			n++
			fmt.Fprintf(&buf, "$%d", n)
		default:
			buf.WriteByte(ch)
		}
	}
	return buf.String()
}

// blockCommentEnd returns the index just past the */ that closes the block
// comment opening at query[start], counting nested /* */ pairs as Postgres
// does, or -1 when it never closes.
func blockCommentEnd(query string, start int) int {
	depth := 0
	for i := start; i+1 < len(query); i++ {
		switch {
		case query[i] == '/' && query[i+1] == '*':
			depth++
			i++
		case query[i] == '*' && query[i+1] == '/':
			depth--
			i++
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}
