package tui

import "strings"

// logo is the Ask Chief mark in plain characters (any console's font draws
// them): the bar above, then the A whose crossbar is a chevron pointing up.
var logo = []string{
	` ________ `,
	`    /\    `,
	`   /  \   `,
	`  / /\ \  `,
	` / /  \ \ `,
	`/_/    \_\`,
}

// logoMinHeight is the shortest terminal that shows the mark: below it the
// lines go to the screen itself (its buttons stay visible).
const logoMinHeight = 20

// showLogo: on Home and the setup code's welcome, when there is room.
func (m *Model) showLogo() bool {
	return (m.scr == scrHome || m.scr == scrCode) && (m.height == 0 || m.height >= logoMinHeight)
}

// logoHeader is the mark with the title beside it: the program's name, then
// the bridge's and its organization's (or what this screen is).
func (m *Model) logoHeader() string {
	title := []string{"", sHeader.Render("Ask Chief bridge")}
	switch {
	case m.scr == scrCode:
		title = append(title, sDim.Render("setup"))
	case m.bridgeName != "":
		title = append(title, sDim.Render(m.bridgeName))
		if m.orgName != "" {
			title = append(title, sDim.Render(m.orgName))
		}
	}
	var b strings.Builder
	for i, l := range logo {
		line := "  " + sTitle.Render(l)
		if i < len(title) && title[i] != "" {
			line += "   " + title[i]
		}
		b.WriteString(strings.TrimRight(line, " ") + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
