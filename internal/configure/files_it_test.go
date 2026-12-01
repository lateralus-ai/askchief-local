package configure

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/db"
	"github.com/lateralus-ai/askchief-local/internal/upload"

	_ "github.com/microsoft/go-mssqldb"
)

// TestFilesInAnotherDatabaseIT runs against a real SQL Server (CI's Linux
// job; ASKCHIEF_FILES_IT=1, ASKCHIEF_IT_SERVER, ASKCHIEF_IT_SA_PASSWORD): a
// product whose attached files live in a second database on the server. The
// attachments module grants the login's own user there, the check signs in
// as the login, the bridge reads a file in chunks into a resumable upload,
// and unticking the module revokes it there.
func TestFilesInAnotherDatabaseIT(t *testing.T) {
	if os.Getenv("ASKCHIEF_FILES_IT") != "1" {
		t.Skip("set ASKCHIEF_FILES_IT=1 with ASKCHIEF_IT_SERVER and ASKCHIEF_IT_SA_PASSWORD")
	}
	server, saPW := os.Getenv("ASKCHIEF_IT_SERVER"), os.Getenv("ASKCHIEF_IT_SA_PASSWORD")
	ctx := context.Background()
	sa, err := sql.Open("sqlserver", fmt.Sprintf("sqlserver://sa:%s@%s?database=master&encrypt=true&TrustServerCertificate=true",
		url.QueryEscape(saPW), server))
	if err != nil {
		t.Fatal(err)
	}
	defer sa.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := sa.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	cleanup := func() {
		for _, d := range []string{"FilesMainIT", "FilesStoreIT"} {
			sa.ExecContext(ctx, "IF DB_ID('"+d+"') IS NOT NULL BEGIN ALTER DATABASE ["+d+"] SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE ["+d+"] END") //nolint:errcheck
		}
		sa.ExecContext(ctx, "IF SUSER_ID('askchief_files_it') IS NOT NULL DROP LOGIN [askchief_files_it]") //nolint:errcheck
	}
	cleanup()
	defer cleanup()
	exec("CREATE DATABASE FilesMainIT")
	exec("CREATE DATABASE FilesStoreIT")
	exec("CREATE TABLE FilesMainIT.dbo.WO (ID int PRIMARY KEY, DESCR nvarchar(100))")
	exec("CREATE TABLE FilesMainIT.dbo.ATCH_LINK (FileGUID uniqueidentifier, TableName nvarchar(50), RowID int, Atch_Name nvarchar(200))")
	exec("CREATE TABLE FilesStoreIT.dbo.ATCH_FILE (ID int IDENTITY PRIMARY KEY, FileGUID uniqueidentifier NOT NULL, FileData varbinary(max), FileSizeKB int)")
	file := make([]byte, 700<<10)
	for i := range file {
		file[i] = byte(i*31 + i/997)
	}
	const guid = "6F9619FF-8B86-D011-B42D-00C04FC964FF"
	exec("INSERT FilesStoreIT.dbo.ATCH_FILE (FileGUID, FileData, FileSizeKB) VALUES (@g, @d, @k)",
		sql.Named("g", guid), sql.Named("d", file), sql.Named("k", len(file)/1024))
	exec("INSERT FilesMainIT.dbo.ATCH_LINK VALUES (@g, 'PLWO_ATCH', 1, 'report.pdf')", sql.Named("g", guid))

	cat := &catalog.Catalog{Version: "it.1", Type: "mssql", Products: []catalog.Product{{
		ID: "erp", Name: "ERP", Fingerprint: []string{"WO", "ATCH_LINK"}, MinMatch: 2,
		Modules: []catalog.Module{{ID: "pms", Name: "Maintenance"}, {ID: "att", Name: "Attachments (files)",
			Description: "files attached to records; also crew personal documents"}},
		Objects: []catalog.Object{
			{Name: "WO", Module: "pms", Pretick: true},
			{Name: "ATCH_LINK", Module: "att"},
			{Database: "FilesStoreIT", Name: "ATCH_FILE", Module: "att", Purpose: "file contents"},
		},
		Files: &catalog.Files{Database: "FilesStoreIT", Table: "ATCH_FILE", KeyColumn: "FileGUID", DataColumn: "FileData"},
	}}}
	dir := t.TempDir()
	s := &Session{Path: filepath.Join(dir, "config.json"), Cfg: &config.Config{RelayURL: "https://relay.example", BridgeToken: "t"}}
	s.UseCatalog(cat, "test")
	d := Draft{Name: "main", Server: server, Database: "FilesMainIT", TrustServerCertificate: true,
		Mode: "create", AdminUser: "sa", AdminPassword: saPW, Login: "askchief_files_it"}

	in, err := s.Inspect(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]Row{}
	for _, r := range in.Rows {
		keys[r.Key] = r
	}
	store, ok := keys["FilesStoreIT.dbo.ATCH_FILE"]
	if !ok || store.Module != "att" || store.Read {
		t.Fatalf("the other database's file table must be listed under its module, unticked: %+v", in.Rows)
	}
	choices := []Choice{{Key: "dbo.WO"}, {Key: "dbo.ATCH_LINK"}, {Key: "FilesStoreIT.dbo.ATCH_FILE"}}
	ch, err := s.Changes(d, choices)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Others) != 1 || !ch.Others[0].CreateUser || ch.Others[0].Tables != 1 || ch.Tables != 2 {
		t.Fatalf("changes %+v", ch)
	}
	res, err := s.Apply(ctx, d, choices)
	if err != nil {
		t.Fatal(err)
	}
	if res.Check == nil || !res.Check.OK || !strings.Contains(strings.Join(res.Statements, "\n"), "USE [FilesStoreIT];") {
		t.Fatalf("apply: %+v %+v", res.Check, res.Statements)
	}
	conn := s.Cfg.Connections[0]
	if conn.Selection.Files == nil || conn.Selection.Files.Database != "FilesStoreIT" {
		t.Fatalf("the file store must be saved with the selection: %+v", conn.Selection.Files)
	}

	m, err := db.OpenMSSQL(conn)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if check := m.SelfCheck(ctx); !check.OK {
		t.Fatalf("self-check: %+v", check)
	}
	size, err := m.FileSize(ctx, guid)
	if err != nil || size != int64(len(file)) {
		t.Fatalf("size %d, %v", size, err)
	}
	var mu sync.Mutex
	var got []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		got = append(got, b...)
		if len(got) == len(file) {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(got)-1))
		w.WriteHeader(http.StatusPermanentRedirect)
	}))
	defer srv.Close()
	u := &upload.Uploader{Sleep: func(context.Context, time.Duration) error { return nil }}
	if _, err := u.Send(ctx, srv.URL, size, upload.Quantum, func(ctx context.Context, off int64, n int) ([]byte, error) {
		return m.FileChunk(ctx, guid, off, n)
	}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, file) {
		t.Fatalf("uploaded %d bytes that differ from the file", len(got))
	}
	if _, err := m.FileSize(ctx, "00000000-0000-0000-0000-000000000000"); err != db.ErrFileNotFound {
		t.Fatalf("an unknown key: %v", err)
	}

	// Unticking the file table revokes it in the other database.
	if _, err := s.Inspect(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(ctx, d, []Choice{{Key: "dbo.WO"}}); err != nil {
		t.Fatal(err)
	}
	m2, err := db.OpenMSSQL(s.Cfg.Connections[0])
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	if _, err := m2.FileSize(ctx, guid); err == nil {
		t.Fatal("after unticking, the file table must be unreadable")
	}
	var granted int
	if err := sa.QueryRowContext(ctx, `SELECT COUNT(*) FROM FilesStoreIT.sys.database_permissions dp
JOIN FilesStoreIT.sys.database_principals u ON u.principal_id = dp.grantee_principal_id
WHERE u.name = 'askchief_files_it' AND dp.class = 1`).Scan(&granted); err != nil || granted != 0 {
		t.Fatalf("permissions left in the file store: %d (%v)", granted, err)
	}
}
