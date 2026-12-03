// Package sqladdr reads a SQL Server's address the ways people write it:
// "host", `host\instance`, "host,port" (SQL Server's own form, as SSMS
// takes it), "host:port", "[::1]:port", with or without a "tcp:" prefix.
// `host\MSSQLSERVER` is the default instance, so the same as "host"; "." and
// "(local)" are localhost.
package sqladdr

import (
	"strconv"
	"strings"
)

// DefaultInstance is the default instance's name; it is reached by the
// host alone.
const DefaultInstance = "MSSQLSERVER"

// Address is a SQL Server's host, named instance (empty for the default
// one) and port (0: the instance's own, 1433 for the default instance).
type Address struct {
	Host     string
	Instance string
	Port     int
}

// Parse reads s; what it can't read as a port stays part of the host.
func Parse(s string) Address {
	s = strings.TrimSpace(s)
	if len(s) >= 4 && strings.EqualFold(s[:4], "tcp:") {
		s = strings.TrimSpace(s[4:])
	}
	var a Address
	if i := strings.LastIndex(s, ","); i > 0 {
		if p, ok := port(s[i+1:]); ok {
			a.Port, s = p, strings.TrimSpace(s[:i])
		}
	}
	host, instance, _ := strings.Cut(s, `\`)
	host, instance = strings.TrimSpace(host), strings.TrimSpace(instance)
	if a.Port == 0 {
		host, a.Port = hostPort(host)
	}
	if strings.EqualFold(instance, DefaultInstance) {
		instance = ""
	}
	if host == "." || strings.EqualFold(host, "(local)") {
		host = "localhost"
	}
	a.Host, a.Instance = host, instance
	return a
}

// hostPort splits "host:port" and "[v6]:port"; a bare IPv6 address (more
// than one colon) has no port.
func hostPort(h string) (string, int) {
	if strings.HasPrefix(h, "[") {
		if end := strings.Index(h, "]"); end > 0 {
			rest := h[end+1:]
			if strings.HasPrefix(rest, ":") {
				if p, ok := port(rest[1:]); ok {
					return h[1:end], p
				}
			}
			if rest == "" {
				return h[1:end], 0
			}
		}
		return h, 0
	}
	if strings.Count(h, ":") == 1 {
		i := strings.IndexByte(h, ':')
		if p, ok := port(h[i+1:]); ok && i > 0 {
			return h[:i], p
		}
	}
	return h, 0
}

func port(s string) (int, bool) {
	p, err := strconv.Atoi(strings.TrimSpace(s))
	return p, err == nil && p > 0 && p < 65536
}

// Server is the address without its port, as the setup keeps it beside the
// port: "host" or `host\instance`.
func (a Address) Server() string {
	if a.Instance != "" {
		return a.Host + `\` + a.Instance
	}
	return a.Host
}

// String is the address in SQL Server's own form: "host", `host\instance`,
// "host,port".
func (a Address) String() string {
	s := a.Server()
	if a.Port != 0 {
		s += "," + strconv.Itoa(a.Port)
	}
	return s
}

// Split reads s into the server and the port the setup keeps apart; a port
// already given separately (port) wins over one written in s.
func Split(s string, port int) (string, int) {
	a := Parse(s)
	if port != 0 {
		a.Port = port
	}
	return a.Server(), a.Port
}

// Local says whether the address is this machine: localhost, a loopback
// address ("." and "(local)" read as localhost), or this machine's own name
// (hostname), short or with its domain.
func (a Address) Local(hostname string) bool {
	h := strings.ToLower(a.Host)
	switch h {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	hn := strings.ToLower(strings.TrimSpace(hostname))
	if i := strings.IndexByte(hn, '.'); i > 0 {
		hn = hn[:i]
	}
	if i := strings.IndexByte(h, '.'); i > 0 && !isIPv4(h) {
		h = h[:i]
	}
	return hn != "" && h == hn
}

func isIPv4(h string) bool {
	return strings.Count(h, ".") == 3 && strings.Trim(h, "0123456789.") == ""
}

// SameServer says whether two servers, each written any way people write
// one and with the port kept apart (0: none given), are the same SQL Server
// instance. This machine's names are one host (hostname: its own name); the
// instance must match (MSSQLSERVER being the default); ports must match when
// both are given. A port given on one side only is that instance's own on
// this machine or for a named instance, and 1433 for another machine's
// default instance.
func SameServer(a string, aPort int, b string, bPort int, hostname string) bool {
	x, y := Parse(a), Parse(b)
	if aPort != 0 {
		x.Port = aPort
	}
	if bPort != 0 {
		y.Port = bPort
	}
	if !strings.EqualFold(x.Instance, y.Instance) {
		return false
	}
	xl, yl := x.Local(hostname), y.Local(hostname)
	if xl != yl || (!xl && !strings.EqualFold(x.Host, y.Host)) {
		return false
	}
	switch {
	case x.Port != 0 && y.Port != 0:
		return x.Port == y.Port
	case x.Port == y.Port, xl, x.Instance != "":
		return true
	default:
		return x.Port+y.Port == 1433
	}
}
