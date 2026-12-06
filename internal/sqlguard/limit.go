package sqlguard

import "strings"

// MaxDOP is the clause Limit puts at the end of every query.
const MaxDOP = "OPTION (MAXDOP 1)"

// Limit returns sql as the bridge runs it on SQL Server: a query Check
// accepts, held to one CPU core with OPTION (MAXDOP 1), so that one query
// cannot take the ERP server's other cores. (Its other limit, reading
// without locks, is the transaction's isolation level: package db.)
//
// The clause goes after the statement's last token, so whatever followed it
// (a trailing semicolon, comments, a -- comment that would otherwise hide the
// clause) is dropped. A query with its own OPTION (…) at its end gets MAXDOP 1
// added to it, or its MAXDOP n made 1. An OPTION anywhere else, or one whose
// MAXDOP cannot be read, is refused: the query is never sent without the
// limit. The result is checked again.
func Limit(sql string) (string, error) {
	if err := Check(sql); err != nil {
		return "", err
	}
	toks, err := tokenize(sql)
	if err != nil {
		return "", err
	}
	for len(toks) > 0 && toks[len(toks)-1].kind == tSemicolon {
		toks = toks[:len(toks)-1]
	}
	r := []rune(sql)
	out, err := withMaxDOP(r, toks)
	if err != nil {
		return "", err
	}
	if err := Check(out); err != nil {
		return "", refuse("the query could not be held to one CPU core (%v)", err)
	}
	return out, nil
}

func refuseOption(reason string) error {
	return refuse("%s; every query runs with %s: drop the OPTION (…) clause, or put it at the "+
		"very end of the query", reason, MaxDOP)
}

// withMaxDOP is r (whose tokens up to the trailing semicolons are toks, at
// least one) with MAXDOP 1 at its end or in its OPTION (…).
func withMaxDOP(r []rune, toks []token) (string, error) {
	last := toks[len(toks)-1]
	option := -1
	depth := 0
	for i, t := range toks {
		switch {
		case isPunct(t, "("):
			depth++
		case isPunct(t, ")"):
			depth--
			if depth < 0 {
				return "", refuse("its parentheses do not match")
			}
		case t.kind == tWord && t.upper == "OPTION":
			// A reserved word: unquoted, it is only ever the query's hints.
			if depth != 0 || option >= 0 {
				return "", refuseOption("it has an OPTION (…) that is not at the statement's end")
			}
			option = i
		}
	}
	if depth != 0 {
		return "", refuse("its parentheses do not match")
	}
	if option < 0 {
		return string(r[:last.end]) + " " + MaxDOP, nil
	}
	if option+1 >= len(toks) || !isPunct(toks[option+1], "(") {
		return "", refuseOption("its OPTION could not be read")
	}
	open := option + 1
	close := matching(toks, open)
	if close != len(toks)-1 {
		return "", refuseOption("its OPTION (…) is not at the statement's end")
	}
	var maxdop []int
	depth = 0
	for i := open + 1; i < close; i++ {
		t := toks[i]
		switch {
		case isPunct(t, "("):
			depth++
		case isPunct(t, ")"):
			depth--
		case depth == 0 && t.kind == tWord && t.upper == "MAXDOP":
			maxdop = append(maxdop, i)
		}
	}
	// What follows the last token (comments, semicolons) is dropped below.
	switch {
	case len(maxdop) > 1:
		return "", refuseOption("its OPTION (…) names MAXDOP more than once")
	case len(maxdop) == 1:
		k := maxdop[0]
		if k+1 >= close || toks[k+1].kind != tNumber || !allDigits(toks[k+1].text) {
			return "", refuseOption("its MAXDOP could not be read")
		}
		n := toks[k+1]
		return string(r[:n.start]) + "1" + string(r[n.end:last.end]), nil
	case close == open+1: // OPTION ()
		return string(r[:last.start]) + "MAXDOP 1)", nil
	default:
		return string(r[:last.start]) + ", MAXDOP 1)", nil
	}
}

func isPunct(t token, p string) bool { return t.kind == tOther && t.text == p }

// matching is the index of the ")" closing the "(" at toks[open], or -1.
func matching(toks []token, open int) int {
	depth := 0
	for i := open; i < len(toks); i++ {
		switch {
		case isPunct(toks[i], "("):
			depth++
		case isPunct(toks[i], ")"):
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func allDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}
