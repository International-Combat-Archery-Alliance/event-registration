package circuits

import (
	"context"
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
	ImageName     *string
	RulesDocLink  *string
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
	existing, err := repo.GetCircuit(ctx, id, Strong)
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
	if update.ImageName != nil {
		if *update.ImageName == "" {
			updated.ImageName = nil
		} else {
			updated.ImageName = update.ImageName
		}
	}
	if update.RulesDocLink != nil {
		if *update.RulesDocLink == "" {
			updated.RulesDocLink = nil
		} else {
			updated.RulesDocLink = update.RulesDocLink
		}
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
