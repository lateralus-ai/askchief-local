package sqladdr

import "testing"

func TestParseReadsEveryWayAServerIsWritten(t *testing.T) {
	for _, c := range []struct {
		in   string
		want Address
	}{
		{"ERP-PROD-WE-001", Address{Host: "ERP-PROD-WE-001"}},
		{"  localhost  ", Address{Host: "localhost"}},
		{"localhost,60002", Address{Host: "localhost", Port: 60002}},
		{"localhost , 60002", Address{Host: "localhost", Port: 60002}},
		{"localhost:60002", Address{Host: "localhost", Port: 60002}},
		{"tcp:ERP-PROD-WE-001,60002", Address{Host: "ERP-PROD-WE-001", Port: 60002}},
		{"TCP:localhost", Address{Host: "localhost"}},
		{`ERP-PROD-WE-001\MSSQLSERVER`, Address{Host: "ERP-PROD-WE-001"}},
		{`localhost\mssqlserver,60002`, Address{Host: "localhost", Port: 60002}},
		{`localhost\SQLEXPRESS`, Address{Host: "localhost", Instance: "SQLEXPRESS"}},
		{`localhost\SQLEXPRESS,1500`, Address{Host: "localhost", Instance: "SQLEXPRESS", Port: 1500}},
		{`localhost\MICROSOFT##WID`, Address{Host: "localhost", Instance: "MICROSOFT##WID"}},
		{".", Address{Host: "localhost"}},
		{`(local)\SQLEXPRESS`, Address{Host: "localhost", Instance: "SQLEXPRESS"}},
		{"10.0.0.5,1433", Address{Host: "10.0.0.5", Port: 1433}},
		{"10.0.0.5:1433", Address{Host: "10.0.0.5", Port: 1433}},
		{"[::1]:60002", Address{Host: "::1", Port: 60002}},
		{"[::1]", Address{Host: "::1"}},
		{"::1", Address{Host: "::1"}},
		{"fe80::1:2", Address{Host: "fe80::1:2"}},
		{"fe80::1,1433", Address{Host: "fe80::1", Port: 1433}},
		{"db.example.com,1433", Address{Host: "db.example.com", Port: 1433}},
		{"host:notaport", Address{Host: "host:notaport"}},
		{"host,0", Address{Host: "host,0"}},
		{"host,70000", Address{Host: "host,70000"}},
	} {
		if got := Parse(c.in); got != c.want {
			t.Errorf("Parse(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
}

func TestAnAddressIsWrittenInSQLServersForm(t *testing.T) {
	for in, want := range map[string]string{
		"localhost:60002":             "localhost,60002",
		`localhost\MSSQLSERVER`:       "localhost",
		`localhost\SQLEXPRESS,1500`:   `localhost\SQLEXPRESS,1500`,
		"ERP-PROD-WE-001":             "ERP-PROD-WE-001",
		`tcp:ERP-PROD-WE-001\SQL2022`: `ERP-PROD-WE-001\SQL2022`,
	} {
		if got := Parse(in).String(); got != want {
			t.Errorf("Parse(%q).String() = %q, want %q", in, got, want)
		}
	}
}

func TestSplitKeepsAPortGivenApart(t *testing.T) {
	if s, p := Split("localhost,60002", 0); s != "localhost" || p != 60002 {
		t.Fatalf("Split = %q, %d", s, p)
	}
	if s, p := Split("localhost:1500", 60002); s != "localhost" || p != 60002 {
		t.Fatalf("a separate port should win: %q, %d", s, p)
	}
	if s, p := Split(`localhost\MSSQLSERVER`, 0); s != "localhost" || p != 0 {
		t.Fatalf("Split = %q, %d", s, p)
	}
}
