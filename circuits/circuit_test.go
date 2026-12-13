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
		Status:        CircuitStatusPlanned,
		DefaultPoints: PointsPerPosition{1: 100, 2: 80, 3: 60},
	}
}

func TestCircuitValidate(t *testing.T) {
	t.Run("valid circuit passes", func(t *testing.T) {
		circuit := validCircuit()
		circuit.Members = []MemberEvent{
			{EventID: uuid.New(), OrderIndex: 0},
			{EventID: uuid.New(), OrderIndex: 1},
		}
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

	t.Run("status must be known", func(t *testing.T) {
		circuit := validCircuit()
		circuit.Status = CircuitStatus("ARCHIVED")
		require.Error(t, circuit.Validate())
	})

	t.Run("default points are required", func(t *testing.T) {
		circuit := validCircuit()
		circuit.DefaultPoints = nil
		require.Error(t, circuit.Validate())

		circuit.DefaultPoints = PointsPerPosition{}
		require.Error(t, circuit.Validate())
	})

	t.Run("member events must be unique", func(t *testing.T) {
		circuit := validCircuit()
		eventID := uuid.New()
		circuit.Members = []MemberEvent{
			{EventID: eventID, OrderIndex: 0},
			{EventID: eventID, OrderIndex: 1},
		}
		require.Error(t, circuit.Validate())
	})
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
