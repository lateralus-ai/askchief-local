package configure

import (
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/db"
)

const filesCat = `{"version":"v3","type":"mssql","products":[
 {"id":"erp","name":"An ERP","fingerprint":["WO","LINK"],"min_match":2,
  "modules":[{"id":"pms","name":"Maintenance"},{"id":"att","name":"Attachments (files)","description":"Files attached to records"}],
  "objects":[
   {"name":"WO","module":"pms","pretick":true},
   {"name":"LINK","module":"att"},
   {"database":"STORE","name":"FILES","module":"att"}],
  "files":{"database":"STORE","table":"FILES","key_column":"G","data_column":"DATA"}}]}`

func TestCatalogNamesAnotherDatabase(t *testing.T) {
	c, err := catalog.Parse([]byte(filesCat))
	if err != nil {
		t.Fatal(err)
	}
	p := &c.Products[0]
	if got := p.OtherDatabases(); len(got) != 1 || got[0] != "STORE" {
		t.Fatalf("other databases %v", got)
	}
	if k := p.Objects[2].Key(); k != "STORE.dbo.FILES" {
		t.Fatalf("key %q", k)
	}
	if p.Files == nil || p.Files.KeyColumn != "G" || p.Modules[1].Description == "" {
		t.Fatalf("files %+v modules %+v", p.Files, p.Modules)
	}
	if _, err := catalog.Parse([]byte(`{"version":"v","type":"mssql","products":[{"id":"x","name":"X","fingerprint":["A"],"min_match":1,"files":{"table":"F"}}]}`)); err == nil {
		t.Fatal("a file store without its key and data columns must be refused")
	}
}

func TestGrantsKeepTheirDatabase(t *testing.T) {
	inventory := []db.Object{
		{Schema: "dbo", Name: "WO", Kind: "table"},
		{Database: "STORE", Schema: "dbo", Name: "FILES", Kind: "table", Columns: []string{"G", "DATA"}},
	}
	gs, err := ToGrants(inventory, []Choice{{Key: "dbo.WO"}, {Key: "store.dbo.files"}})
	if err != nil {
		t.Fatal(err)
	}
	own, other, names := splitByDatabase(gs)
	if len(own) != 1 || own[0].Name != "WO" || len(other["store"]) != 1 || other["store"][0].Database != "" || names["store"] != "STORE" {
		t.Fatalf("own %+v other %+v names %v", own, other, names)
	}
}

func TestTheFileStoreIsSavedOnlyWhenGranted(t *testing.T) {
	c, _ := catalog.Parse([]byte(filesCat))
	p := &c.Products[0]
	store := config.Grant{Database: "STORE", Schema: "dbo", Name: "FILES", Kind: "table", Read: true}
	if f := filesGranted(p, []config.Grant{store}, "ERP"); f == nil || f.Database != "STORE" || f.DataColumn != "DATA" {
		t.Fatalf("granted: %+v", f)
	}
	if f := filesGranted(p, []config.Grant{{Schema: "dbo", Name: "WO", Read: true}}, "ERP"); f != nil {
		t.Fatalf("not granted: %+v", f)
	}
	partial := store
	partial.Columns = []string{"G"}
	if f := filesGranted(p, []config.Grant{partial}, "ERP"); f != nil {
		t.Fatalf("without the data column: %+v", f)
	}
	// The connection's own database holds the store: no database is saved.
	own := store
	own.Database = ""
	if f := filesGranted(p, []config.Grant{own}, "store"); f == nil || f.Database != "" {
		t.Fatalf("own database: %+v", f)
	}
}

// Another database whose grants already match adds nothing to the applied
// statements: a USE line alone would be counted as a change the review
// never listed (the review said 1, the result 2).
func TestAnUnchangedOtherDatabaseShowsNoUseLine(t *testing.T) {
	if got := shownFor("STORE", nil); len(got) != 0 {
		t.Fatalf("unchanged: %v", got)
	}
	got := shownFor("STORE", []string{"GRANT SELECT ON [dbo].[FILES] TO [x];"})
	if len(got) != 2 || got[0] != "USE [STORE];" {
		t.Fatalf("changed: %v", got)
	}
}
