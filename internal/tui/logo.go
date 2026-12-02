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

// bigLogo is the mark drawn from the logo itself (half blocks, in every
// Windows console font): the bar, then the A with its up-chevron.
var bigLogo = []string{
	" ████████████████",
	"",
	"       ▄▄▄▄",
	"      ▄████▄",
	"     ▄██▀▀██▄",
	"     ██▀  ▀██",
	"    ███    ███",
	"   ▄██  ▄▄  ██▄",
	"  ▄██▀▄████▄▀██▄",
	"  █████▀  ▀█████",
	" ████▀      ▀████",
	"▄██▀          ▀██▄",
}

// logoMinHeight is the shortest terminal that shows the mark (below it the
// lines go to the screen itself, its buttons stay visible), bigLogoHeight
// the shortest that shows the big one.
const (
	logoMinHeight = 20
	bigLogoHeight = 30
)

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
	art, top := logo, 1
	if m.height == 0 || m.height >= bigLogoHeight {
		// The big one, the names beside its middle.
		art = bigLogo
		top = (len(bigLogo) - (len(title) - 1)) / 2
	}
	width := 0
	for _, l := range art {
		width = max(width, len([]rune(l)))
	}
	var b strings.Builder
	for i, l := range art {
		line := "  " + sTitle.Render(l+strings.Repeat(" ", width-len([]rune(l))))
		if k := i - top + 1; k >= 1 && k < len(title) {
			line += "   " + title[k]
		}
		b.WriteString(strings.TrimRight(line, " ") + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
