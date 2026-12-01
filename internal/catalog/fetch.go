package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Fetch gets the signed catalog for a bridge type from the relay
// (GET /bridges/catalog?type=…, with the bridge's token) and verifies it.
func Fetch(ctx context.Context, client *http.Client, relayURL, token, bridgeType string) (*Catalog, error) {
	u := strings.TrimRight(relayURL, "/") + "/bridges/catalog?type=" + url.QueryEscape(bridgeType)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the relay answered %s for the catalog", resp.Status)
	}
	var env Envelope
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&env); err != nil {
		return nil, fmt.Errorf("catalog: %w", err)
	}
	c, err := Open(env)
	if err != nil {
		return nil, err
	}
	if c.Type != bridgeType {
		return nil, fmt.Errorf("the relay sent a catalog for %q, not %q", c.Type, bridgeType)
	}
	return c, nil
}

// Load gets the relay's catalog, or the built-in one when the relay can't be
// reached (or there is no token yet). Source says which: "relay" or "built-in".
func Load(ctx context.Context, client *http.Client, relayURL, token, bridgeType string) (c *Catalog, source string, err error) {
	var fetchErr error
	if token != "" {
		c, fetchErr = Fetch(ctx, client, relayURL, token, bridgeType)
		if fetchErr == nil {
			return c, "relay", nil
		}
	}
	c, err = Bundled(bridgeType)
	if err != nil {
		if fetchErr != nil {
			return nil, "", fmt.Errorf("%v; and %w", fetchErr, err)
		}
		return nil, "", err
	}
	if fetchErr != nil {
		return c, "built-in (relay: " + fetchErr.Error() + ")", nil
	}
	return c, "built-in", nil
}
