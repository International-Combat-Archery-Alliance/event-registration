package events

// EventPhase is the single lifecycle authority for an event (ADR-0010).
//
// SETUP is the default for new events and for rows written before phases
// existed. QUALIFYING means a qualifying schedule may be generated and
// scored. PLAYOFFS begins only when a bracket commit succeeds. FINALIZED locks
// every competitive write.
type EventPhase string

const (
	EventPhaseSetup      EventPhase = "SETUP"
	EventPhaseQualifying EventPhase = "QUALIFYING"
	EventPhasePlayoffs   EventPhase = "PLAYOFFS"
	EventPhaseFinalized  EventPhase = "FINALIZED"
)

// Valid reports whether p is a known phase. Empty means "unspecified"
// (pre-phase rows) and is not valid on its own.
func (p EventPhase) Valid() bool {
	switch p {
	case EventPhaseSetup, EventPhaseQualifying, EventPhasePlayoffs, EventPhaseFinalized:
		return true
	default:
		return false
	}
}

// RequiresFinalStandings reports whether a created event must carry the frozen
// official record. A direct FINALIZED create is the backfill path and has no
// history to derive, so it stores an empty snapshot.
func (e Event) RequiresFinalStandings() bool {
	return e.Phase.NormalizeDefault() == EventPhaseFinalized
}

// NormalizeDefault returns p, or SETUP when p is empty (the interpretation of
// pre-phase rows).
func (p EventPhase) NormalizeDefault() EventPhase {
	if p == "" {
		return EventPhaseSetup
	}
	return p
}

// AllowedTransition reports whether the lifecycle may move from existing to
// next. QUALIFYING -> PLAYOFFS is a lifecycle edge, but only a successful
// bracket commit may take it, so PATCH callers must use
// AllowedPatchTransition instead.
func AllowedTransition(existing, next EventPhase) bool {
	existing = existing.NormalizeDefault()
	next = next.NormalizeDefault()
	if !existing.Valid() || !next.Valid() {
		return false
	}
	if existing == next {
		return true
	}
	switch existing {
	case EventPhaseSetup:
		return next == EventPhaseQualifying
	case EventPhaseQualifying:
		return next == EventPhasePlayoffs || next == EventPhaseFinalized
	case EventPhasePlayoffs:
		return next == EventPhaseFinalized
	default:
		return false
	}
}

// AllowedPatchTransition reports whether PATCH may move from existing to next.
// It excludes ENTERING PLAYOFFS: that transition belongs to the atomic bracket
// commit. Same -> same is a no-op; leaving FINALIZED is rejected.
func AllowedPatchTransition(existing, next EventPhase) bool {
	existing = existing.NormalizeDefault()
	next = next.NormalizeDefault()
	if next == EventPhasePlayoffs && existing != EventPhasePlayoffs {
		return false
	}
	return AllowedTransition(existing, next)
}
