package sqlguard

import "strings"

// OneCore returns the query with OPTION (MAXDOP 1) in effect, so SQL Server
// runs it on one CPU core and a heavy query can't take the whole server from
// the ERP's own users. SQL Server has no session setting for this, so it is a
// query hint, which belongs at the very end of the statement, after any
// ORDER BY and FOR JSON / FOR XML clause, and applies to every part of it
// (each SELECT of a UNION, each CTE, a table-valued function's plan).
//
//   - With no OPTION clause, " OPTION (MAXDOP 1)" is appended.
//   - With one, MAXDOP 1 joins its hints, or replaces the MAXDOP it has.
//
// Trailing semicolons and comments are dropped (a trailing -- comment would
// otherwise swallow the hint). A shape it can't rewrite with certainty is
// refused, never run without the cap. Call it on a query Check accepted.
func OneCore(sql string) (string, error) {
	toks, err := tokenize(sql)
	if err != nil {
		return "", err
	}
	for len(toks) > 0 && toks[len(toks)-1].kind == tSemicolon {
		toks = toks[:len(toks)-1]
	}
	if len(toks) == 0 {
		return "", refuse("empty query")
	}
	r := []rune(sql)
	body := string(r[:toks[len(toks)-1].end])

	option := -1
	depth := 0
	for i, t := range toks {
		switch {
		case t.kind == tOther && t.text == "(":
			depth++
		case t.kind == tOther && t.text == ")":
			depth--
			if depth < 0 {
				return "", simplify("unbalanced parentheses")
			}
		case t.kind == tWord && t.upper == "OPTION":
			if depth != 0 || option >= 0 {
				return "", simplify("OPTION (…) is allowed only once, at the very end of the query")
			}
			option = i
		}
	}
	if depth != 0 {
		return "", simplify("unbalanced parentheses")
	}
	if option < 0 {
		return body + " OPTION (MAXDOP 1)", nil
	}

	// OPTION ( hint, hint, … ) and nothing after it.
	last := len(toks) - 1
	if option+1 > last || toks[option+1].kind != tOther || toks[option+1].text != "(" ||
		toks[last].kind != tOther || toks[last].text != ")" || matching(toks, option+1) != last {
		return "", simplify("OPTION (…) must be the last clause of the query")
	}
	open := toks[option+1]
	inner := toks[option+2 : last]
	if len(inner) == 0 {
		return string(r[:open.end]) + "MAXDOP 1" + string(r[open.end:toks[last].end]), nil
	}
	// The hints are the runs between commas outside any nested parentheses;
	// a MAXDOP hint is exactly MAXDOP and its number.
	var b strings.Builder
	from, found := 0, false
	d := 0
	for i, t := range inner {
		switch {
		case t.kind == tOther && t.text == "(":
			d++
		case t.kind == tOther && t.text == ")":
			d--
		case t.kind == tWord && t.upper == "MAXDOP":
			if d != 0 || (i > 0 && inner[i-1].kind != tComma) || i+1 >= len(inner) ||
				(inner[i+1].kind != tNumber && inner[i+1].kind != tVariable) ||
				(i+2 < len(inner) && inner[i+2].kind != tComma) {
				return "", simplify("write the MAXDOP hint as MAXDOP followed by a number")
			}
			n := inner[i+1]
			b.WriteString(string(r[from:n.start]))
			b.WriteString("1")
			from, found = n.end, true
		}
	}
	if found {
		b.WriteString(string(r[from:toks[last].end]))
		return b.String(), nil
	}
	return string(r[:open.end]) + "MAXDOP 1, " + string(r[open.end:toks[last].end]), nil
}

// matching is the index of the ")" closing the "(" at toks[i], or -1.
func matching(toks []token, i int) int {
	d := 0
	for j := i; j < len(toks); j++ {
		if toks[j].kind != tOther {
			continue
		}
		switch toks[j].text {
		case "(":
			d++
		case ")":
			d--
			if d == 0 {
				return j
			}
		}
	}
	return -1
}

func simplify(why string) error {
	return refuse("%s; every query runs with OPTION (MAXDOP 1) added, so simplify the query (or leave the OPTION clause out)", why)
}
