// Package catalogtest is a generic example catalog for tests. It is not
// part of the bridge: only tests import it, so the binary carries no
// catalog of its own (a bridge gets its catalog from Ask Chief, signed).
package catalogtest

import (
	_ "embed"

	"github.com/lateralus-ai/askchief-local/internal/catalog"
)

//go:embed example.json
var example []byte

// Example is a generic example catalog ("Example ERP") for an mssql bridge.
func Example() *catalog.Catalog {
	c, err := catalog.Parse(example)
	if err != nil {
		panic(err)
	}
	return c
}
