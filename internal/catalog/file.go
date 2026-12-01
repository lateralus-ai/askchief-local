package catalog

import (
	"encoding/json"
	"fmt"
	"os"
)

// ReadSigned reads a signed catalog file (the envelope the relay serves) and
// verifies it.
func ReadSigned(path string) (*Catalog, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var env Envelope
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return Open(env)
}
