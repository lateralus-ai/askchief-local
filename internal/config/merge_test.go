package config

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// A configuration a newer bridge saved (fields this one doesn't know, at
// any level) is read, and saving it keeps them: a rollback never loses a
// newer bridge's settings.
func TestFieldsFromANewerBridgeAreReadAndKept(t *testing.T) {
	p := write(t, `{"relay_url":"https://relay.example.com","bridge_token":"tok","added_in_v9":{"x":1},
	  "connections":[{"name":"erp","type":"mssql","server":"db","database":"ERP","user":"u","pool_size":7,
	    "selection":{"objects":[{"schema":"dbo","name":"T","kind":"table","read":true,"masked":["c"]}],"applied_at":"2026-12-01T00:00:00Z"}}]}`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	c.BridgeName = "Office server"
	c.Connections[0].Server = "db2"
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	for _, want := range []string{`"added_in_v9"`, `"pool_size": 7`, `"masked"`, `"bridge_name": "Office server"`, `"server": "db2"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("lost %s:\n%s", want, raw)
		}
	}
	// Saved to another file (the setup's moved to the service's): whole,
	// with the fields it was read with.
	other := write(t, `{"relay_url":"https://relay.example.com","bridge_token":"old","connections":[]}`)
	if err := c.Save(other); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(other)
	if !strings.Contains(string(raw), `"added_in_v9"`) || !strings.Contains(string(raw), `"bridge_token": "tok"`) || !strings.Contains(string(raw), `"database": "ERP"`) {
		t.Errorf("moved:\n%s", raw)
	}
}

func TestACorruptFileIsUnreadable(t *testing.T) {
	p := write(t, `{"relay_url":`)
	_, err := Load(p)
	var u *UnreadableError
	if !errors.As(err, &u) || u.Path != p {
		t.Fatalf("%v", err)
	}
	if !strings.HasPrefix(err.Error(), "The bridge's settings at "+p+" can't be read: restore them, or remove the bridge and set it up again.\nDetails: ") {
		t.Errorf("%q", err)
	}
}

const shared = `{"relay_url":"https://relay.example.com","bridge_token":"tok","connections":[
  {"name":"A","type":"mssql","server":"s","database":"A","user":"askchief","password":"a1","created_login":true}]}`

// Two writers of one file (the service and the setup app), each saving its
// own change: neither loses the other's.
func TestTwoWritersKeepEachOthersChanges(t *testing.T) {
	p := write(t, shared)
	service, _ := Load(p)
	setup, _ := Load(p)
	// The setup adds a database and changes A's server.
	setup.Connections = append(setup.Connections, Connection{Name: "B", Type: "mssql", Server: "s", Database: "B", Auth: "windows"})
	setup.Connections[0].TrustServerCertificate = true
	if err := setup.Save(p); err != nil {
		t.Fatal(err)
	}
	// The service rotates A's password and its token, then is renamed.
	service.Connections[0].Password = "a2"
	service.BridgeToken = "tok2"
	if err := service.Save(p); err != nil {
		t.Fatal(err)
	}
	service.BridgeName = "Office"
	if err := service.Save(p); err != nil {
		t.Fatal(err)
	}
	// The setup saves again (another change of its own): the service's stay.
	setup.Connections[1].Server = "s2"
	if err := setup.Save(p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.BridgeToken != "tok2" || got.BridgeName != "Office" || len(got.Connections) != 2 ||
		got.Connections[0].Password != "a2" || !got.Connections[0].TrustServerCertificate || got.Connections[1].Server != "s2" {
		b, _ := json.Marshal(got)
		t.Fatalf("%s", b)
	}
	// The setup removes A: gone, though the service still has it in memory
	// and saves something else.
	setup.Connections = setup.Connections[1:]
	if err := setup.Save(p); err != nil {
		t.Fatal(err)
	}
	service.OrgName = "Delia"
	if err := service.Save(p); err != nil {
		t.Fatal(err)
	}
	got, _ = Load(p)
	if len(got.Connections) != 1 || got.Connections[0].Name != "B" || got.OrgName != "Delia" {
		b, _ := json.Marshal(got)
		t.Fatalf("%s", b)
	}
	// A field cleared is cleared (omitempty: absent from what is written).
	service.BridgeName = ""
	if err := service.Save(p); err != nil {
		t.Fatal(err)
	}
	if got, _ = Load(p); got.BridgeName != "" {
		t.Fatalf("name %q", got.BridgeName)
	}
}

// Saves from many goroutines at once (each its own copy, as two processes
// would be) are serialised by the lock: every change is there.
func TestSavesAtOnceKeepEveryChange(t *testing.T) {
	p := write(t, `{"relay_url":"https://relay.example.com","bridge_token":"tok","connections":[]}`)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		c, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.Connections = append(c.Connections, Connection{Name: string(rune('a' + i)), Type: "mssql", Server: "s", Database: "D", Auth: "windows"})
			errs <- c.Save(p)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := Load(p)
	if err != nil || len(got.Connections) != 8 {
		t.Fatalf("%v %v", got, err)
	}
}

const twoShared = `{"relay_url":"https://relay.example.com","bridge_token":"T1","connections":[
 {"name":"A","type":"mssql","server":"s","database":"a","user":"u","password":"p","created_login":true},
 {"name":"B","type":"mssql","server":"s","database":"b","user":"u","password":"p","created_login":true}]}`

// A database the setup removed stays removed when the service then rotates
// the login it shared (which touches the service's copy of it too); and
// every database removed (null) stays so.
func TestARemovedDatabaseNeverComesBack(t *testing.T) {
	p := write(t, twoShared)
	setup, _ := Load(p)
	service, _ := Load(p)
	setup.Connections = setup.Connections[:1]
	if err := setup.Save(p); err != nil {
		t.Fatal(err)
	}
	service.Connections[0].Password = "p2"
	if _, err := service.ShareRotation(0); err != nil {
		t.Fatal(err)
	}
	if err := service.Save(p); err != nil {
		t.Fatal(err)
	}
	got, _ := Load(p)
	if len(got.Connections) != 1 || got.Connections[0].Name != "A" || got.Connections[0].Password != "p2" {
		t.Fatalf("%+v", got.Connections)
	}
	if len(service.Connections) != 1 {
		t.Fatalf("the service's copy still has %d", len(service.Connections))
	}

	p = write(t, twoShared)
	setup, _ = Load(p)
	service, _ = Load(p)
	setup.Connections = nil
	if err := setup.Save(p); err != nil {
		t.Fatal(err)
	}
	service.BridgeName = "z"
	service.Connections[0].Password = "p9"
	if err := service.Save(p); err != nil {
		t.Fatal(err)
	}
	if got, _ = Load(p); len(got.Connections) != 0 || got.BridgeName != "z" {
		t.Fatalf("%+v", got)
	}
}

// After saving, a copy is what the file now holds: a token another writer
// rotated is the one it uses next (not a stale one Ask Chief refuses).
func TestASavedCopyIsWhatTheFileHolds(t *testing.T) {
	p := write(t, twoShared)
	setup, _ := Load(p)
	service, _ := Load(p)
	service.BridgeToken = "T2"
	if err := service.Save(p); err != nil {
		t.Fatal(err)
	}
	setup.BridgeName = "x"
	if err := setup.Save(p); err != nil {
		t.Fatal(err)
	}
	if setup.BridgeToken != "T2" {
		t.Fatalf("in memory %q", setup.BridgeToken)
	}
	if got, _ := Load(p); got.BridgeToken != "T2" || got.BridgeName != "x" {
		t.Fatalf("%+v", got)
	}
}

// A login's password state merges as one: one writer's rotation whole,
// never half of it beside the other's.
func TestAPasswordRotationMergesWhole(t *testing.T) {
	p := write(t, twoShared)
	a, _ := Load(p)
	b, _ := Load(p)
	a.Connections[0].Password, a.Connections[0].PasswordNext = "pA", ""
	a.Connections[0].PasswordRotatedAt = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if err := a.Save(p); err != nil {
		t.Fatal(err)
	}
	b.Connections[0].PasswordNext = "pB-next"
	if err := b.Save(p); err != nil {
		t.Fatal(err)
	}
	got, _ := Load(p)
	c := got.Connections[0]
	if c.Password != "p" || c.PasswordNext != "pB-next" || !c.PasswordRotatedAt.IsZero() {
		t.Fatalf("mixed: %+v", c)
	}
}

// A connection of a type or sign-in this version doesn't know (a newer
// bridge's, after a rollback) is set aside, not refused: the others load,
// and it stays in the file when this version saves.
func TestAConnectionFromANewerBridgeIsSetAside(t *testing.T) {
	p := write(t, `{"relay_url":"https://relay.example.com","bridge_token":"T","connections":[
	  {"name":"A","type":"mssql","server":"s","database":"a","user":"u"},
	  {"name":"O","type":"oracle","server":"o","database":"ORCL","user":"u"},
	  {"name":"K","type":"mssql","server":"k","database":"k","auth":"kerberos"}]}`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Connections) != 1 || len(c.Skipped) != 2 || !strings.Contains(c.Skipped[0].Why, `"oracle" needs a newer version`) || !strings.Contains(c.Skipped[1].Why, `"kerberos"`) {
		t.Fatalf("%+v %+v", c.Connections, c.Skipped)
	}
	c.BridgeName = "n"
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), `"oracle"`) || !strings.Contains(string(raw), `"kerberos"`) {
		t.Fatalf("set aside lost:\n%s", raw)
	}
	if len(c.Connections) != 1 || len(c.Skipped) != 2 {
		t.Fatalf("after saving: %+v %+v", c.Connections, c.Skipped)
	}
}

// A database may not take the name (or the server and database) of one set
// aside: the bridge, once updated to read both, would refuse the file. A
// file that has it already still loads.
func TestASetAsideNameIsNotTaken(t *testing.T) {
	body := `{"relay_url":"https://relay.example.com","bridge_token":"T","connections":[
	  {"name":"B","type":"postgres","server":"s","database":"b","user":"u"}]}`
	c, err := Load(write(t, body))
	if err != nil {
		t.Fatal(err)
	}
	c.Connections = append(c.Connections, Connection{Name: "B", Type: "mssql", Server: "s2", Database: "b2", User: "u"})
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), `the name "B" is already used by a database this version of the bridge can't read`) {
		t.Fatalf("%v", err)
	}
	c.Connections[0].Name, c.Connections[0].Server, c.Connections[0].Database = "C", "s", "b"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "already set up with a newer version of the bridge") {
		t.Fatalf("%v", err)
	}
	c.Connections[0].Database = "b2"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	clash := strings.Replace(body, `]}`, `,{"name":"B","type":"mssql","server":"s","database":"x","auth":"windows"}]}`, 1)
	if c, err := Load(write(t, clash)); err != nil || len(c.Connections) != 1 {
		t.Fatalf("an existing clash stops the bridge: %v", err)
	}
}

// An Update whose change fails leaves the copy (and the file) as they were.
func TestAFailedUpdateChangesNothing(t *testing.T) {
	p := write(t, twoShared)
	c, _ := Load(p)
	c.BridgeName = "unsaved"
	err := c.Update(p, func(cfg *Config) error {
		cfg.BridgeToken = "half"
		return errors.New("no")
	})
	if err == nil || c.BridgeName != "unsaved" || c.BridgeToken != "T1" {
		t.Fatalf("%v %+v", err, c)
	}
	if got, _ := Load(p); got.BridgeToken != "T1" {
		t.Fatalf("file changed: %q", got.BridgeToken)
	}
}
