// Package sqllocal finds SQL Server instances on this machine, so the setup
// can suggest the server instead of asking for it: on Windows from the
// registry's installed instances and the SQL Server services; on Linux by
// whether something answers on localhost's port 1433.
package sqllocal

import (
	"context"
	"sort"
	"strings"
)

// Source is where instances are looked up; each platform has its own, and
// tests give a fake.
type Source interface {
	// Instances are the installed instance names (MSSQLSERVER for the
	// default instance).
	Instances() ([]string, error)
	// Services are the names of the running SQL Server engine services
	// (MSSQLSERVER, MSSQL$NAME).
	Services() ([]string, error)
	// Listening says whether a server answers on localhost:1433.
	Listening(ctx context.Context) bool
}

// Find returns the servers to suggest, the default instance first, then
// named instances by name: "localhost" or `localhost\NAME`.
func Find(ctx context.Context, s Source) []string {
	names := map[string]bool{}
	if in, err := s.Instances(); err == nil {
		for _, n := range in {
			names[strings.ToUpper(strings.TrimSpace(n))] = true
		}
	}
	if sv, err := s.Services(); err == nil {
		for _, n := range sv {
			n = strings.ToUpper(strings.TrimSpace(n))
			switch {
			case n == "MSSQLSERVER":
				names[n] = true
			case strings.HasPrefix(n, "MSSQL$"):
				names[strings.TrimPrefix(n, "MSSQL$")] = true
			}
		}
	}
	delete(names, "")
	if len(names) == 0 && s.Listening(ctx) {
		names["MSSQLSERVER"] = true
	}
	var named []string
	for n := range names {
		if n != "MSSQLSERVER" {
			named = append(named, n)
		}
	}
	sort.Strings(named)
	var out []string
	if names["MSSQLSERVER"] {
		out = append(out, "localhost")
	}
	for _, n := range named {
		out = append(out, `localhost\`+n)
	}
	return out
}

// Here finds the servers on this machine.
func Here(ctx context.Context) []string { return Find(ctx, platform{}) }

// IsLocal says whether a server name points at this machine: localhost,
// a loopback address, "." or "(local)", or this machine's own name
// (hostname), with or without an instance or port.
func IsLocal(server, hostname string) bool {
	h := strings.TrimSpace(server)
	if i := strings.IndexAny(h, `\,`); i >= 0 {
		h = h[:i]
	}
	h = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "tcp:")))
	switch h {
	case "localhost", "127.0.0.1", "::1", "[::1]", ".", "(local)":
		return true
	}
	hn := strings.ToLower(strings.TrimSpace(hostname))
	if i := strings.IndexByte(hn, '.'); i > 0 {
		hn = hn[:i]
	}
	if i := strings.IndexByte(h, '.'); i > 0 && h != "127.0.0.1" {
		h = h[:i]
	}
	return hn != "" && h == hn
}
