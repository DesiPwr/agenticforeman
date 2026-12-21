//go:build epic

package epicflow

import "strings"

// The epic is the shape that once stalled a real run: twelve
// tickets over two repos with different base branches, two loops of
// contract waits, tracker blockers, a conflict set and an additive overlap.
//
//   - Orders API (api) and Order events (web) each use the other's
//     contract: the first loop of contract waits.
//   - Invoice page (web) uses the Invoice API's contract, while the
//     Invoice API is blocked in the tracker by the Invoice page: the second
//     loop, a contract wait against a tracker blocker.
//   - Orders schema and Order archive both change api.db, a schema each
//     relies on (a design): a conflict set.
//   - Health and Metrics endpoints both only add to api.handlers: an
//     additive overlap.
//   - Order export is blocked in the tracker by Orders schema, and Order
//     search by Order list page: plain tracker blockers.
//   - Order list page waits for the Orders API's contract.

const (
	epicKey  = "SHOP-1"
	apiRepo  = "acme/api"
	webRepo  = "acme/web"
	apiBase  = "main"
	webBase  = "develop"
	question = "Do order lists page by cursor or by offset?"
)

// epicTicket is one ticket the drafting skill writes and the architect
// classifies. Surface names are as the classify question offers them:
// a surface of the ticket's own repo by name, another repo's as
// owner/name:surface.
type epicTicket struct {
	id        string
	title     string
	repo      string
	kind      string
	req       string // the requirement whose clauses it carries
	produces  []string
	consumes  []string
	dependsOn []string // draft ids that block it in the tracker
}

var epicTickets = []epicTicket{
	{id: "D1", title: "Orders API", repo: apiRepo, kind: "foundation", req: "1",
		produces: []string{"api.orders"}, consumes: []string{webRepo + ":web.events"}},
	{id: "D2", title: "Order events", repo: webRepo, kind: "foundation", req: "2",
		produces: []string{"web.events"}, consumes: []string{apiRepo + ":api.orders"}},
	{id: "D3", title: "Orders schema", repo: apiRepo, kind: "foundation", req: "3", produces: []string{"api.db"}},
	{id: "D4", title: "Order archive table", repo: apiRepo, kind: "foundation", req: "3", produces: []string{"api.db"}},
	{id: "D5", title: "Health endpoint", repo: apiRepo, kind: "consumer", req: "4", produces: []string{"api.handlers"}},
	{id: "D6", title: "Metrics endpoint", repo: apiRepo, kind: "consumer", req: "4", produces: []string{"api.handlers"}},
	{id: "D7", title: "Order list page", repo: webRepo, kind: "consumer", req: "1", consumes: []string{apiRepo + ":api.orders"}},
	{id: "D8", title: "Invoice API", repo: apiRepo, kind: "foundation", req: "5", produces: []string{"api.invoices"},
		dependsOn: []string{"D9"}},
	{id: "D9", title: "Invoice page", repo: webRepo, kind: "consumer", req: "5", consumes: []string{apiRepo + ":api.invoices"}},
	{id: "D10", title: "Order export", repo: apiRepo, kind: "consumer", req: "3", dependsOn: []string{"D3"}},
	{id: "D11", title: "Web settings page", repo: webRepo, kind: "consumer", req: "6"},
	{id: "D12", title: "Order search", repo: webRepo, kind: "consumer", req: "6", dependsOn: []string{"D7"}},
}

// surfaceMaps are the architect's shared surfaces of each repo.
var surfaceMaps = map[string]string{
	apiRepo: `{"surfaces": [
		{"name": "api.orders", "paths": ["internal/orders/**"], "contract": "docs/contracts/orders.md"},
		{"name": "api.invoices", "paths": ["internal/invoices/**"], "contract": "docs/contracts/invoices.md"},
		{"name": "api.db", "paths": ["db/**"], "design": true, "symbols": ["orders schema"]},
		{"name": "api.handlers", "paths": ["internal/http/**"], "additive": true}
	], "reason": "epicflow fake: the api's shared surfaces"}`,
	webRepo: `{"surfaces": [
		{"name": "web.events", "paths": ["src/events/**"], "contract": "docs/contracts/events.md"}
	], "reason": "epicflow fake: the web app's shared surfaces"}`,
}

// requirements is the requirements document the epic follows.
const requirements = `---
version: 1.0
---
# Shop orders

## 1 Orders API
The API lists orders as JSON. The web app shows the order list.

## 2 Order events
The web app sends an event when an order changes. The API reads the order events.

## 3 Order storage
Orders are kept in the orders table. Old orders move to an archive table. Orders export as CSV.

## 4 Operations
The API answers a health check. The API reports its metrics.

## 5 Invoices
The API returns an order's invoice. The web app shows the invoice.

## 6 Web app
People set their preferences on a settings page. People search their orders.
`

func ticketByTitle(title string) (epicTicket, bool) {
	for _, t := range epicTickets {
		if t.title == strings.TrimSpace(title) {
			return t, true
		}
	}
	return epicTicket{}, false
}

func ticketByID(id string) epicTicket {
	for _, t := range epicTickets {
		if t.id == id {
			return t
		}
	}
	panic("no draft " + id)
}
