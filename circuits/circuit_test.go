package circuits

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validCircuit() Circuit {
	return Circuit{
		ID:            uuid.New(),
		Version:       1,
		Name:          "New England Circuit",
		Description:   "A regional circuit.",
		StartDate:     time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
		EndDate:       time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
		DefaultPoints: PointsPerPosition{1: 100, 2: 80, 3: 60},
	}
}

func TestCircuitValidate(t *testing.T) {
	t.Run("valid circuit passes", func(t *testing.T) {
		circuit := validCircuit()
		require.NoError(t, circuit.Validate())
	})

	t.Run("name must be 3..100 characters after trimming", func(t *testing.T) {
		for _, name := range []string{"AB", "   ", strings.Repeat("a", 101)} {
			circuit := validCircuit()
			circuit.Name = name
			err := circuit.Validate()
			require.Error(t, err)
			var circuitErr *Error
			require.ErrorAs(t, err, &circuitErr)
			assert.Equal(t, REASON_INVALID_CIRCUIT, circuitErr.Reason)
		}
	})

	t.Run("start date must precede end date", func(t *testing.T) {
		circuit := validCircuit()
		circuit.StartDate = circuit.EndDate
		require.Error(t, circuit.Validate())

		circuit.StartDate = circuit.EndDate.Add(time.Second)
		require.Error(t, circuit.Validate())
	})

	t.Run("default points are required", func(t *testing.T) {
		circuit := validCircuit()
		circuit.DefaultPoints = nil
		require.Error(t, circuit.Validate())

		circuit.DefaultPoints = PointsPerPosition{}
		require.Error(t, circuit.Validate())
	})
}

func TestDerivedStatus(t *testing.T) {
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	circuit := Circuit{StartDate: start, EndDate: end}

	tests := []struct {
		name       string
		now        time.Time
		wantStatus CircuitStatus
	}{
		{
			name:       "before start is PLANNED",
			now:        start.Add(-time.Second),
			wantStatus: CircuitStatusPlanned,
		},
		{
			name:       "exactly at start is ACTIVE",
			now:        start,
			wantStatus: CircuitStatusActive,
		},
		{
			name:       "between start and end is ACTIVE",
			now:        start.Add(end.Sub(start) / 2),
			wantStatus: CircuitStatusActive,
		},
		{
			name:       "exactly at end is ACTIVE",
			now:        end,
			wantStatus: CircuitStatusActive,
		},
		{
			name:       "after end is COMPLETED",
			now:        end.Add(time.Second),
			wantStatus: CircuitStatusCompleted,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.wantStatus, circuit.DerivedStatus(tt.now))
		})
	}
}

func TestValidatePointsPerPosition(t *testing.T) {
	require.NoError(t, ValidatePointsPerPosition(PointsPerPosition{1: 100, 5: 10}))
	require.NoError(t, ValidatePointsPerPosition(PointsPerPosition{}))

	for _, placement := range []int{0, -1} {
		err := ValidatePointsPerPosition(PointsPerPosition{placement: 10})
		require.Error(t, err)
		var circuitErr *Error
		require.ErrorAs(t, err, &circuitErr)
		assert.Equal(t, REASON_INVALID_CIRCUIT, circuitErr.Reason)
	}
}
