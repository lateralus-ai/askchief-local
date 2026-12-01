package grants

import (
	"regexp"
	"strings"
	"testing"
)

// unbracket reads SQL Server bracket-quoted identifiers out of s: it returns
// s with each [..] replaced by "#" and the identifiers in order. ok is false
// when a bracket is not closed.
func unbracket(s string) (skeleton string, ids []string, ok bool) {
	// Byte-wise: brackets are ASCII, and names may hold any bytes.
	var b strings.Builder
	r := []byte(s)
	for i := 0; i < len(r); i++ {
		if r[i] != '[' {
			b.WriteByte(r[i])
			continue
		}
		var id strings.Builder
		closed := false
		for i++; i < len(r); i++ {
			if r[i] == ']' {
				if i+1 < len(r) && r[i+1] == ']' {
					id.WriteByte(']')
					i++
					continue
				}
				closed = true
				break
			}
			id.WriteByte(r[i])
		}
		if !closed {
			return "", nil, false
		}
		b.WriteString("#")
		ids = append(ids, id.String())
	}
	return b.String(), ids, true
}

// FuzzQuote: any identifier quotes into exactly one bracketed name that reads
// back as itself.
func FuzzQuote(f *testing.F) {
	for _, s := range []string{"", "a", "a]b", "]]", "[", "ΠΛΟΙΑ", "with space", "x'y\"z", strings.Repeat("]", 200)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		skel, ids, ok := unbracket(Quote(s))
		if !ok || skel != "#" || len(ids) != 1 || ids[0] != s {
			t.Fatalf("Quote(%q) = %q reads back as %q %q %v", s, Quote(s), skel, ids, ok)
		}
	})
}

var statementShape = regexp.MustCompile(`^(GRANT|REVOKE) (SELECT|INSERT|UPDATE|EXECUTE)( \(#(, #)*\))? ON OBJECT::#\.# (TO|FROM) #;$`)

// FuzzScript: whatever the names, every statement has exactly the shape
// GRANT|REVOKE <perm> [(<cols>)] ON OBJECT::<schema>.<object> TO|FROM <login>;
// with every name quoted, so no name can add SQL.
func FuzzScript(f *testing.F) {
	f.Add("dbo", "PLWO", "ID", "askchief", true, false)
	f.Add("s]; DROP TABLE x;--", "o[", "c]]", "p'", false, true)
	f.Add("ΣΧΗΜΑ", "ΠΙΝΑΚΑΣ", "ΣΤΗΛΗ", "askchief", true, true)
	f.Fuzz(func(t *testing.T, schema, object, column, principal string, columnLevel, write bool) {
		g := Perm{Schema: schema, Object: object, Permission: "SELECT"}
		if columnLevel {
			g.Column = column
		}
		desired := []Perm{g}
		if write {
			desired = append(desired, Perm{Schema: schema, Object: object, Permission: "INSERT"})
		}
		current := []Perm{{Schema: object, Object: schema, Permission: "UPDATE"}, {Schema: schema, Object: object, Column: column + "x", Permission: "SELECT"}}
		for _, st := range Script(principal, current, desired) {
			skel, ids, ok := unbracket(st)
			if !ok || !statementShape.MatchString(skel) {
				t.Fatalf("statement %q has shape %q", st, skel)
			}
			if ids[len(ids)-1] != principal {
				t.Fatalf("statement %q names principal %q, not %q", st, ids[len(ids)-1], principal)
			}
		}
	})
}
