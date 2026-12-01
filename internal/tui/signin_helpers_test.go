package tui

import "testing"

// pickSignin moves the sign-in screen's cursor to opt, whatever the order.
func pickSignin(t *testing.T, m *Model, opt string) {
	t.Helper()
	if m.scr != scrSignin {
		t.Fatalf("not on the sign-in screen: %v\n%s", m.scr, m.View())
	}
	for m.signinOpts[m.signinOpt] != opt {
		before := m.signinOpt
		key := "down"
		if m.optIndex(opt) < m.signinOpt {
			key = "up"
		}
		press(t, m, key)
		if m.signinOpt == before {
			t.Fatalf("can't reach %q:\n%s", opt, m.View())
		}
	}
}

// signinSQL signs in with the dedicated SQL login, as an administrator.
func signinSQL(t *testing.T, m *Model, user, pass string) {
	t.Helper()
	pickSignin(t, m, optCreate)
	press(t, m, "enter", user, "tab", pass, "enter")
}

// signinWindows chooses Windows sign-in and goes on.
func signinWindows(t *testing.T, m *Model) {
	t.Helper()
	pickSignin(t, m, optWindows)
	press(t, m, "enter", "enter")
}
