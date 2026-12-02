package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// ErrRevoked means the relay refused the bridge's token for the catalog
// (401 or 403): the bridge was revoked in Ask Chief, or set up again with a
// new code elsewhere, so this copy's token no longer works.
var ErrRevoked = errors.New("Ask Chief no longer accepts this bridge: it was revoked, or set up again with a new code")

// ErrUnreachable means the relay couldn't be reached at all (no network,
// DNS, TLS, a proxy, a timeout): it never answered.
var ErrUnreachable = errors.New("can't reach Ask Chief")

// Fetch gets the signed catalog for a bridge type from the relay
// (GET /bridges/catalog?type=…, with the bridge's token) and verifies it.
// Its errors say what happened in plain words: ErrRevoked for a token the
// relay refuses, ErrUnreachable when it never answered.
func Fetch(ctx context.Context, client *http.Client, relayURL, token, bridgeType string) (*Catalog, error) {
	return fetch(ctx, client, relayURL, token, bridgeType, TrustedKeys)
}

func fetch(ctx context.Context, client *http.Client, relayURL, token, bridgeType, trusted string) (*Catalog, error) {
	u := strings.TrimRight(relayURL, "/") + "/bridges/catalog?type=" + url.QueryEscape(bridgeType)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("%w (the relay answered %d)", ErrRevoked, resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound:
		return nil, fmt.Errorf("Ask Chief has no list of known systems for %s bridges (the relay answered 404)", bridgeType)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("Ask Chief couldn't send its list of known systems just now (the relay answered %s): try again in a minute", resp.Status)
	}
	var env Envelope
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&env); err != nil {
		return nil, fmt.Errorf("Ask Chief's list of known systems couldn't be read: %w", err)
	}
	c, err := open(env, trusted)
	if err != nil {
		return nil, fmt.Errorf("Ask Chief's list of known systems was refused: %w", err)
	}
	if c.Type != bridgeType {
		return nil, fmt.Errorf("the relay sent a catalog for %q, not %q", c.Type, bridgeType)
	}
	return c, nil
}

// Load gets the relay's catalog. Source says where it came from: "relay";
// "built-in" (the generic example built into the binary) only before the
// bridge has a token, when there is nothing to ask the relay with.
//
// An enrolled bridge never uses the built-in example: whatever goes wrong is
// an error, said as such — the relay out of reach (ErrUnreachable: the
// setup says so and offers to try again), a refused token (ErrRevoked: the
// bridge was revoked), a catalog that doesn't verify or read, a relay
// error. The example in its place would only hide why nothing is
// recognised.
func Load(ctx context.Context, client *http.Client, relayURL, token, bridgeType string) (c *Catalog, source string, err error) {
	return load(ctx, client, relayURL, token, bridgeType, TrustedKeys)
}

func load(ctx context.Context, client *http.Client, relayURL, token, bridgeType, trusted string) (c *Catalog, source string, err error) {
	if token == "" {
		c, err = Bundled(bridgeType)
		if err != nil {
			return nil, "", err
		}
		return c, "built-in", nil
	}
	c, err = fetch(ctx, client, relayURL, token, bridgeType, trusted)
	if err != nil {
		return nil, "", err
	}
	return c, "relay", nil
}
