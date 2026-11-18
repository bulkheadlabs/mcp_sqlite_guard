package guard

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type tokenKind int

const (
	tokWord   tokenKind = iota // bare word: keyword, identifier or function name
	tokQuoted                  // "ident", `ident` or [ident]
	tokString                  // 'literal' or x'blob'
	tokOther                   // number, operator, parameter
	tokSemi                    // ;
	tokDot                     // .
	tokLParen                  // (
)

type token struct {
	kind  tokenKind
	text  string // unquoted text for words and quoted identifiers
	start int    // byte offset in the input
}

// forbiddenWords may not appear as bare words anywhere in a query. REPLACE is
// allowed only as the replace() function (followed by "(").
var forbiddenWords = map[string]bool{
	"INSERT": true, "UPDATE": true, "DELETE": true, "REPLACE": true,
	"CREATE": true, "DROP": true, "ALTER": true, "ATTACH": true, "DETACH": true,
	"PRAGMA": true, "VACUUM": true, "REINDEX": true, "ANALYZE": true,
	"LOAD_EXTENSION": true,
}

// Lex runs the lexical checks on sql and returns the statement with any
// trailing semicolon (and what follows it) removed. It returns a *Blocked
// error when the input is not exactly one SELECT/WITH statement free of
// forbidden keywords and schema-qualified names.
func Lex(sql string) (string, error) {
	stmt, _, err := lex(sql)
	return stmt, err
}

// lex is Lex that also returns the statement's tokens.
func lex(sql string) (string, []token, error) {
	toks, err := tokenize(sql)
	if err != nil {
		return "", nil, err
	}
	end := len(sql)
	for i, t := range toks {
		if t.kind != tokSemi {
			continue
		}
		if i != len(toks)-1 {
			return "", nil, blocked(ReasonMultipleStatements, "send exactly one SELECT statement")
		}
		end = t.start
		toks = toks[:i]
	}
	if len(toks) == 0 {
		return "", nil, blocked(ReasonNotSelect, "the query is empty")
	}
	if first := toks[0]; first.kind != tokWord || !(strings.EqualFold(first.text, "SELECT") || strings.EqualFold(first.text, "WITH")) {
		return "", nil, blocked(ReasonNotSelect, "only SELECT or WITH ... SELECT queries are allowed")
	}
	for i, t := range toks {
		next := tokenKind(-1)
		if i+1 < len(toks) {
			next = toks[i+1].kind
		}
		upper := strings.ToUpper(t.text)
		if t.kind == tokWord && forbiddenWords[upper] && !(upper == "REPLACE" && next == tokLParen) {
			return "", nil, blocked(ReasonForbiddenKeyword, "%s is not allowed; the server is read-only", upper)
		}
		// SQLite also accepts a quoted identifier as a function name.
		if t.kind == tokQuoted && upper == "LOAD_EXTENSION" {
			return "", nil, blocked(ReasonForbiddenKeyword, "LOAD_EXTENSION is not allowed; the server is read-only")
		}
		if (t.kind == tokWord || t.kind == tokQuoted) && next == tokDot && (upper == "MAIN" || upper == "TEMP") {
			return "", nil, blocked(ReasonForbiddenKeyword, "schema-qualified names (main., temp.) are not allowed; use the bare table name")
		}
	}
	return strings.TrimRightFunc(sql[:end], unicode.IsSpace), toks, nil
}

// tokenize splits sql into tokens, dropping whitespace and comments. It
// understands SQLite string literals, the three identifier quoting styles,
// and both comment forms.
func tokenize(sql string) ([]token, error) {
	var toks []token
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			i++
		case c == '-' && i+1 < len(sql) && sql[i+1] == '-':
			nl := strings.IndexByte(sql[i:], '\n')
			if nl < 0 {
				i = len(sql)
			} else {
				i += nl + 1
			}
		case c == '/' && i+1 < len(sql) && sql[i+1] == '*':
			end := strings.Index(sql[i+2:], "*/")
			if end < 0 {
				return nil, blocked(ReasonSQLError, "unterminated /* comment")
			}
			i += 2 + end + 2
		case c == '\'':
			j, err := scanQuoted(sql, i, '\'')
			if err != nil {
				return nil, err
			}
			toks = append(toks, token{kind: tokString, start: i})
			i = j
		case (c == 'x' || c == 'X') && i+1 < len(sql) && sql[i+1] == '\'':
			j, err := scanQuoted(sql, i+1, '\'')
			if err != nil {
				return nil, err
			}
			toks = append(toks, token{kind: tokString, start: i})
			i = j
		case c == '"' || c == '`':
			j, err := scanQuoted(sql, i, c)
			if err != nil {
				return nil, err
			}
			text := strings.ReplaceAll(sql[i+1:j-1], string([]byte{c, c}), string(c))
			toks = append(toks, token{kind: tokQuoted, text: text, start: i})
			i = j
		case c == '[':
			end := strings.IndexByte(sql[i:], ']')
			if end < 0 {
				return nil, blocked(ReasonSQLError, "unterminated [identifier]")
			}
			toks = append(toks, token{kind: tokQuoted, text: sql[i+1 : i+end], start: i})
			i += end + 1
		case c == ';':
			toks = append(toks, token{kind: tokSemi, start: i})
			i++
		case c == '.' && !(i+1 < len(sql) && isDigit(sql[i+1])):
			toks = append(toks, token{kind: tokDot, start: i})
			i++
		case c == '(':
			toks = append(toks, token{kind: tokLParen, start: i})
			i++
		case isWordStart(sql, i):
			j := i
			for j < len(sql) && isWordPart(sql, j) {
				_, size := utf8.DecodeRuneInString(sql[j:])
				j += size
			}
			toks = append(toks, token{kind: tokWord, text: sql[i:j], start: i})
			i = j
		default:
			// Numbers, operators, parameters: one token per run of
			// characters that cannot start anything above.
			_, size := utf8.DecodeRuneInString(sql[i:])
			toks = append(toks, token{kind: tokOther, start: i})
			i += size
		}
	}
	return toks, nil
}

// scanQuoted returns the offset just past the closing quote of the quoted
// run starting at sql[i]. A doubled quote character is an escaped quote.
func scanQuoted(sql string, i int, q byte) (int, error) {
	for j := i + 1; j < len(sql); j++ {
		if sql[j] != q {
			continue
		}
		if j+1 < len(sql) && sql[j+1] == q {
			j++
			continue
		}
		return j + 1, nil
	}
	return 0, blocked(ReasonSQLError, "unterminated quoted string or identifier")
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// isWordStart reports whether a bare word starts at sql[i]. Digits never
// start a word; a number such as "1e5" lexes as a digit token followed by
// the word "e5", which is harmless because no forbidden word looks like that.
func isWordStart(sql string, i int) bool {
	r, _ := utf8.DecodeRuneInString(sql[i:])
	return r == '_' || unicode.IsLetter(r)
}

func isWordPart(sql string, i int) bool {
	r, _ := utf8.DecodeRuneInString(sql[i:])
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
