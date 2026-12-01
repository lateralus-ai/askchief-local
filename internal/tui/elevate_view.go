package tui

import (
	"fmt"
	"strings"
)

func (m *Model) adminWords() (title, how string) {
	if m.windows {
		return "Continue as administrator", "Windows will ask for permission"
	}
	return "Continue as root (sudo)", "it asks for your password"
}

func (m *Model) viewElevate() string {
	var b strings.Builder
	b.WriteString(" " + sTitle.Render("Administrator rights needed") + "\n\n")
	why := m.elevateWhy
	if m.windows {
		why += " Windows only uses your administrator rights in a window started as administrator."
	}
	b.WriteString(indent(wrap(why, m.textWidth()-4), 2) + "\n\n")
	title, how := m.adminWords()
	b.WriteString(m.item(m.elevateCursor == 0, fmt.Sprintf("%-32s %s", title, sDim.Render(how+" (recommended)"))) + "\n")
	b.WriteString(m.item(m.elevateCursor == 1, fmt.Sprintf("%-32s %s", "Go back", sDim.Render("choose another way to sign in"))))
	return b.String()
}

func (m *Model) viewCheck() string {
	f := m.checkDB
	var b strings.Builder
	b.WriteString(" " + sTitle.Render("Check what's in "+f.Database) + "\n\n")
	why := f.Database + " on " + f.Server + " can be seen, but not read inside, so what it is isn't known yet."
	if m.windows {
		why = "Your Windows account can see " + f.Database + " on " + f.Server + " but can't read inside it from this window, so what it is isn't known yet."
	}
	b.WriteString(indent(wrap(why, m.textWidth()-4), 2) + "\n\n")
	title, how := m.adminWords()
	for i, o := range m.checkOpts() {
		on := i == m.checkOpt
		switch o {
		case "admin":
			b.WriteString(m.item(on, fmt.Sprintf("%-32s %s", "Sign in with a SQL Server login", sDim.Render("an administrator; used for this setup, never saved"))) + "\n")
			if on && m.checkFocus > 0 {
				b.WriteString(field("  Admin login", m.adminUser.View(), m.checkFocus == 1) + "\n")
				b.WriteString(field("  Password", m.adminPass.View(), m.checkFocus == 2) + "\n")
			}
		case "elevate":
			b.WriteString(m.item(on, fmt.Sprintf("%-32s %s", title, sDim.Render(how+" (recommended)"))) + "\n")
		case "back":
			b.WriteString(m.item(on, "Back"))
		}
	}
	return b.String()
}

func (m *Model) viewContinued() string {
	if m.windows {
		return "  " + sOK.Render("✓ Continued in the administrator window.") + "\n  " + sDim.Render("This window can be closed.")
	}
	return "  " + sOK.Render("✓ Continued as root.")
}
