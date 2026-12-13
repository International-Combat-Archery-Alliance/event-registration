package circuits

import (
	"context"

	"github.com/google/uuid"
)

// Repository is the persistence port for circuits.
type Repository interface {
	// CreateCircuit stores a new circuit.
	CreateCircuit(ctx context.Context, circuit Circuit) error
	// GetCircuit returns a circuit.
	GetCircuit(ctx context.Context, id uuid.UUID) (Circuit, error)
	// ListCircuits returns every circuit ordered by start date.
	ListCircuits(ctx context.Context) ([]Circuit, error)
	// UpdateCircuit applies an optimistic update to a circuit. The caller
	// supplies the next Version and the version it read.
	UpdateCircuit(ctx context.Context, circuit Circuit, expectedVersion int) (Circuit, error)
	// ListTeamEventResults returns every team-event-result row in a circuit
	// partition (strongly consistent), including orphaned rows for events that
	// have since left the circuit.
	ListTeamEventResults(ctx context.Context, circuitID uuid.UUID) ([]TeamEventResult, error)
}
