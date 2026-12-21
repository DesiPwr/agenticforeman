package api

import (
	"fmt"
	"net/http"
)

// WorkerParts are the parts of the worker machines feature that fill the
// worker routes and commands, by part. The first laid the foundation they
// share; each route and command answers that it is not built yet, naming
// its part, until that part lands.
var WorkerParts = map[string]string{
	"workers-1": "worker machines 1/6: joining and approval",
	"workers-2": "worker machines 2/6: staying connected",
	"workers-3": "worker machines 3/6: placing and building tickets on a worker",
	"workers-4": "worker machines 4/6: taking work back, pausing, draining and removing",
	"workers-5": "worker machines 5/6: the link between worker and conductor",
	"workers-6": "worker machines 6/6: figures and timings",
}

// WorkerRoute is one route of the worker API and the part that builds it.
type WorkerRoute struct {
	Method string
	Path   string
	Part   string
	What   string
}

// WorkerRoutes are the routes under /workers, by part.
var WorkerRoutes = []WorkerRoute{
	{"POST", "/workers/join", "workers-1", "a machine asks to join"},
	{"GET", "/workers", "workers-1", "list the machines"},
	{"GET", "/workers/{name}", "workers-1", "show a machine"},
	{"POST", "/workers/{name}/approve", "workers-1", "approve a machine"},
	{"POST", "/workers/{name}/decline", "workers-1", "decline a machine"},
	{"PUT", "/workers/{name}", "workers-1", "change which servers a machine serves, and its slots, repos and hours"},
	{"DELETE", "/workers/{name}", "workers-1", "remove a machine"},
	{"GET", "/workers/me", "workers-1", "a machine reads what it is allowed"},
	{"GET", "/workers/link", "workers-1", "the conductor's join link"},
	{"POST", "/workers/link", "workers-1", "make a new join link"},
	{"PUT", "/workers/link", "workers-1", "set how long join links last"},
	{"DELETE", "/workers/link", "workers-1", "turn the join link off"},
	{"GET", "/workers/refusals", "workers-1", "the join and machine calls refused"},
	{"POST", "/workers/{name}/hello", "workers-2", "an approved machine connects"},
	{"POST", "/workers/{name}/heartbeat", "workers-2", "a machine keeps in touch"},
	{"POST", "/workers/{name}/work", "workers-3", "a machine asks for work"},
	{"POST", "/workers/{name}/events", "workers-3", "a machine reports a ticket's events"},
	{"POST", "/workers/{name}/results", "workers-3", "a machine reports a ticket's result"},
	{"GET", "/workers/{name}/messages", "workers-4", "a machine reads what the conductor sends it"},
	{"GET", "/workers/{name}/link", "workers-5", "a machine's addresses and the route in use"},
	{"POST", "/workers/{name}/figures", "workers-6", "a machine reports its figures"},
	{"GET", "/workers/{name}/timings", "workers-6", "a machine's figures and timings over time"},
}

// NotBuilt is the answer of a route whose part is not built yet: what it
// will do, and the part that builds it.
type NotBuilt struct {
	Error string `json:"error"`
	Part  string `json:"part"`
}

// NotBuiltMessage says that what is not built yet, naming its part.
func NotBuiltMessage(what, part string) string {
	return fmt.Sprintf("%s is not built yet: %s builds it (%s)", what, part, WorkerParts[part])
}

// workerRoutes serves each built worker route, and answers the rest that
// they are not built yet. With no WorkerBackend configured the joining and
// approval routes are not built; with no WorkerLinks, the link routes.
func (s *Server) workerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /workers/links", s.workerLinks)
	s.presenceRoutes(mux)
	built := patterns{}
	s.builtWorkerRoutes(built)
	s.fleetRoutes(built)
	s.fleetRoutes(mux)
	for _, r := range WorkerRoutes {
		pattern := r.Method + " " + r.Path
		if built[pattern] || workerBuildRoute(r) {
			continue
		}
		if h := s.builtWorkerRoute(r); h != nil {
			mux.HandleFunc(pattern, h)
			continue
		}
		mux.HandleFunc(pattern, func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusNotImplemented, NotBuilt{Error: NotBuiltMessage(r.What, r.Part), Part: r.Part})
		})
	}
	s.builtWorkerRoutes(mux)
}
