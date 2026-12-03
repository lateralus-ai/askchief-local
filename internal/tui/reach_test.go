package tui

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
)

func TestTheReachCheckReadsTheServer(t *testing.T) {
	var dialed []string
	ok := func(_ context.Context, _, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		c, s := net.Pipe()
		s.Close()
		return c, nil
	}
	for _, c := range []struct {
		server string
		port   int
		want   string
	}{
		{"localhost,60002", 0, "localhost:60002"},
		{"localhost:60002", 0, "localhost:60002"},
		{`SQL-01\MSSQLSERVER`, 0, "SQL-01:1433"},
		{"db", 1500, "db:1500"},
		{"[::1]:60002", 0, "[::1]:60002"},
		// Forms typed to get past an older setup's port bugs: v0.6.5 saved
		// the first; each must keep reading as localhost, port 60002.
		{`localhost:60002\MSSQLSERVER`, 0, "localhost:60002"},
		{`localhost\MSSQLSERVER,60002`, 0, "localhost:60002"},
	} {
		dialed = nil
		if err := reachable(context.Background(), ok, c.server, c.port, "x", false); err != nil {
			t.Fatal(err)
		}
		if len(dialed) != 1 || dialed[0] != c.want {
			t.Errorf("%q: dialed %v, want %s", c.server, dialed, c.want)
		}
	}
	dialed = nil
	if err := reachable(context.Background(), ok, `localhost\SQLEXPRESS`, 0, "x", false); err != nil || dialed != nil {
		t.Fatalf("a named instance is checked by signing in: %v %v", err, dialed)
	}
}

// A server on this machine that takes no TCP connections is still worth
// signing in to when shared memory can reach it; with a port, or another
// server, or no shared memory, it isn't.
func TestTheReachCheckLeavesALocalServerToSharedMemory(t *testing.T) {
	refused := func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("connectex: No connection could be made because the target machine actively refused it.")
	}
	for _, server := range []string{"localhost", "SQL-01", `sql-01\MSSQLSERVER`, "."} {
		if err := reachable(context.Background(), refused, server, 0, "sql-01", true); err != nil {
			t.Errorf("%q: %v", server, err)
		}
	}
	for _, c := range []struct {
		server string
		shm    bool
	}{{"localhost,60002", true}, {"DB-01", true}, {"localhost", false}} {
		err := reachable(context.Background(), refused, c.server, 0, "sql-01", c.shm)
		if err == nil || !strings.Contains(err.Error(), "no answer from") {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
