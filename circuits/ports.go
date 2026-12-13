package circuits

import (
	"context"

	"github.com/google/uuid"
)

// ReadConsistency selects whether a read is served strongly or eventually
// consistently; strong reads cost latency.
type ReadConsistency int

const (
	Strong ReadConsistency = iota
	Eventual
)

// Repository is the persistence port for circuits.
type Repository interface {
	// CreateCircuit stores a new circuit.
	CreateCircuit(ctx context.Context, circuit Circuit) error
	// GetCircuit returns a circuit.
	GetCircuit(ctx context.Context, id uuid.UUID, consistency ReadConsistency) (Circuit, error)
	// ListCircuits returns every circuit ordered by start date. It queries a
	// global secondary index, which is always eventually consistent, so it
	// takes no ReadConsistency.
	ListCircuits(ctx context.Context) ([]Circuit, error)
	// UpdateCircuit applies an optimistic update to a circuit. The caller
	// supplies the next Version and the version it read.
	UpdateCircuit(ctx context.Context, circuit Circuit, expectedVersion int) (Circuit, error)
	// ListTeamEventResults returns every team-event-result row in a circuit
	// partition, including orphaned rows for events that have since left the
	// circuit.
	ListTeamEventResults(ctx context.Context, circuitID uuid.UUID, consistency ReadConsistency) ([]TeamEventResult, error)
}
