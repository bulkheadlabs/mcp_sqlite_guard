package guard

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// object is a b-tree in the target database: a table or an index.
type object struct {
	isIndex bool
	name    string
	table   string // owning table (tbl_name)
	// For a table: column names by storage index. For an index of a table
	// with masked columns: per index column, whether reading it reveals a
	// masked value.
	cols        []string
	maskedIdxAt []bool
}

// snapshot is the schema as seen inside the query's read transaction.
type snapshot struct {
	byRoot  map[int64]*object
	hidden  []string            // names of objects that must not be revealed
	shadows map[string][]string // masked table name -> column names, in order
	views   map[string]bool     // lower-cased view names
	layout  []error             // unsupported layouts of masked tables
}

// loadSnapshot reads sqlite_schema and the column layout of every table
// that has masked columns. A snapshot is immutable once built and may be
// shared between queries (see Guard.snapshot).
func (g *Guard) loadSnapshot(ctx context.Context, conn *sql.Conn) (*snapshot, error) {
	snap := &snapshot{byRoot: map[int64]*object{}, shadows: map[string][]string{}, views: map[string]bool{}}
	rows, err := conn.QueryContext(ctx, `SELECT type, name, tbl_name, rootpage, coalesce(sql, '') FROM sqlite_schema`)
	if err != nil {
		return nil, err
	}
	type indexDef struct {
		obj *object
		sql string
	}
	var indexes []indexDef
	for rows.Next() {
		var typ, name, table, ddl string
		var root int64
		if err := rows.Scan(&typ, &name, &table, &root, &ddl); err != nil {
			rows.Close()
			return nil, err
		}
		switch tableAllowed := g.allowed[strings.ToLower(table)]; {
		case typ == "view":
			snap.hidden = append(snap.hidden, name)
			snap.views[strings.ToLower(name)] = true
		case !tableAllowed:
			// A hidden table and everything on it: indexes, triggers.
			snap.hidden = append(snap.hidden, name)
			if table != name {
				snap.hidden = append(snap.hidden, table)
			}
		case typ == "trigger":
			// A trigger on an allowlisted table: hide its own name only,
			// never the allowlisted table's.
			snap.hidden = append(snap.hidden, name)
		}
		if root <= 0 || (typ != "table" && typ != "index") {
			continue
		}
		obj := &object{isIndex: typ == "index", name: name, table: table}
		snap.byRoot[root] = obj
		if obj.isIndex && g.hasMasked(table) {
			indexes = append(indexes, indexDef{obj, ddl})
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	for _, o := range snap.byRoot {
		if o.isIndex || !g.allowed[strings.ToLower(o.table)] || !g.hasMasked(o.table) {
			continue
		}
		if err := g.loadTableLayout(ctx, conn, snap, o); err != nil {
			return nil, err
		}
	}
	for _, ix := range indexes {
		if err := g.loadIndexLayout(ctx, conn, ix.obj, ix.sql); err != nil {
			return nil, err
		}
	}
	return snap, nil
}

func (g *Guard) hasMasked(table string) bool { return len(g.masked[strings.ToLower(table)]) > 0 }

// loadTableLayout records the columns of a table with masked columns and
// checks that Column opcode indexes map 1:1 onto them: no WITHOUT ROWID,
// no generated or hidden columns, and no masked INTEGER PRIMARY KEY (rowid).
func (g *Guard) loadTableLayout(ctx context.Context, conn *sql.Conn, snap *snapshot, o *object) error {
	var withoutRowid bool
	if err := conn.QueryRowContext(ctx,
		`SELECT wr FROM pragma_table_list WHERE schema = 'main' AND name = ?`, o.table,
	).Scan(&withoutRowid); err != nil {
		return err
	}
	if withoutRowid {
		snap.layout = append(snap.layout, fmt.Errorf("table %s has masked columns but is WITHOUT ROWID", o.table))
	}
	rows, err := conn.QueryContext(ctx, `SELECT name, upper(type), pk, hidden FROM pragma_table_xinfo(?) ORDER BY cid`, o.table)
	if err != nil {
		return err
	}
	defer rows.Close()
	pkCols, ipk := 0, ""
	for rows.Next() {
		var name, typ string
		var pk, hidden int
		if err := rows.Scan(&name, &typ, &pk, &hidden); err != nil {
			return err
		}
		if hidden != 0 {
			snap.layout = append(snap.layout, fmt.Errorf("table %s has masked columns and generated or hidden column %s", o.table, name))
		}
		if pk > 0 {
			pkCols++
			if typ == "INTEGER" {
				ipk = name
			}
		}
		o.cols = append(o.cols, name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if pkCols == 1 && ipk != "" && !withoutRowid && g.masked.Has(o.table, ipk) {
		snap.layout = append(snap.layout, fmt.Errorf("masked column %s.%s is the table's INTEGER PRIMARY KEY (rowid), which cannot be masked", o.table, ipk))
	}
	snap.shadows[o.table] = o.cols
	return nil
}

// loadIndexLayout marks which index columns reveal a masked value: a masked
// table column, or an expression whose SQL mentions a masked column.
func (g *Guard) loadIndexLayout(ctx context.Context, conn *sql.Conn, o *object, ddl string) error {
	exprMasked := false
	if toks, err := tokenize(ddl); err != nil {
		exprMasked = true // cannot tell: assume the worst
	} else {
		for _, t := range toks {
			if (t.kind == tokWord || t.kind == tokQuoted) && g.masked.Has(o.table, t.text) {
				exprMasked = true
			}
		}
	}
	rows, err := conn.QueryContext(ctx, `SELECT cid, coalesce(name, '') FROM pragma_index_xinfo(?) ORDER BY seqno`, o.name)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name string
		if err := rows.Scan(&cid, &name); err != nil {
			return err
		}
		switch {
		case cid == -2: // expression
			o.maskedIdxAt = append(o.maskedIdxAt, exprMasked)
		case cid == -1: // rowid: never masked (see loadTableLayout)
			o.maskedIdxAt = append(o.maskedIdxAt, false)
		default:
			o.maskedIdxAt = append(o.maskedIdxAt, g.masked.Has(o.table, name))
		}
	}
	return rows.Err()
}

// op is one row of EXPLAIN output.
type op struct {
	opcode     string
	p1, p2, p3 int64
}

func explain(ctx context.Context, conn *sql.Conn, query string, args ...any) ([]op, error) {
	rows, err := conn.QueryContext(ctx, "EXPLAIN "+query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ops []op
	for rows.Next() {
		var o op
		var addr, p5 int64
		var p4, comment any
		if err := rows.Scan(&addr, &o.opcode, &o.p1, &o.p2, &o.p3, &p4, &p5, &comment); err != nil {
			return nil, err
		}
		ops = append(ops, o)
	}
	return ops, rows.Err()
}

// checkPlan compiles query with EXPLAIN and checks the VDBE program: every
// b-tree it opens must belong to an allowlisted table in the main database,
// it may open no virtual tables, and it may not read the storage of a masked
// column through a table or index cursor.
func (g *Guard) checkPlan(ctx context.Context, conn *sql.Conn, query string, snap *snapshot, args []any) error {
	ops, err := explain(ctx, conn, query, args...)
	if err != nil {
		return err
	}
	notAllowed := blocked(ReasonTableNotAllowed, "the query reads a table that does not exist or is not allowlisted; call list_tables")
	cursors := map[int64][]*object{}
	for _, o := range ops {
		switch o.opcode {
		case "OpenWrite":
			return blocked(ReasonForbiddenKeyword, "the server is read-only")
		case "VOpen":
			return blocked(ReasonTableNotAllowed, "virtual tables and table-valued functions are not allowed")
		case "OpenRead", "ReopenIdx":
			obj := snap.byRoot[o.p2]
			if o.p3 != 0 || obj == nil || !g.allowed[strings.ToLower(obj.table)] {
				return notAllowed
			}
			cursors[o.p1] = append(cursors[o.p1], obj)
		}
	}
	// Second pass: cursor numbers are known for every Column, whatever the
	// address order of the program.
	maskedRead := blocked(ReasonMaskedColumnReference, "masked columns can only be read as \"[MASKED]\"")
	for _, o := range ops {
		for _, obj := range cursors[o.p1] {
			switch {
			case o.opcode == "Column" && g.revealsMasked(obj, o.p2):
				return maskedRead
			case indexCompareOps[o.opcode] && obj.isIndex && anyTrue(obj.maskedIdxAt):
				// A seek or key comparison on an index holding a masked
				// value compares the stored value without any Column read.
				return maskedRead
			}
		}
	}
	return nil
}

// indexCompareOps compare a search key against index entries.
var indexCompareOps = map[string]bool{
	"SeekGE": true, "SeekGT": true, "SeekLE": true, "SeekLT": true, "SeekScan": true,
	"IdxGE": true, "IdxGT": true, "IdxLE": true, "IdxLT": true,
	"Found": true, "NotFound": true, "NoConflict": true, "IfNoHope": true,
}

func anyTrue(bs []bool) bool {
	for _, b := range bs {
		if b {
			return true
		}
	}
	return false
}

func (g *Guard) revealsMasked(obj *object, col int64) bool {
	if !g.hasMasked(obj.table) {
		return false
	}
	if obj.isIndex {
		return col < 0 || col >= int64(len(obj.maskedIdxAt)) || obj.maskedIdxAt[col]
	}
	return col < 0 || col >= int64(len(obj.cols)) || g.masked.Has(obj.table, obj.cols[col])
}

// mapSQLError turns a SQLite error into a client-safe Blocked error. A
// missing table reads the same as a hidden one, so clients cannot probe for
// hidden table names, and messages naming a hidden object are withheld.
func mapSQLError(err error, snap *snapshot) *Blocked {
	var b *Blocked
	if errors.As(err, &b) {
		return b
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "no such table") {
		return blocked(ReasonTableNotAllowed, "the query reads a table that does not exist or is not allowlisted; call list_tables")
	}
	if snap != nil {
		for _, h := range snap.hidden {
			if containsName(lower, strings.ToLower(h)) {
				return blocked(ReasonSQLError, "the query failed")
			}
		}
	}
	return &Blocked{Reason: ReasonSQLError, Hint: msg}
}

// containsName reports whether name occurs in msg as a whole identifier,
// not as part of a longer word ("log" is not in "logic").
func containsName(msg, name string) bool {
	if name == "" {
		return false
	}
	for i := 0; ; {
		j := strings.Index(msg[i:], name)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(name)
		if (start == 0 || !isIdentByte(msg[start-1])) && (end == len(msg) || !isIdentByte(msg[end])) {
			return true
		}
		i = start + 1
	}
}

func isIdentByte(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
}
