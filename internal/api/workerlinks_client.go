package api

import (
	"context"
	"net/http"
	"net/url"

	"github.com/DesiPwr/agenticforeman/internal/link"
)

// WorkerLinks lists every worker machine's link and the conductor's own.
func (c *Client) WorkerLinks(ctx context.Context) (WorkerLinkList, error) {
	var l WorkerLinkList
	err := c.do(ctx, http.MethodGet, "/workers/links", nil, nil, &l)
	return l, err
}

// WorkerLink is the link of the machine named name.
func (c *Client) WorkerLink(ctx context.Context, name string) (link.Link, error) {
	var l link.Link
	err := c.do(ctx, http.MethodGet, "/workers/"+url.PathEscape(name)+"/link", nil, nil, &l)
	return l, err
}
