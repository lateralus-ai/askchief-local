package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/lateralus-ai/askchief-local/internal/configure"
)

// bigInspection is a database with many modules, one of them with many
// tables, one table with many columns.
func bigInspection() *configure.Inspection {
	insp := &configure.Inspection{Product: &configure.ProductInfo{ID: "benefit", Name: "Benefit ERP", Found: 7, Of: 7}, FirstTime: true}
	for i := range 30 {
		id := fmt.Sprintf("m%02d", i)
		insp.Modules = append(insp.Modules, configure.Module{ID: id, Name: fmt.Sprintf("Module %02d", i)})
		insp.Rows = append(insp.Rows, configure.Row{Key: "dbo.T" + id, Name: "T" + id, Kind: "table", Module: id, Read: true,
			Columns: []configure.Column{{Name: "ID", Ticked: true}}})
	}
	var cols []configure.Column
	for i := range 60 {
		cols = append(cols, configure.Column{Name: fmt.Sprintf("C%02d", i), Ticked: true})
	}
	for i := range 60 {
		insp.Rows = append(insp.Rows, configure.Row{Key: fmt.Sprintf("dbo.W%02d", i), Name: fmt.Sprintf("W%02d", i), Kind: "table",
			Module: "m00", Read: true, Purpose: "a table", Columns: cols})
	}
	return insp
}

// scrolls moves the cursor through the whole list and back with ↓ and ↑,
// checking at every step that the frame fits, the cursor's row (cursor)
// is in it, and so is everything pinned (the buttons and the rest).
func scrolls(t *testing.T, m *Model, height int, cursor func() string, steps int, pinned ...string) {
	t.Helper()
	check := func(where string) {
		t.Helper()
		v := strings.TrimSuffix(m.View(), "\n")
		lines := strings.Split(v, "\n")
		if len(lines) > height-1 {
			t.Fatalf("%s: %d lines at height %d:\n%s", where, len(lines), height, v)
		}
		plain := ansi.Strip(v)
		c, shown := cursor(), false
		for _, l := range strings.Split(plain, "\n") {
			shown = shown || (strings.Contains(l, "▸") && strings.Contains(l, c))
		}
		if !shown {
			t.Fatalf("%s: the cursor's row (%q) isn't shown:\n%s", where, c, plain)
		}
		for _, p := range pinned {
			if !strings.Contains(plain, p) {
				t.Fatalf("%s: %q is gone:\n%s", where, p, plain)
			}
		}
	}
	check("at the start")
	sawMore := false
	for i := range steps {
		press(t, m, "down")
		check(fmt.Sprintf("after %d ↓", i+1))
		v := m.View()
		sawMore = sawMore || strings.Contains(v, "↑ more") || strings.Contains(v, "↓ more")
	}
	if !sawMore {
		t.Fatalf("never said there is more:\n%s", m.View())
	}
	for i := range steps {
		press(t, m, "up")
		check(fmt.Sprintf("after %d ↑", i+1))
	}
}

func sized(m *Model, h int) { m.Update(tea.WindowSizeMsg{Width: 100, Height: h}) }

func TestLongListsScrollAndKeepTheButtons(t *testing.T) {
	for _, h := range []int{20, 30} {
		t.Run(fmt.Sprintf("modules at %d lines", h), func(t *testing.T) {
			m := onModules(t, bigInspection())
			sized(m, h)
			scrolls(t, m, h, func() string { return m.modules()[m.modCursor].Name }, len(m.modules())-1,
				"What Ask Chief may read", "90 of 90 tables shared · read only", "[ Continue ]", "[ Back ]", "c continue")
			if !strings.Contains(m.View(), "↓ more") {
				t.Fatalf("no ↓ more at the top:\n%s", m.View())
			}
		})
		t.Run(fmt.Sprintf("tables at %d lines", h), func(t *testing.T) {
			m := onModules(t, bigInspection())
			sized(m, h)
			press(t, m, "enter")
			on(t, m, scrTables)
			idx := m.rowsIn(m.curModule)
			scrolls(t, m, h, func() string { return m.rows[idx[m.tabCursor]].Name }, len(idx)-1,
				"Module 00", "[ Done ]", "Enter columns")
		})
		t.Run(fmt.Sprintf("columns at %d lines", h), func(t *testing.T) {
			m := onModules(t, bigInspection())
			sized(m, h)
			press(t, m, "enter", "down", "enter")
			on(t, m, scrColumns)
			r := m.rows[m.curRow]
			scrolls(t, m, h, func() string { return r.Columns[m.colCursor].Name }, len(r.Columns)-1,
				"· columns", "[ Done ]", "Space tick")
		})
		t.Run(fmt.Sprintf("home at %d lines", h), func(t *testing.T) {
			f := &fake{}
			for i := range 40 {
				f.conns = append(f.conns, configure.Summary{Name: fmt.Sprintf("DB%02d", i), Server: "S", Database: fmt.Sprintf("DB%02d", i), Objects: 3})
			}
			m := newApp(f, Options{Enrolled: true, BridgeName: "Office server"})
			sized(m, h)
			on(t, m, scrHome)
			scrolls(t, m, h, func() string {
				if m.homeCursor < len(f.conns) {
					return f.conns[m.homeCursor].Database
				}
				return "+ Add a database"
			}, len(f.conns), "Bridge", "Databases this bridge reads", "[ Remove the bridge ]", "[ Quit ]", "q quit")
		})
		t.Run(fmt.Sprintf("found at %d lines", h), func(t *testing.T) {
			var dbs []configure.DatabaseChoice
			for i := range 40 {
				dbs = append(dbs, configure.DatabaseChoice{Name: fmt.Sprintf("BDEMO%02d", i), Product: "Benefit ERP"})
			}
			f := fastFake(dbs...)
			f.windowsLists = true
			m := newApp(f, Options{Enrolled: true, BridgeName: "Office server", Windows: true})
			sized(m, h)
			press(t, m, "enter")
			on(t, m, scrFound)
			rem := m.remaining()
			scrolls(t, m, h, func() string {
				if m.foundCursor < len(rem) {
					return rem[m.foundCursor].Database
				}
				return "Something else…"
			}, len(rem), "Found on this machine", "[ Set up ]", "[ Back ]", "Esc back")
		})
	}
}

// The review's SQL view scrolls with PgUp/PgDn and keeps the review's own
// lines below it, the buttons and the keys.
func TestTheSQLViewKeepsTheButtons(t *testing.T) {
	var stmts []string
	for i := range 120 {
		stmts = append(stmts, fmt.Sprintf("GRANT SELECT ON OBJECT::[dbo].[T%03d] TO [askchief];", i))
	}
	for _, h := range []int{20, 30} {
		f := &fake{inspection: benefit(), changes: &configure.Changes{Server: "S", Database: "BTAVIA", CreateLogin: true, Tables: 120, Statements: stmts}}
		m := newApp(f, Options{Enrolled: true, BridgeName: "Office server"})
		m.scr, m.insp = scrDetected, f.inspection
		m.rows = append([]configure.Row(nil), f.inspection.Rows...)
		sized(m, h)
		press(t, m, "enter", "c", "v")
		on(t, m, scrReview)
		for range 5 {
			v := strings.TrimSuffix(m.View(), "\n")
			if n := len(strings.Split(v, "\n")); n > h-1 {
				t.Fatalf("%d lines at height %d:\n%s", n, h, v)
			}
			for _, p := range []string{"[ Apply ]", "[ Back ]", "v view the SQL", "GRANT SELECT"} {
				if !strings.Contains(ansi.Strip(v), p) {
					t.Fatalf("height %d: %q is gone:\n%s", h, p, v)
				}
			}
			run(m, tea.KeyMsg{Type: tea.KeyPgDown})
		}
	}
}
