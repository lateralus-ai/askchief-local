package update

import (
	"strconv"
	"strings"
)

// Newer reports whether version a is newer than version b (both vX.Y.Z, a
// pre-release such as v1.2.3-rc.1 older than v1.2.3). A version that is not
// one ("dev", "") is never newer, nor older: Newer is then false.
func Newer(a, b string) bool {
	pa, ok1 := parse(a)
	pb, ok2 := parse(b)
	if !ok1 || !ok2 {
		return false
	}
	for i := range 3 {
		if pa.n[i] != pb.n[i] {
			return pa.n[i] > pb.n[i]
		}
	}
	switch {
	case pa.pre == pb.pre:
		return false
	case pa.pre == "":
		return true // the release is newer than its pre-releases
	case pb.pre == "":
		return false
	}
	return pa.pre > pb.pre
}

type parsed struct {
	n   [3]int
	pre string
}

func parse(v string) (parsed, bool) {
	var p parsed
	if !validVersion(v) {
		return p, false
	}
	core, pre, _ := strings.Cut(strings.TrimPrefix(v, "v"), "-")
	p.pre = pre
	for i, s := range strings.Split(core, ".") {
		n, err := strconv.Atoi(s)
		if err != nil {
			return p, false
		}
		p.n[i] = n
	}
	return p, true
}

// Offered is the version the relay last asked this bridge to run, while the
// bridge has not got there yet ("" when there is none): an offer recorded,
// waiting for its window, downloading or failed. A version rolled back from
// is not one: it was refused.
func Offered(s State) string {
	switch s.State {
	case StateAvailable, StateWaitingWindow, StateDownloading, StateStaged, StateFailed:
		return s.Version
	}
	return ""
}
