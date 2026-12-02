package config

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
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
