package db

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"

	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/sqlguard"
)

func TestQueryRunsInARolledBackTransaction(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectExec(regexp.QuoteMeta("SET LOCK_TIMEOUT 10000")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT TOP 5 ID FROM work_orders WHERE X = @x")).
		WithArgs(sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"ID"}).AddRow(int64(1)).AddRow(int64(2)))
	mock.ExpectRollback() // never a commit

	res, err := runQuery(context.Background(), db, "SELECT TOP 5 ID FROM work_orders WHERE X = @x", map[string]any{"x": float64(3)})
	if err != nil {
		t.Fatal(err)
	}
	if res.RowCount != 2 || res.Truncated || res.Columns[0].Name != "ID" {
		t.Fatalf("result %+v", res)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRefusedQueryNeverReachesTheDatabase(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = runQuery(context.Background(), db, "DELETE FROM work_orders", nil)
	if !errors.Is(err, sqlguard.ErrRefused) {
		t.Fatalf("err %v, want refused", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err) // no calls were expected, so none were made
	}
}

func TestRowCap(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows := sqlmock.NewRows([]string{"N"})
	for i := 0; i < MaxRows+10; i++ {
		rows.AddRow(int64(i))
	}
	mock.ExpectExec("SET LOCK_TIMEOUT").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT N FROM t").WillReturnRows(rows)
	mock.ExpectRollback()
	res, err := runQuery(context.Background(), db, "SELECT N FROM t", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.RowCount != MaxRows || !res.Truncated || res.Note == "" {
		t.Fatalf("rows %d truncated %v", res.RowCount, res.Truncated)
	}
}

func TestBadParams(t *testing.T) {
	for _, p := range []map[string]any{
		{"x; DROP": "1"},
		{"1x": "1"},
		{"x": map[string]any{"a": 1}},
		{"x": []any{1}},
	} {
		if _, err := namedArgs(p); !errors.Is(err, sqlguard.ErrRefused) {
			t.Errorf("namedArgs(%v) = %v, want refused", p, err)
		}
	}
}

func TestConvert(t *testing.T) {
	ts := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		typ  string
		in   any
		want any
	}{
		{"decimal", []byte("123.45"), "123.45"},
		{"money", []byte("10.0000"), "10.0000"},
		{"uniqueidentifier", []byte{0x33, 0x22, 0x11, 0x00, 0x55, 0x44, 0x77, 0x66, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff},
			"00112233-4455-6677-8899-AABBCCDDEEFF"},
		{"varbinary", []byte{1, 2, 3}, "AQID"},
		{"nvarchar", "x", "x"},
		{"datetime", ts, "2026-11-30T10:00:00Z"},
		{"int", int64(5), int64(5)},
		{"int", nil, nil},
	}
	for _, c := range cases {
		if got := convert(c.typ, c.in); got != c.want {
			t.Errorf("convert(%s, %v) = %v, want %v", c.typ, c.in, got, c.want)
		}
	}
	big := convert("varbinary", make([]byte, MaxCellBytes+1))
	if s, _ := big.(string); !strings.Contains(s, "not shown") {
		t.Errorf("big binary: %v", big)
	}
}

func TestDSN(t *testing.T) {
	d := dsn(config.Connection{Server: "db", Port: 1433, Database: "ERP", TrustServerCertificate: true}, "askchief", "p@ss/word")
	for _, want := range []string{"sqlserver://askchief:p%40ss%2Fword@db:1433", "database=ERP", "encrypt=true", "TrustServerCertificate=true"} {
		if !strings.Contains(d, want) {
			t.Errorf("dsn %q missing %q", d, want)
		}
	}
	if w := dsn(config.Connection{Server: "db", Database: "ERP"}, "", ""); strings.Contains(w, "@") {
		t.Errorf("Windows authentication must send no user: %q", w)
	}
}

func TestDSNNamedInstance(t *testing.T) {
	d := dsn(config.Connection{Server: `localhost\SQLEXPRESS`, Database: "ERP"}, "", "")
	u, err := url.Parse(d)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "localhost" || u.Path != "/SQLEXPRESS" {
		t.Fatalf("host %q path %q from %s", u.Host, u.Path, d)
	}
}

// An old server speaking only TLS 1.0 must still be reachable (found on SQL
// Server 2012-2016 with Windows' TLS 1.1 and 1.2 off: scripts/compat-gcp.sh).
func TestDSNAcceptsTLS10(t *testing.T) {
	d := dsn(config.Connection{Server: "db", Database: "ERP"}, "u", "p")
	u, err := url.Parse(d)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Query().Get("tlsmin"); got != "1.0" {
		t.Fatalf("tlsmin %q in %s", got, d)
	}
}

func TestRevokedAlready(t *testing.T) {
	for msg, want := range map[string]bool{
		"mssql: Cannot find the object 'PLWO', because it does not exist or you do not have permission.":                     true,
		`mssql: Cannot find the user 'NT SERVICE\askchief-bridge', because it does not exist or you do not have permission.`: true,
		"mssql: The server principal \"sa\" is not able to access the database":                                              false,
	} {
		if got := revokedAlready(errors.New(msg)); got != want {
			t.Errorf("%q: %v", msg, got)
		}
	}
}
