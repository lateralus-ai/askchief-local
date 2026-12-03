package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func (m *Model) viewFindLogin() string {
	var b strings.Builder
	b.WriteString(" " + sTitle.Render("Look for databases on this machine") + "\n\n")
	b.WriteString(indent(wrap("Sign in as a SQL Server administrator to find the systems Ask Chief knows (Benefit ERP, DANAOS, …). The same login sets them up next; its password is never saved.", m.textWidth()-4), 2) + "\n\n")
	b.WriteString(field("Server", m.server.View(), m.findFocus == 0) + "\n")
	b.WriteString(field("Admin login", m.adminUser.View(), m.findFocus == 1) + "\n")
	b.WriteString(field("Password", m.adminPass.View(), m.findFocus == 2))
	return b.String()
}

func (m *Model) viewFound() string {
	rem := m.remaining()
	var b strings.Builder
	b.WriteString(" " + sTitle.Render("Found on this machine") + "\n\n")
	prodW := 0
	for _, f := range rem {
		prodW = max(prodW, lipgloss.Width(f.Product))
	}
	several := m.knownCount() > 1
	for i, f := range rem {
		line := fmt.Sprintf("%-*s  %s on %s", prodW, f.Product, f.Database, f.Server)
		if f.Unread {
			line = fmt.Sprintf("%s on %s: check what it is", f.Database, f.Server)
			if several {
				line = "    " + line
			}
			b.WriteString(m.item(i == m.foundCursor, line) + "\n")
			continue
		}
		if several {
			box := "[ ]"
			if m.foundTicked[i] {
				box = "[x]"
			}
			line = box + " " + line
		}
		b.WriteString(m.item(i == m.foundCursor, line) + "\n")
	}
	b.WriteString(m.item(m.foundCursor == len(rem), "Something else…"))
	if several {
		count := map[string]int{}
		for _, f := range rem {
			if !f.Unread {
				count[f.Product]++
			}
		}
		for p, n := range count {
			if n > 1 {
				b.WriteString("\n\n  " + sDim.Render(wrap(fmt.Sprintf("%d databases look like %s: tick the one(s) to set up.", n, p), m.textWidth()-4)))
			}
		}
	}
	return b.String()
}

func (m *Model) viewBatchReview() string {
	var b strings.Builder
	b.WriteString(m.step(m.reviewStep(), "Review") + "\n")
	var stmts []string
	for _, j := range m.batch {
		c := j.changes
		b.WriteString("\n  " + sTitle.Render(fmt.Sprintf("%s · %s on %s", j.product, j.draft.Database, j.draft.Server)) + "\n")
		if c.None() {
			b.WriteString("    Nothing to change: the login already has exactly this access.\n")
			continue
		}
		for _, l := range changeLines(c) {
			b.WriteString("    • " + l + "\n")
		}
		what := "read " + countOf(c.Tables, "table")
		if c.Partial > 0 {
			what += fmt.Sprintf(" (%d of them limited to some columns)", c.Partial)
		}
		b.WriteString("    " + sDim.Render("Ask Chief will be able to "+what+" here.") + "\n")
		stmts = append(stmts, "-- "+j.draft.Database)
		stmts = append(stmts, c.Statements...)
	}
	b.WriteString("\n  " + sDim.Render("Nothing else is changed: no tables, data, roles or other logins. Each database gets only its own grants.") + "\n")
	if m.showSQL {
		b.WriteString("\n" + m.sqlView(stmts) + "\n")
	} else {
		b.WriteString("\n  " + sDim.Render(fmt.Sprintf("v view the exact SQL (%d lines)   s save it to a file", len(stmts))) + "\n")
	}
	if m.savedPath != "" {
		b.WriteString("  " + sOK.Render("Saved: "+m.savedPath) + "\n")
	}
	b.WriteString(m.confirmBox(""))
	return strings.TrimRight(b.String(), "\n")
}

func (m *Model) viewBatchApplied() string {
	var b strings.Builder
	b.WriteString(" " + sTitle.Render("Applied") + "\n")
	for _, j := range m.batch {
		b.WriteString("\n  " + sTitle.Render(j.product+" · "+j.draft.Database) + "\n")
		r := j.result
		switch {
		case j.err != "":
			b.WriteString("   " + sErr.Render(wrap("✗ "+j.err, m.textWidth()-6)) + "\n")
			continue
		case m.jobDefers(j):
			b.WriteString("   " + sOK.Render("✓ saved; its Windows sign-in is set up right after installing") + "\n")
			continue
		}
		if r.Created {
			b.WriteString("   " + sOK.Render("✓ login \""+j.draft.Login+"\" created") + "\n")
		}
		if j.changes != nil && j.changes.CreateUser {
			b.WriteString("   " + sOK.Render("✓ user \""+j.draft.Login+"\" created in "+j.draft.Database) + "\n")
		}
		b.WriteString("   " + sOK.Render(fmt.Sprintf("✓ %d permission change%s applied", permissionChanges(r.Statements), plural(permissionChanges(r.Statements)))) + "\n")
		if c := r.Check; c != nil {
			switch {
			case c.Error != "":
				b.WriteString("   " + sErr.Render("✗ the check failed: "+c.Error) + "\n")
			case len(c.Missing) == 0 && !c.Sysadmin && len(c.Roles) == 0 && len(c.DatabaseWide) == 0:
				b.WriteString("   " + sOK.Render("✓ checked: reads exactly what was chosen, no admin rights or roles") + "\n")
			default:
				b.WriteString("   " + sWarn.Render("⚠ the check found differences: run askchief-bridge configure to review them") + "\n")
			}
		}
	}
	b.WriteString(m.restartLine())
	b.WriteString("\n   " + sDim.Render("To undo all of this later:  askchief-bridge uninstall --database"))
	return b.String()
}

func (m *Model) viewBatchDone() string {
	name := m.bridgeName
	if name == "" {
		name = "This bridge"
	}
	var lines []string
	for _, j := range m.batch {
		if j.err != "" {
			lines = append(lines, sErr.Render(wrap("✗ "+j.draft.Database+" wasn't set up: "+j.err, 70)))
			continue
		}
		lines = append(lines, sOK.Render(fmt.Sprintf("✓ Ask Chief sees: %s → %s (%s, %s)", name, j.draft.Database, j.product, countOf(tablesIn(j.rows), "table"))))
		switch {
		case j.loginErr != "":
			lines = append(lines, sErr.Render(wrap("  ✗ its Windows sign-in wasn't set up: "+j.loginErr, 70)))
		case j.loginRes != nil:
			lines = append(lines, sOK.Render("  ✓ its Windows sign-in is set up"))
		}
	}
	finish := m.finish
	switch {
	case m.installed:
		finish = "The bridge is installed as a " + m.service + ", running, and starts with the server."
	case m.runHere:
		finish = "The bridge runs in this window once you press Enter; it stops when you close it. Install it later with askchief-bridge install."
	case finish == "":
		finish = "Saved."
	}
	lines = append(lines, sOK.Render(wrap("✓ "+finish, 70)))
	if !m.laterRun {
		lines = append(lines, "", wrap("Last step, in Ask Chief: Connectors → Organization → each system → Connect, and pick its database on \""+name+"\".", 70))
	}
	lines = append(lines, "", sDim.Render("To change what's shared later, run:  askchief-bridge configure"))
	return " " + sTitle.Render("All set") + "\n" + sBox.Render(strings.Join(lines, "\n"))
}
