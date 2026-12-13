package circuits

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// CircuitUpdate is a partial circuit update. Nil fields keep their stored
// value; Version is the version the caller read.
type CircuitUpdate struct {
	Version       int
	Name          *string
	Description   *string
	StartDate     *time.Time
	EndDate       *time.Time
	Status        *CircuitStatus
	DefaultPoints *PointsPerPosition
}

// CreateCircuit assigns the server-owned identity and defaults, validates the
// circuit, and stores it.
func CreateCircuit(ctx context.Context, repo Repository, circuit Circuit) (Circuit, error) {
	circuit.ID = uuid.New()
	circuit.Version = 1
	circuit.Name = strings.TrimSpace(circuit.Name)
	if circuit.Status == "" {
		circuit.Status = CircuitStatusPlanned
	}
	if err := circuit.Validate(); err != nil {
		return Circuit{}, err
	}
	if err := repo.CreateCircuit(ctx, circuit); err != nil {
		return Circuit{}, err
	}
	return circuit, nil
}

// UpdateCircuit reads the circuit, applies the non-nil patch fields, and
// writes the next version guarded by the version the caller supplied.
func UpdateCircuit(ctx context.Context, repo Repository, id uuid.UUID, update CircuitUpdate) (Circuit, error) {
	existing, err := repo.GetCircuit(ctx, id)
	if err != nil {
		return Circuit{}, err
	}
	if update.Version != existing.Version {
		return Circuit{}, NewVersionConflictError("circuit changed concurrently; refetch and retry", nil)
	}

	updated := existing
	if update.Name != nil {
		updated.Name = strings.TrimSpace(*update.Name)
	}
	if update.Description != nil {
		updated.Description = *update.Description
	}
	if update.StartDate != nil {
		updated.StartDate = *update.StartDate
	}
	if update.EndDate != nil {
		updated.EndDate = *update.EndDate
	}
	if update.Status != nil {
		updated.Status = *update.Status
	}
	if update.DefaultPoints != nil {
		updated.DefaultPoints = *update.DefaultPoints
	}
	updated.Version = existing.Version + 1

	if err := updated.Validate(); err != nil {
		return Circuit{}, err
	}
	return repo.UpdateCircuit(ctx, updated, existing.Version)
}

// AddMemberEvent appends an event to the circuit. The append orderIndex is
// one past the current maximum.
func AddMemberEvent(ctx context.Context, repo Repository, circuitID, eventID uuid.UUID, pointsOverride *PointsPerPosition) (Circuit, error) {
	circuit, err := repo.GetCircuit(ctx, circuitID)
	if err != nil {
		return Circuit{}, err
	}
	for _, member := range circuit.Members {
		if member.EventID == eventID {
			return Circuit{}, NewMemberEventAlreadyExistsError("event is already a member of this circuit", nil)
		}
	}
	// An event belongs to at most one circuit. This check is not a uniqueness
	// lock: a concurrent add to a different circuit could still race, but at
	// ICAA scale a check-then-add is acceptable.
	memberships, err := repo.ListMemberCircuitsForEvent(ctx, eventID)
	if err != nil {
		return Circuit{}, err
	}
	if len(memberships) > 0 {
		return Circuit{}, NewEventAlreadyInCircuitError(
			fmt.Sprintf("event %q is already a member of circuit %q", eventID, memberships[0].CircuitID), nil)
	}
	if err := validatePointsOverride(pointsOverride); err != nil {
		return Circuit{}, err
	}

	orderIndex := 0
	for _, member := range circuit.Members {
		if member.OrderIndex >= orderIndex {
			orderIndex = member.OrderIndex + 1
		}
	}

	member := MemberEvent{
		EventID:        eventID,
		OrderIndex:     orderIndex,
		PointsOverride: pointsOverride,
	}
	return repo.AddMemberEvent(ctx, circuitID, circuit.Version, member)
}

// UpdateMemberEvent applies a partial membership update. Nil values keep the
// stored membership.
func UpdateMemberEvent(ctx context.Context, repo Repository, circuitID, eventID uuid.UUID, orderIndex *int, pointsOverride *PointsPerPosition) (Circuit, error) {
	circuit, err := repo.GetCircuit(ctx, circuitID)
	if err != nil {
		return Circuit{}, err
	}

	index := -1
	for i, member := range circuit.Members {
		if member.EventID == eventID {
			index = i
			break
		}
	}
	if index < 0 {
		return Circuit{}, NewMemberEventDoesNotExistError("event is not a member of this circuit", nil)
	}
	if orderIndex != nil && *orderIndex < 0 {
		return Circuit{}, NewInvalidCircuitError("event order index must not be negative", nil)
	}
	if err := validatePointsOverride(pointsOverride); err != nil {
		return Circuit{}, err
	}

	member := circuit.Members[index]
	if orderIndex != nil {
		member.OrderIndex = *orderIndex
	}
	if pointsOverride != nil {
		member.PointsOverride = pointsOverride
	}
	return repo.UpdateMemberEvent(ctx, circuitID, circuit.Version, member)
}

// RemoveMemberEvent removes an event from the circuit.
func RemoveMemberEvent(ctx context.Context, repo Repository, circuitID, eventID uuid.UUID) (Circuit, error) {
	circuit, err := repo.GetCircuit(ctx, circuitID)
	if err != nil {
		return Circuit{}, err
	}
	for _, member := range circuit.Members {
		if member.EventID == eventID {
			return repo.RemoveMemberEvent(ctx, circuitID, circuit.Version, eventID)
		}
	}
	return Circuit{}, NewMemberEventDoesNotExistError("event is not a member of this circuit", nil)
}

func validatePointsOverride(override *PointsPerPosition) error {
	if override == nil {
		return nil
	}
	if len(*override) == 0 {
		return NewInvalidCircuitError("points override must contain at least one placement", nil)
	}
	return ValidatePointsPerPosition(*override)
}
