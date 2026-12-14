package circuits

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// PointsPerPosition maps a placement to the points it earns. Placement keys
// start at 1; values need not be unique (tied placements may share a points
// value), and a placement beyond the table's largest key scores zero.
type PointsPerPosition map[int]int

// PointsSource records which points table produced a team event result.
type PointsSource string

const (
	PointsSourceDefault  PointsSource = "DEFAULT"
	PointsSourceOverride PointsSource = "OVERRIDE"
)

// CircuitStatus is the derived lifecycle state of a circuit.
type CircuitStatus string

const (
	CircuitStatusPlanned   CircuitStatus = "PLANNED"
	CircuitStatusActive    CircuitStatus = "ACTIVE"
	CircuitStatusCompleted CircuitStatus = "COMPLETED"
)

// Circuit groups events into a season-long series scored with one points
// table.
type Circuit struct {
	ID            uuid.UUID
	Version       int
	Name          string
	Description   string
	ImageName     *string
	RulesDocLink  *string
	StartDate     time.Time
	EndDate       time.Time
	DefaultPoints PointsPerPosition
}

// DerivedStatus reports the circuit's lifecycle state at the given time,
// derived from its scheduled start and end dates.
func (c Circuit) DerivedStatus(now time.Time) CircuitStatus {
	switch {
	case now.Before(c.StartDate):
		return CircuitStatusPlanned
	case now.After(c.EndDate):
		return CircuitStatusCompleted
	default:
		return CircuitStatusActive
	}
}

// TeamEventResult is the frozen points a team earned from one event in a
// circuit.
type TeamEventResult struct {
	CircuitID      uuid.UUID
	EventID        uuid.UUID
	TeamID         uuid.UUID
	FrozenTeamName string
	// Placement is nil when the team was DNS or otherwise unplaced.
	Placement    *int
	Points       int
	PointsSource PointsSource
}

// ValidatePointsPerPosition accepts a placement-to-points table whose keys are
// positive placements.
func ValidatePointsPerPosition(m PointsPerPosition) error {
	for placement := range m {
		if placement < 1 {
			return NewInvalidCircuitError("placement keys must be at least 1", nil)
		}
	}
	return nil
}

// Validate checks the circuit's structural invariants. Lengths apply to the
// trimmed name, counted in characters to match the API schema.
func (c Circuit) Validate() error {
	if utf8.RuneCountInString(strings.TrimSpace(c.Name)) < 3 || utf8.RuneCountInString(c.Name) > 100 {
		return NewInvalidCircuitError("circuit name must be 3..100 characters", nil)
	}
	if !c.StartDate.Before(c.EndDate) {
		return NewInvalidCircuitError("circuit start date must be before its end date", nil)
	}
	if len(c.DefaultPoints) == 0 {
		return NewInvalidCircuitError("circuit default points are required", nil)
	}
	if err := ValidatePointsPerPosition(c.DefaultPoints); err != nil {
		return err
	}
	return nil
}
