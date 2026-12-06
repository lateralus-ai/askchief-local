// Package sqlguard decides whether a SQL text is a single read-only query the
// bridge may run. It is deliberately conservative: when in doubt it refuses.
//
// It is one of three layers that keep the bridge read-only, not the only one:
// the database login only holds the grants the customer chose, and every query
// runs inside a transaction that is always rolled back (see package db).
//
// It also keeps a query from stalling the server: Check refuses the table
// hints that take locks (the transaction reads without them, at READ
// UNCOMMITTED: package db), and Limit, the form package db runs, holds the
// query to one CPU core with OPTION (MAXDOP 1).
package sqlguard

import (
	"errors"
	"fmt"
	"strings"
)

// ErrRefused is wrapped by every refusal, so callers can tell a refused query
// from a database error.
var ErrRefused = errors.New("query refused")

func refuse(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, a...))
}

// Words that may not appear anywhere in a query, as a keyword or an unquoted
// name. Statement keywords catch a second statement written without a
// semicolon (T-SQL allows "SELECT 1 DELETE FROM t"); the rest are ways to
// write, call out, change the session or stall the server.
var forbidden = map[string]string{
	// Writing and schema changes.
	"INSERT": "writes", "UPDATE": "writes", "DELETE": "writes", "MERGE": "writes",
	"TRUNCATE": "writes", "INTO": "writes (SELECT … INTO)", "DROP": "schema changes",
	"ALTER": "schema changes", "CREATE": "schema changes", "RENAME": "schema changes",
	"GRANT": "permission changes", "REVOKE": "permission changes", "DENY": "permission changes",
	"BACKUP": "server commands", "RESTORE": "server commands", "DBCC": "server commands",
	"SHUTDOWN": "server commands", "KILL": "server commands", "RECONFIGURE": "server commands",
	"CHECKPOINT": "server commands", "BULK": "server commands",
	// Running code and reaching outside the database.
	"EXEC": "running procedures", "EXECUTE": "running procedures",
	"OPENROWSET": "external data", "OPENQUERY": "external data",
	"OPENDATASOURCE": "external data", "OPENXML": "external data",
	// Session, flow and transaction control.
	"USE": "changing database", "SET": "session settings", "DECLARE": "variables",
	"GO": "batches", "BEGIN": "transaction control", "COMMIT": "transaction control",
	"ROLLBACK": "transaction control", "SAVE": "transaction control",
	"TRAN": "transaction control", "TRANSACTION": "transaction control",
	"IF": "control flow", "WHILE": "control flow", "GOTO": "control flow",
	"RETURN": "control flow", "THROW": "control flow", "RAISERROR": "control flow",
	"PRINT": "control flow", "WAITFOR": "stalling the server",
	"ENABLE": "server commands", "DISABLE": "server commands",
}

// Table hints that take locks or set an isolation level, which would undo
// the bridge's reading without locks (package db runs every query at READ
// UNCOMMITTED, which a table's own hint overrides) or block the ERP's own
// users while the query runs. Refused as a keyword anywhere, and also as a
// [quoted] word inside a WITH (…) hint list.
var lockHints = map[string]bool{
	"HOLDLOCK": true, "SERIALIZABLE": true, "REPEATABLEREAD": true,
	"READCOMMITTED": true, "READCOMMITTEDLOCK": true, "READPAST": true,
	"SNAPSHOT": true, "TABLOCK": true, "TABLOCKX": true, "PAGLOCK": true,
	"ROWLOCK": true, "UPDLOCK": true, "XLOCK": true,
}

func refuseHint(word string) error {
	return refuse("%s is not allowed (a table hint for locks or an isolation level): the bridge "+
		"already reads every table without locks, so drop it (a column or table of that name "+
		"can be written in brackets, [%s])", word, word)
}

// Check returns nil when sql is exactly one SELECT (or WITH … SELECT) query
// with nothing else in it, and an error wrapping ErrRefused otherwise.
func Check(sql string) error {
	toks, err := tokenize(sql)
	if err != nil {
		return err
	}
	// A single trailing semicolon is harmless; any other is a second statement.
	for len(toks) > 0 && toks[len(toks)-1].kind == tSemicolon {
		toks = toks[:len(toks)-1]
	}
	if len(toks) == 0 {
		return refuse("empty query")
	}
	first := toks[0]
	if first.kind != tWord || (first.upper != "SELECT" && first.upper != "WITH") {
		return refuse("only a single SELECT (or WITH … SELECT) query is allowed")
	}
	// For each open parenthesis, whether it opens a WITH (…) hint list.
	var hintList []bool
	for i, t := range toks {
		switch {
		case t.kind == tOther && t.text == "(":
			hintList = append(hintList, i > 0 && toks[i-1].kind == tWord && toks[i-1].upper == "WITH")
		case t.kind == tOther && t.text == ")" && len(hintList) > 0:
			hintList = hintList[:len(hintList)-1]
		}
		switch t.kind {
		case tSemicolon:
			return refuse("only one statement is allowed")
		case tVariable:
			// @name is a bound parameter; @@SERVERNAME-style globals are reads
			// and harmless, but a variable can't be assigned without SET or
			// SELECT @v = …, which is checked below.
			if i+1 < len(toks) && toks[i+1].kind == tEquals && i > 0 && isSelectListStart(toks, i) {
				return refuse("assigning variables is not allowed")
			}
		case tWord, tQuoted:
			if reason, bad := forbidden[t.upper]; bad && t.kind == tWord {
				return refuse("%s is not allowed (%s)", t.text, reason)
			}
			if lockHints[t.upper] && (t.kind == tWord || (len(hintList) > 0 && hintList[len(hintList)-1])) {
				return refuseHint(t.text)
			}
			name := strings.ToLower(t.text)
			if strings.HasPrefix(name, "xp_") || strings.HasPrefix(name, "sp_") {
				return refuse("system procedures (%s) are not allowed", t.text)
			}
			// NEXT VALUE FOR advances a sequence, which a rollback does not undo.
			if t.kind == tWord && t.upper == "NEXT" && i+2 < len(toks) &&
				toks[i+1].upper == "VALUE" && toks[i+2].upper == "FOR" {
				return refuse("NEXT VALUE FOR changes a sequence")
			}
		}
	}
	return nil
}

// isSelectListStart reports whether the variable at i follows SELECT or a
// comma directly, the place "SELECT @v = col" assigns a variable.
func isSelectListStart(toks []token, i int) bool {
	prev := toks[i-1]
	return (prev.kind == tWord && (prev.upper == "SELECT" || prev.upper == "DISTINCT")) ||
		prev.kind == tComma
}

type kind int

const (
	tWord      kind = iota // a keyword or unquoted name
	tQuoted                // a [bracketed] or "double-quoted" name
	tString                // a 'string' literal
	tVariable              // @name or @@name
	tNumber                // a numeric literal
	tSemicolon             // ;
	tEquals                // =
	tComma                 // ,
	tOther                 // any other punctuation or operator
)

type token struct {
	kind       kind
	text       string // the word, the name inside its quotes, or the punctuation
	upper      string // text in upper case (words and names)
	start, end int    // where it is in the query, in runes: [start, end)
}

// tokenize splits T-SQL into tokens, dropping comments (which T-SQL allows to
// nest) and keeping string literals and quoted names whole, so that nothing
// inside a string or comment is mistaken for a keyword and nothing outside one
// can hide.
func tokenize(s string) ([]token, error) {
	var out []token
	r := []rune(s)
	n := len(r)
	for i := 0; i < n; {
		c := r[i]
		start, before := i, len(out)
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			i++
		case c == '-' && i+1 < n && r[i+1] == '-':
			for i < n && r[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && r[i+1] == '*':
			depth := 0
			for i < n {
				if r[i] == '/' && i+1 < n && r[i+1] == '*' {
					depth++
					i += 2
				} else if r[i] == '*' && i+1 < n && r[i+1] == '/' {
					depth--
					i += 2
					if depth == 0 {
						break
					}
				} else {
					i++
				}
			}
			if depth != 0 {
				return nil, refuse("unterminated comment")
			}
		case c == '\'' || ((c == 'N' || c == 'n') && i+1 < n && r[i+1] == '\''):
			if c != '\'' {
				i++
			}
			j, text, ok := closeQuote(r, i, '\'')
			if !ok {
				return nil, refuse("unterminated string")
			}
			out = append(out, token{kind: tString, text: text})
			i = j
		case c == '[':
			j, text, ok := closeQuote(r, i, ']')
			if !ok {
				return nil, refuse("unterminated [name]")
			}
			out = append(out, token{kind: tQuoted, text: text, upper: strings.ToUpper(text)})
			i = j
		case c == '"':
			j, text, ok := closeQuote(r, i, '"')
			if !ok {
				return nil, refuse("unterminated \"name\"")
			}
			out = append(out, token{kind: tQuoted, text: text, upper: strings.ToUpper(text)})
			i = j
		case c == '@':
			j := i + 1
			for j < n && (r[j] == '@' || isWordRune(r[j])) {
				j++
			}
			out = append(out, token{kind: tVariable, text: string(r[i:j])})
			i = j
		case isDigit(c):
			j := numberEnd(r, i)
			out = append(out, token{kind: tNumber, text: string(r[i:j])})
			i = j
		case c == '$' && (i+1 >= n || !isLetter(r[i+1])):
			// A money literal's sign ($12.5): the number after it is read
			// as a number. $ before a letter is a pseudo-column ($IDENTITY).
			out = append(out, token{kind: tOther, text: "$"})
			i++
		case isWordStart(c):
			j := i
			for j < n && isWordRune(r[j]) {
				j++
			}
			w := string(r[i:j])
			out = append(out, token{kind: tWord, text: w, upper: strings.ToUpper(w)})
			i = j
		case c == ';':
			out = append(out, token{kind: tSemicolon, text: ";"})
			i++
		case c == '=':
			out = append(out, token{kind: tEquals, text: "="})
			i++
		case c == ',':
			out = append(out, token{kind: tComma, text: ","})
			i++
		default:
			out = append(out, token{kind: tOther, text: string(c)})
			i++
		}
		if len(out) > before {
			out[len(out)-1].start, out[len(out)-1].end = start, i
		}
	}
	return out, nil
}

// numberEnd returns where the numeric literal starting at r[i] ends, the way
// SQL Server reads one: 0x and hex digits, or digits, a decimal part and an
// exponent. What follows it is a token of its own, as it is to SQL Server:
// "SELECT 0DELETE t" is SELECT 0 followed by DELETE t, so the guard must see
// the DELETE. An exponent's E is taken even without digits after it, so that
// "1eDELETE" also leaves a DELETE to refuse.
func numberEnd(r []rune, i int) int {
	n := len(r)
	if r[i] == '0' && i+1 < n && (r[i+1] == 'x' || r[i+1] == 'X') {
		j := i + 2
		for j < n && isHexDigit(r[j]) {
			j++
		}
		return j
	}
	j := i
	for j < n && isDigit(r[j]) {
		j++
	}
	if j < n && r[j] == '.' {
		j++
		for j < n && isDigit(r[j]) {
			j++
		}
	}
	if j < n && (r[j] == 'e' || r[j] == 'E') {
		j++
		if j < n && (r[j] == '+' || r[j] == '-') {
			j++
		}
		for j < n && isDigit(r[j]) {
			j++
		}
	}
	return j
}

func isHexDigit(c rune) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// closeQuote reads a quoted run starting at r[i] (the opening quote) up to its
// closing quote q, where a doubled q is an escaped one. It returns the index
// after the closing quote and the unescaped text.
func closeQuote(r []rune, i int, q rune) (int, string, bool) {
	var b strings.Builder
	for j := i + 1; j < len(r); j++ {
		if r[j] == q {
			if j+1 < len(r) && r[j+1] == q {
				b.WriteRune(q)
				j++
				continue
			}
			return j + 1, b.String(), true
		}
		b.WriteRune(r[j])
	}
	return 0, "", false
}

func isDigit(c rune) bool     { return c >= '0' && c <= '9' }
func isWordStart(c rune) bool { return c == '_' || c == '#' || c == '$' || isLetter(c) }
func isWordRune(c rune) bool  { return isWordStart(c) || isDigit(c) }
func isLetter(c rune) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c > 127
}
