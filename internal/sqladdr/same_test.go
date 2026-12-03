package sqladdr

import "testing"

func TestSameServer(t *testing.T) {
	type c struct {
		a     string
		aPort int
		b     string
		bPort int
		same  bool
	}
	for _, tc := range []c{
		{`localhost\SQLEXPRESS`, 60002, `localhost\SQLEXPRESS`, 0, true},
		{`localhost:60002\SQLEXPRESS`, 0, `localhost\SQLEXPRESS`, 60002, true},
		{`localhost:60002\SQLEXPRESS`, 0, `.\SQLEXPRESS`, 0, true},
		{`(local)\SQLEXPRESS`, 0, `SQL-01\SQLEXPRESS`, 0, true},
		{`sql-01.corp.example\SQLEXPRESS`, 0, `localhost\SQLEXPRESS`, 0, true},
		{"localhost,60002", 0, "127.0.0.1", 60002, true},
		{".", 0, "localhost", 0, true},
		{`localhost\MSSQLSERVER`, 0, "localhost", 0, true},
		{"OFFICE", 0, "office,1433", 0, true},
		{"OFFICE", 0, "OFFICE", 60002, false},
		{"OFFICE,60001", 0, "OFFICE", 60002, false},
		{`localhost\SQLEXPRESS`, 0, `localhost\OTHER`, 0, false},
		{`localhost\SQLEXPRESS`, 0, `OFFICE\SQLEXPRESS`, 0, false},
		{"localhost,60001", 0, "localhost,60002", 0, false},
	} {
		if got := SameServer(tc.a, tc.aPort, tc.b, tc.bPort, "SQL-01"); got != tc.same {
			t.Errorf("SameServer(%q,%d, %q,%d) = %v", tc.a, tc.aPort, tc.b, tc.bPort, got)
		}
		if got := SameServer(tc.b, tc.bPort, tc.a, tc.aPort, "SQL-01"); got != tc.same {
			t.Errorf("SameServer(%q,%d, %q,%d) = %v (swapped)", tc.b, tc.bPort, tc.a, tc.aPort, got)
		}
	}
}

func TestLocal(t *testing.T) {
	for s, want := range map[string]bool{
		"localhost": true, ".": true, "(local)": true, "127.0.0.1": true, "SQL-01": true, "sql-01.corp.example": true,
		"OFFICE": false, "10.0.0.5": false, "": false,
	} {
		if got := Parse(s).Local("SQL-01.corp.example"); got != want {
			t.Errorf("%q: %v", s, got)
		}
	}
}
