package scheduler

import "github.com/DesiPwr/agenticforeman/internal/tracker"

// withoutContractLinks is set without the blocks links afm wrote for a
// contract wait, as v0.1.114 did from the plan's order: the plan records
// each with its reason, so they are known as afm's. Read back as blockers
// they would hold a consumer until the contract's writer merged, where the
// plan has it wait only for the contract to be frozen, which
// contractsFrozen checks. A ticket left with no blocker is
// ready; a link a person wrote is still a blocker.
func (s *Scheduler) withoutContractLinks(set tracker.ReadySet) tracker.ReadySet {
	p := s.planNow()
	if p == nil {
		return set
	}
	return set.Without(p.ContractLink)
}
