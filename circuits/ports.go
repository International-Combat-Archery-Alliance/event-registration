package circuits

import (
	"context"

	"github.com/google/uuid"
)

// Repository is the persistence port for circuits.
type Repository interface {
	// CreateCircuit stores a new circuit.
	CreateCircuit(ctx context.Context, circuit Circuit) error
	// GetCircuit returns a circuit with its member events.
	GetCircuit(ctx context.Context, id uuid.UUID) (Circuit, error)
	// ListCircuits returns every circuit ordered by start date.
	ListCircuits(ctx context.Context) ([]Circuit, error)
	// UpdateCircuit applies an optimistic update to a circuit. The caller
	// supplies the next Version and the version it read.
	UpdateCircuit(ctx context.Context, circuit Circuit, expectedVersion int) (Circuit, error)
	// AddMemberEvent appends a member event and bumps the circuit Version.
	AddMemberEvent(ctx context.Context, circuitID uuid.UUID, expectedVersion int, member MemberEvent) (Circuit, error)
	// UpdateMemberEvent replaces a member event and bumps the circuit
	// Version.
	UpdateMemberEvent(ctx context.Context, circuitID uuid.UUID, expectedVersion int, member MemberEvent) (Circuit, error)
	// RemoveMemberEvent deletes a member event and bumps the circuit Version.
	RemoveMemberEvent(ctx context.Context, circuitID uuid.UUID, expectedVersion int, eventID uuid.UUID) (Circuit, error)
	// ListMemberCircuitsForEvent returns every circuit that lists this event as
	// a member, with the circuit's scoring config. Product-wise an event
	// belongs to at most one circuit, but the reverse-membership GSI returns
	// all memberships regardless.
	ListMemberCircuitsForEvent(ctx context.Context, eventID uuid.UUID) ([]EventMembership, error)
}
