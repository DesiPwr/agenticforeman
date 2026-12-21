package plan

import (
	"slices"
	"testing"
)

// operatorFeed is a plan where DEV-379 defines
// api.operator-feed, which DEV-374 and DEV-375 consume.
func operatorFeed() []Ticket {
	return []Ticket{
		{Key: "DEV-374", Consumes: []string{"api.operator-feed"}},
		{Key: "DEV-375", Consumes: []string{"api.operator-feed"}},
		{Key: "DEV-379", Produces: []string{"api.operator-feed"}},
	}
}

// One rule decides whose contract a ticket waits on: a producer of a
// surface it consumes, but not one only guessed to change it, one on a
// surface tickets only add to, one an operator released it from, one that
// joined while its pull request was open, or one that joined the run after
// it, which its plan never gave it as a producer.
func TestContractWaitsIsTheOneRule(t *testing.T) {
	t.Parallel()
	feed := ContractWait{Producer: "DEV-379", Surface: "api.operator-feed"}
	tests := []struct {
		name  string
		plan  func() Plan
		key   string
		waits []ContractWait
	}{
		{name: "a consumer waits on the producer", key: "DEV-374", waits: []ContractWait{feed},
			plan: func() Plan { return Derive(nil, operatorFeed(), nil) }},
		{name: "the producer waits on nobody", key: "DEV-379",
			plan: func() Plan { return Derive(nil, operatorFeed(), nil) }},
		{name: "a guessed producer holds nobody", key: "DEV-374", plan: func() Plan {
			ts := operatorFeed()
			ts[2].Guessed = []string{"api.operator-feed"}
			return Derive(nil, ts, nil)
		}},
		{name: "a surface tickets only add to holds nobody", key: "DEV-374", plan: func() Plan {
			return Derive([]Surface{{Name: "api.operator-feed", Paths: []string{"web/"}, Additive: true}}, operatorFeed(), nil)
		}},
		{name: "a released wait holds nobody", key: "DEV-374", plan: func() Plan {
			p := Derive(nil, operatorFeed(), nil)
			p.ContractReleases = []ContractRelease{{Ticket: "DEV-374", Writer: "DEV-379", Why: "only adds"}}
			return p
		}},
		{name: "a producer that joined while the consumer was open holds nobody", key: "DEV-374", plan: func() Plan {
			ts := operatorFeed()
			ts[2].JoinedAfter = []string{"DEV-374"}
			return Derive(nil, ts, nil)
		}},
		{name: "a producer that joined the run after the consumer holds nobody", key: "DEV-375", plan: func() Plan {
			ts := operatorFeed()[:2]
			ts = append(ts, Ticket{Key: "DEV-384", Produces: []string{"api.operator-feed"}, Joined: 1})
			return Derive(nil, ts, nil)
		}},
		{name: "a consumer that joined after the producer joined waits on it", key: "DEV-390",
			waits: []ContractWait{{Producer: "DEV-384", Surface: "api.operator-feed"}}, plan: func() Plan {
				return Derive(nil, []Ticket{
					{Key: "DEV-384", Produces: []string{"api.operator-feed"}, Joined: 1},
					{Key: "DEV-390", Consumes: []string{"api.operator-feed"}, Joined: 2},
				}, nil)
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := tt.plan()
			got := p.ContractWaits(tt.key)
			if !slices.Equal(got, tt.waits) {
				t.Fatalf("ContractWaits(%s) = %v, want %v", tt.key, got, tt.waits)
			}
			wantPlanAgrees(t, p, tt.key, tt.waits)
		})
	}
}

// wantPlanAgrees fails unless the plan's own reading agrees with waits:
// what key merges after, and whether it waits for a contract at all.
func wantPlanAgrees(t *testing.T, p Plan, key string, waits []ContractWait) {
	t.Helper()
	e, _ := p.Ticket(key)
	if got := len(e.WaitsForContracts) > 0; got != (len(waits) > 0) && !released(p, key) && !additiveOnly(p, key) {
		t.Errorf("WaitsForContracts = %v, want waiting %v", e.WaitsForContracts, len(waits) > 0)
	}
	after := p.MergesAfter(key)
	for _, w := range waits {
		if !slices.Contains(after, w.Producer) {
			t.Errorf("MergesAfter(%s) = %v, want %s in it", key, after, w.Producer)
		}
	}
	if len(waits) == 0 && slices.Contains(after, "DEV-379") {
		t.Errorf("MergesAfter(%s) = %v, want no DEV-379", key, after)
	}
}

// released and additiveOnly are the waits the plan graph still lists for
// a person to see, which the rule drops: a release and an additive
// overlap are recorded beside the graph, not in it.
func released(p Plan, key string) bool {
	return slices.ContainsFunc(p.ContractReleases, func(r ContractRelease) bool { return r.Ticket == key })
}

func additiveOnly(p Plan, key string) bool {
	return slices.ContainsFunc(p.Overlaps, func(o Overlap) bool { return o.Class == OverlapAdditive && slices.Contains(o.Tickets, key) })
}

// A ticket that joins the run is numbered after every ticket that joined
// before it, so the rule knows which consumers its plan gave it.
func TestJoinNumbersTheJoiningTicket(t *testing.T) {
	t.Parallel()
	p := Derive(nil, operatorFeed(), nil)
	if n := nextJoin(p); n != 1 {
		t.Fatalf("nextJoin of a plan nobody joined = %d, want 1", n)
	}
	p = Derive(nil, append(operatorFeed(), Ticket{Key: "DEV-384", Joined: 3}), nil)
	if n := nextJoin(p); n != 4 {
		t.Errorf("nextJoin after a third join = %d, want 4", n)
	}
}

// HoldsContract answers for one producer of one surface as a run shows it,
// and only for a pair the plan knows: a producer the plan never gave the
// surface is left to what the run recorded, unless it joined after the
// consumer, which its plan never gave it as a producer.
func TestHoldsContractAnswersOnlyForAPairThePlanKnows(t *testing.T) {
	t.Parallel()
	joined := Derive(nil, append(operatorFeed(), Ticket{Key: "DEV-384", Joined: 1}), nil)
	multi := Derive([]Surface{{Repo: "o/api", Name: "api.operator-feed", Paths: []string{"feed/"}}}, []Ticket{
		{Key: "W-1", Repo: "o/web", Consumes: []string{"api.operator-feed"}},
		{Key: "A-1", Repo: "o/api", Produces: []string{"api.operator-feed"}},
	}, nil)
	tests := []struct {
		name                        string
		p                           Plan
		consumer, producer, surface string
		holds, decided              bool
	}{
		{name: "a planned producer of the surface", p: joined, consumer: "DEV-374", producer: "DEV-379", surface: "api.operator-feed",
			holds: true, decided: true},
		{name: "a joiner the plan never gave the surface", p: joined, consumer: "DEV-375", producer: "DEV-384", surface: "api.operator-feed",
			decided: true},
		{name: "a producer the plan does not place", p: joined, consumer: "DEV-374", producer: "DEV-9", surface: "api.operator-feed"},
		{name: "a planned ticket the plan gives no surface", p: Derive(nil, []Ticket{{Key: "A"}, {Key: "B"}}, nil),
			consumer: "A", producer: "B", surface: "api"},
		{name: "another repo's surface by its run name", p: multi, consumer: "W-1", producer: "A-1", surface: "o/api:api.operator-feed",
			holds: true, decided: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			holds, decided := tt.p.HoldsContract(tt.consumer, tt.producer, tt.surface)
			if holds != tt.holds || decided != tt.decided {
				t.Errorf("HoldsContract = %v, %v; want %v, %v", holds, decided, tt.holds, tt.decided)
			}
		})
	}
}
