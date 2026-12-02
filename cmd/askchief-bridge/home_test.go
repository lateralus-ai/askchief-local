package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lateralus-ai/askchief-local/internal/install"
	"github.com/lateralus-ai/askchief-local/internal/tui"
)

// platform is a system with (or without) the bridge's service, seen from
// an ordinary window: only what Home reads is answered.
type platform struct {
	install.Platform
	installed, running, elevated bool
	dir                          string
}

func (p *platform) Installed() bool    { return p.installed }
func (p *platform) Running() bool      { return p.running }
func (p *platform) Elevated() bool     { return p.elevated }
func (p *platform) ConfigPath() string { return filepath.Join(p.dir, "config.json") }

type elevated struct {
	started, waited [][]string
	decline         bool
}

func (e *elevated) el() elevation {
	return elevation{
		start: func(args ...string) error {
			if e.decline {
				return install.ErrDeclined
			}
			e.started = append(e.started, args)
			return nil
		},
		wait: func(args ...string) (int, error) {
			if e.decline {
				return 0, install.ErrDeclined
			}
			e.waited = append(e.waited, args)
			return 0, nil
		},
		ownWindow: true,
	}
}

// The service installed, an ordinary window: Home for the installed
// bridge, never the setup code.
func TestAnInstalledServiceOpensOnItsHome(t *testing.T) {
	p := &platform{installed: true, running: true, dir: t.TempDir()}
	h := serviceHome(p, (&elevated{}).el())
	if h == nil {
		t.Fatal("no Home for the installed service")
	}
	v := h.View()
	for _, want := range []string{"installed as a service", "✓ running", "the details need an administrator",
		"[ Change what Ask Chief may read ]", "[ Restart the service ]", "[ Uninstall ]", "[ Exit ]"} {
		if !strings.Contains(v, want) {
			t.Fatalf("Home lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(strings.ToLower(v), "setup code") {
		t.Fatalf("asks for a setup code:\n%s", v)
	}
	if serviceHome(&platform{dir: t.TempDir()}, (&elevated{}).el()) != nil {
		t.Fatal("a Home without a service: the setup must run")
	}
}

func TestHomeChangesAsAdministrator(t *testing.T) {
	p := &platform{installed: true, running: true, dir: t.TempDir()}
	e := &elevated{}
	h := serviceHome(p, e.el())
	if done, err := h.ops.Change(); err != nil || !done {
		t.Fatalf("done %v err %v", done, err)
	}
	if len(e.started) != 1 || strings.Join(e.started[0], " ") != "configure -config "+p.ConfigPath() {
		t.Fatalf("started %v", e.started)
	}
	if err := h.ops.Restart(); err != nil || len(e.waited) != 1 || e.waited[0][0] != "restart" {
		t.Fatalf("restart %v %v", err, e.waited)
	}
	e.decline = true
	if _, err := h.ops.Change(); !errors.Is(err, tui.ErrDeclined) {
		t.Fatalf("declined: %v", err)
	}
	// Already an administrator: the setup runs here once Home ends.
	p.elevated = true
	h = serviceHome(p, e.el())
	if done, err := h.ops.Change(); err != nil || !done || !h.Configure {
		t.Fatalf("done %v err %v configure %v", done, err, h.Configure)
	}
}
