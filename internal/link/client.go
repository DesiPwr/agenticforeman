package link

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
)

// Client is a worker's link to its conductor: its reports over the route
// in use.
type Client struct {
	d    *Dialer
	http *http.Client
}

// NewClient is a client over d.
func NewClient(d *Dialer) *Client {
	return &Client{d: d, http: d.HTTPClient()}
}

// Dialer is the client's way to the conductor.
func (c *Client) Dialer() *Dialer { return c.d }

// Report tells the conductor rep, with the route in use and why when rep
// names none, and takes in the conductor's addresses from its answer.
func (c *Client) Report(ctx context.Context, rep Report) (Answer, error) {
	if c.d.Current().Route.Addr == "" {
		if _, err := c.d.Pick(ctx); err != nil {
			return Answer{}, err
		}
	}
	if rep.Route == "" {
		cur := c.d.Current()
		rep.Route, rep.Why = cur.Route.Addr, cur.Why
	}
	body, err := json.Marshal(rep)
	if err != nil {
		return Answer{}, fmt.Errorf("encode the link report: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://conductor"+ReportPath, bytes.NewReader(body))
	if err != nil {
		return Answer{}, fmt.Errorf("report to the conductor: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// The conductor keeps the latest addresses and route, so a report sent
	// twice is one.
	req.Header.Set(ResendKey, rand.Text())
	res, err := c.http.Do(req)
	if err != nil {
		return Answer{}, fmt.Errorf("report to the conductor: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return Answer{}, fmt.Errorf("the conductor refused the report: %s: %s", res.Status, strings.TrimSpace(string(msg)))
	}
	var ans Answer
	if err := strictJSON(res.Body, &ans); err != nil {
		return Answer{}, fmt.Errorf("read the conductor's answer: %w", err)
	}
	if len(ans.Addresses) > 0 {
		c.d.SetAddresses(merge(ans.Addresses, c.d.Addresses()))
	}
	return ans, nil
}

// merge is first then every address of more not in it.
func merge(first, more []string) []string {
	out := append([]string(nil), first...)
	for _, a := range more {
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}
