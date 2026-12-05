package teams

import (
	"time"

	"github.com/google/uuid"
)

// ParticipationStatus is the lifecycle state of a team's entry in an event
// (RFC-0001 §3).
type ParticipationStatus string

const (
	ParticipationStatusRegistered ParticipationStatus = "REGISTERED"
	ParticipationStatusConfirmed  ParticipationStatus = "CONFIRMED"
	ParticipationStatusWithdrawn  ParticipationStatus = "WITHDRAWN"
	ParticipationStatusDNS        ParticipationStatus = "DNS"
)

// Valid reports whether s is a known status.
func (s ParticipationStatus) Valid() bool {
	switch s {
	case ParticipationStatusRegistered, ParticipationStatusConfirmed,
		ParticipationStatusWithdrawn, ParticipationStatusDNS:
		return true
	default:
		return false
	}
}

// Participation is one team's entry in one event (RFC-0001 §3). There is at
// most one entry per event; creating a second is refused as a conflict.
type Participation struct {
	EventID           uuid.UUID
	TeamID            uuid.UUID
	Status            ParticipationStatus
	RosterSnapshot    []uuid.UUID
	RosterSizeAtEvent int
	Version           int
}

// Validate checks the participation's structural invariants.
func (p Participation) Validate() error {
	if !p.Status.Valid() {
		return NewInvalidTeamError("invalid participation status", nil)
	}
	if p.RosterSizeAtEvent != len(p.RosterSnapshot) {
		return NewInvalidTeamError("roster size must match snapshot length", nil)
	}
	return nil
}

// TeamHistory is the team-side adjacency entry for an event (RFC-0001 §3,
// ADR-0009): finalize stamps the result here, and player history reads derive
// through it. A participation write also maintains the matching history.
type TeamHistory struct {
	TeamID    uuid.UUID
	EventID   uuid.UUID
	EventName string
	EventDate time.Time
	Status    ParticipationStatus
	// Result is stamped at finalize (nil until then).
	Result  *TeamResult
	Version int
}

// TeamResult is the stamped final outcome consumed by circuits and player
// history (ADR-0009).
type TeamResult struct {
	Wins   int
	Draws  int
	Losses int
	GP     int
	PF     int
	PA     int
	// Placed is false for DNS until finalize stamps a placement.
	Placed bool
	// Placement is the bracket-adjusted final placement; zero until finalize.
	Placement int
	// FinalizeGeneration is 0 until finalize stamps the result; it detects
	// and heals stale stamps.
	FinalizeGeneration int
}
