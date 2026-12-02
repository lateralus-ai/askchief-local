package configure

import (
	"reflect"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
	"github.com/lateralus-ai/askchief-local/internal/config"
	"github.com/lateralus-ai/askchief-local/internal/db"
)

const cat = `{"version":"v2","type":"mssql","technical":["HLP_%"],"products":[
 {"id":"erp","name":"An ERP","fingerprint":["WO","CREW","PAY"],"min_match":2,
  "modules":[{"id":"pms","name":"Maintenance"},{"id":"crew","name":"Crew"}],
  "objects":[
   {"name":"WO","module":"pms","purpose":"Work orders","pretick":true},
   {"name":"CREW","module":"crew","pretick":true,"exclude_columns":[{"name":"PASSPORT","reason":"identity document"}]},
   {"name":"SITES","module":"pms","pretick":true,"columns":["ID","VSL"]},
   {"name":"PAY","module":"crew","sensitive":"payroll"},
   {"name":"fnDUE","module":"pms","pretick":true},
   {"name":"LATER","module":"pms","pretick":true}]}]}`

func inv() []db.Object {
	return []db.Object{
		{Schema: "dbo", Name: "WO", Kind: "table", Columns: []string{"ID", "DUE"}},
		{Schema: "dbo", Name: "CREW", Kind: "table", Columns: []string{"ID", "NAME", "PASSPORT"}},
		{Schema: "dbo", Name: "SITES", Kind: "table", Columns: []string{"ID", "VSL", "CONN_STRING"}},
		{Schema: "dbo", Name: "PAY", Kind: "table", Columns: []string{"ID", "IBAN"}},
		{Schema: "dbo", Name: "HLP_TMP", Kind: "table", Columns: []string{"X"}},
		{Schema: "dbo", Name: "MISC", Kind: "table", Columns: []string{"X"}},
		{Schema: "dbo", Name: "fnDUE", Kind: "function"},
		{Schema: "dbo", Name: "LATER", Kind: "table", Columns: []string{"X"}},
	}
}

func load(t *testing.T) (*catalog.Catalog, *catalog.Product) {
	t.Helper()
	c, err := catalog.Parse([]byte(cat))
	if err != nil {
		t.Fatal(err)
	}
	return c, c.Product("erp")
}

func byKey(rows []Row) map[string]Row {
	m := map[string]Row{}
	for _, r := range rows {
		m[r.Key] = r
	}
	return m
}

func TestBuildRowsFirstTime(t *testing.T) {
	c, p := load(t)
	rows, modules := BuildRows(inv(), c, p, nil)
	r := byKey(rows)
	if !r["dbo.WO"].Read || r["dbo.WO"].Partial || r["dbo.WO"].Module != "pms" || r["dbo.WO"].Purpose != "Work orders" {
		t.Errorf("WO: %+v", r["dbo.WO"])
	}
	crew := r["dbo.CREW"]
	if !crew.Read || !crew.Partial {
		t.Errorf("CREW is partial: %+v", crew)
	}
	for _, col := range crew.Columns {
		if col.Name == "PASSPORT" && (col.Ticked || col.Excluded != "identity document") {
			t.Errorf("PASSPORT excluded with its reason: %+v", col)
		}
		if col.Name == "NAME" && !col.Ticked {
			t.Error("NAME ticked")
		}
	}
	sites := r["dbo.SITES"]
	if !sites.Partial || sites.Columns[2].Ticked || sites.Columns[2].Excluded == "" {
		t.Errorf("SITES: only the listed columns: %+v", sites.Columns)
	}
	if r["dbo.PAY"].Read || r["dbo.PAY"].Sensitive != "payroll" {
		t.Errorf("PAY unticked, with the reason: %+v", r["dbo.PAY"])
	}
	if !r["dbo.HLP_TMP"].Technical || r["dbo.HLP_TMP"].Read || r["dbo.MISC"].Technical || r["dbo.MISC"].Module != otherModule {
		t.Errorf("technical and other: %+v %+v", r["dbo.HLP_TMP"], r["dbo.MISC"])
	}
	if !r["dbo.fnDUE"].Read || r["dbo.fnDUE"].Kind != "function" {
		t.Errorf("function pre-ticked: %+v", r["dbo.fnDUE"])
	}
	if modules[len(modules)-1].ID != otherModule {
		t.Errorf("Other comes last: %v", modules)
	}
	if rows[len(rows)-1].Module != otherModule {
		t.Error("rows ordered by module")
	}
}

func TestBuildRowsSavedAndNew(t *testing.T) {
	c, p := load(t)
	saved := &config.Selection{
		Objects: []config.Grant{
			{Schema: "dbo", Name: "WO", Kind: "table", Read: true, Write: true},
			{Schema: "dbo", Name: "CREW", Kind: "table", Read: true, Columns: []string{"ID"}},
			{Schema: "dbo", Name: "MISC", Kind: "table", Read: true},
		},
		// LATER was added to the catalog since.
		Known: []string{"dbo.WO", "dbo.CREW", "dbo.SITES", "dbo.PAY", "dbo.fnDUE"},
	}
	r := byKey(func() []Row { rows, _ := BuildRows(inv(), c, p, saved); return rows }())
	if !r["dbo.WO"].Write || !r["dbo.MISC"].Read {
		t.Error("saved choices shown")
	}
	if r["dbo.SITES"].Read || r["dbo.fnDUE"].Read {
		t.Error("unticked since: not ticked again by the catalog")
	}
	if !r["dbo.LATER"].New || r["dbo.LATER"].Read {
		t.Errorf("new in the catalog: marked, never ticked: %+v", r["dbo.LATER"])
	}
	if r["dbo.WO"].New {
		t.Error("known objects aren't new")
	}
	var ticked []string
	for _, col := range r["dbo.CREW"].Columns {
		if col.Ticked {
			ticked = append(ticked, col.Name)
		}
	}
	if !reflect.DeepEqual(ticked, []string{"ID"}) {
		t.Errorf("saved columns: %v", ticked)
	}
}

func TestBuildRowsNoProduct(t *testing.T) {
	c, _ := load(t)
	rows, _ := BuildRows(inv(), c, nil, nil)
	for _, r := range rows {
		if r.Read {
			t.Errorf("nothing ticked without a product: %s", r.Key)
		}
	}
}

func TestToGrants(t *testing.T) {
	got, err := ToGrants(inv(), []Choice{
		{Key: "dbo.wo", Write: true},
		{Key: "dbo.CREW", Columns: []string{"id", "NAME"}},
		{Key: "dbo.SITES", Columns: []string{"ID", "VSL", "CONN_STRING"}},
		{Key: "dbo.fnDUE"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []config.Grant{
		{Schema: "dbo", Name: "CREW", Kind: "table", Read: true, Columns: []string{"ID", "NAME"}},
		{Schema: "dbo", Name: "fnDUE", Kind: "function", Read: true},
		{Schema: "dbo", Name: "SITES", Kind: "table", Read: true}, // every column: the whole table
		{Schema: "dbo", Name: "WO", Kind: "table", Read: true, Write: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	bad := map[string][]Choice{
		"unknown object":       {{Key: "dbo.NOPE"}},
		"unknown column":       {{Key: "dbo.CREW", Columns: []string{"SALARY"}}},
		"write on a function":  {{Key: "dbo.fnDUE", Write: true}},
		"columns of function":  {{Key: "dbo.fnDUE", Columns: []string{"x"}}},
		"chosen twice":         {{Key: "dbo.WO"}, {Key: "DBO.wo"}},
		"injection in the key": {{Key: "dbo.WO]; DROP TABLE x--"}},
	}
	for name, ch := range bad {
		if _, err := ToGrants(inv(), ch); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPreticked(t *testing.T) {
	c, p := load(t)
	rows, _ := BuildRows(inv(), c, p, nil)
	got := Preticked(rows)
	keys := []string{}
	for _, ch := range got {
		keys = append(keys, ch.Key)
		if ch.Key == "dbo.CREW" && strings.Join(ch.Columns, ",") != "ID,NAME" {
			t.Errorf("CREW's pre-ticked columns: %v", ch.Columns)
		}
	}
	for _, k := range keys {
		if k == "dbo.PAY" {
			t.Error("sensitive objects aren't pre-ticked")
		}
	}
	if len(keys) != 5 {
		t.Errorf("pre-ticked: %v", keys)
	}
}

func TestAWindowsConnectionDefaultsToTheServiceAccount(t *testing.T) {
	d := Draft{Name: "erp", Server: "localhost", Database: "ERP", Auth: "windows", Mode: "create"}
	if err := d.normalize(); err != nil {
		t.Fatal(err)
	}
	if d.Login != `NT SERVICE\askchief-bridge` {
		t.Fatalf("login %q", d.Login)
	}
	sql := Draft{Name: "erp", Server: "localhost", Database: "ERP", Mode: "create", AdminUser: "sa"}
	if err := sql.normalize(); err != nil || sql.Login != "askchief" {
		t.Fatalf("sql login %q (%v)", sql.Login, err)
	}
}

const restCat = `{"version":"v3","type":"mssql","technical":["HLP_%"],"products":[
 {"id":"erp","name":"An ERP","fingerprint":["WO","CREW"],"min_match":1,"pretick_rest":true,
  "modules":[{"id":"pms","name":"Maintenance"},{"id":"crew","name":"Crew"}],
  "exclude":[{"pattern":"usr%","reason":"user accounts"},{"pattern":"%_pwd","reason":"passwords"},{"pattern":"HLP_%","reason":"never shown"}],
  "objects":[
   {"name":"WO","module":"pms","pretick":true},
   {"name":"USRMAP","module":"pms","pretick":true},
   {"name":"CREW","module":"crew","pretick":true,"exclude_columns":[{"name":"PASSPORT","reason":"identity document"}]},
   {"name":"PAY","module":"crew","sensitive":"payroll"},
   {"name":"OPTIONAL","module":"pms"}]}]}`

func restInv() []db.Object {
	n := func(v int64) *int64 { return &v }
	return []db.Object{
		{Schema: "dbo", Name: "WO", Kind: "table", Rows: n(0), Columns: []string{"ID"}},
		{Schema: "dbo", Name: "USRMAP", Kind: "table", Rows: n(3), Columns: []string{"ID"}},
		{Schema: "dbo", Name: "CREW", Kind: "table", Rows: n(9), Columns: []string{"ID", "PASSPORT"}},
		{Schema: "dbo", Name: "PAY", Kind: "table", Rows: n(9), Columns: []string{"ID"}},
		{Schema: "dbo", Name: "OPTIONAL", Kind: "table", Rows: n(9), Columns: []string{"ID"}},
		{Schema: "dbo", Name: "STOCK", Kind: "table", Rows: n(120), Columns: []string{"ID", "QTY"}},
		{Schema: "dbo", Name: "EMPTY", Kind: "table", Rows: n(0), Columns: []string{"ID"}},
		{Schema: "dbo", Name: "UNCOUNTED", Kind: "table", Columns: []string{"ID"}},
		{Schema: "dbo", Name: "HLP_CACHE", Kind: "table", Rows: n(50), Columns: []string{"ID"}},
		{Schema: "dbo", Name: "USRLIST", Kind: "table", Rows: n(5), Columns: []string{"ID"}},
		{Schema: "dbo", Name: "WEB_PWD", Kind: "table", Rows: n(5), Columns: []string{"ID"}},
		{Schema: "dbo", Name: "fnCALC", Kind: "function"},
	}
}

func loadRest(t *testing.T) (*catalog.Catalog, *catalog.Product) {
	t.Helper()
	c, err := catalog.Parse([]byte(restCat))
	if err != nil {
		t.Fatal(err)
	}
	return c, c.Product("erp")
}

func TestPretickRestFirstTime(t *testing.T) {
	c, p := loadRest(t)
	rows, modules := BuildRows(restInv(), c, p, nil)
	r := byKey(rows)
	if !r["dbo.STOCK"].Read || r["dbo.STOCK"].Partial || r["dbo.STOCK"].Module != otherModule || r["dbo.STOCK"].Sensitive != "" {
		t.Errorf("a table with rows the catalog doesn't name is pre-ticked whole: %+v", r["dbo.STOCK"])
	}
	for _, k := range []string{"dbo.EMPTY", "dbo.UNCOUNTED", "dbo.HLP_CACHE", "dbo.USRLIST", "dbo.WEB_PWD", "dbo.fnCALC"} {
		if r[k].Read {
			t.Errorf("%s is pre-ticked", k)
		}
	}
	if !r["dbo.HLP_CACHE"].Technical {
		t.Error("a technical table stays technical, even when an exclude matches it too")
	}
	if r["dbo.USRLIST"].Sensitive != "user accounts" || r["dbo.WEB_PWD"].Sensitive != "passwords" {
		t.Errorf("exclude reasons: %q, %q", r["dbo.USRLIST"].Sensitive, r["dbo.WEB_PWD"].Sensitive)
	}
	// The catalog's own objects keep their proposal: exclude doesn't touch
	// them, and pretick_rest doesn't tick what the catalog leaves unticked.
	if !r["dbo.USRMAP"].Read || r["dbo.USRMAP"].Sensitive != "" {
		t.Errorf("a catalog object matching an exclude pattern: %+v", r["dbo.USRMAP"])
	}
	if !r["dbo.WO"].Read {
		t.Error("a pre-ticked catalog object is ticked even when empty")
	}
	if r["dbo.PAY"].Read || r["dbo.PAY"].Sensitive != "payroll" || r["dbo.OPTIONAL"].Read {
		t.Errorf("catalog objects without pretick: PAY %+v, OPTIONAL %+v", r["dbo.PAY"], r["dbo.OPTIONAL"])
	}
	if !r["dbo.CREW"].Read || !r["dbo.CREW"].Partial {
		t.Errorf("CREW keeps its partial proposal: %+v", r["dbo.CREW"])
	}
	if last := modules[len(modules)-1]; last.ID != otherModule || last.Name != "Other tables" {
		t.Errorf("other module: %+v", last)
	}

	keys := map[string]bool{}
	for _, ch := range Preticked(rows) {
		keys[ch.Key] = true
		if ch.Key == "dbo.STOCK" && len(ch.Columns) != 0 {
			t.Errorf("STOCK is granted whole: %v", ch.Columns)
		}
	}
	want := map[string]bool{"dbo.WO": true, "dbo.USRMAP": true, "dbo.CREW": true, "dbo.STOCK": true}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("the unattended \"detected\" choices: %v", keys)
	}
}

func TestPretickRestLeavesASavedSelectionAlone(t *testing.T) {
	c, p := loadRest(t)
	saved := &config.Selection{
		Objects: []config.Grant{{Schema: "dbo", Name: "WO", Kind: "table", Read: true}},
		Known:   []string{"dbo.WO"},
	}
	rows, _ := BuildRows(restInv(), c, p, saved)
	for _, r := range rows {
		if r.Read != (r.Key == "dbo.WO") {
			t.Errorf("%s: read %v", r.Key, r.Read)
		}
	}
	if r := byKey(rows)["dbo.USRLIST"]; r.Sensitive != "user accounts" {
		t.Errorf("the exclude reason is still shown: %+v", r)
	}
}

func TestWithoutPretickRestNothingElseIsTicked(t *testing.T) {
	c, p := loadRest(t)
	p.PretickRest = false
	rows, modules := BuildRows(restInv(), c, p, nil)
	r := byKey(rows)
	if r["dbo.STOCK"].Read {
		t.Error("STOCK is ticked without pretick_rest")
	}
	if r["dbo.USRLIST"].Sensitive != "user accounts" {
		t.Error("exclude works on its own")
	}
	if modules[len(modules)-1].Name != "Other (not used by Ask Chief)" {
		t.Errorf("other module: %+v", modules[len(modules)-1])
	}
}
