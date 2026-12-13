package circuits

import (
	"context"
	"errors"
	"testing"

	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamEventResultsForEvent(t *testing.T) {
	ctx := context.Background()
	circuitID := uuid.New()
	eventID := uuid.New()
	circuit := Circuit{
		ID:            circuitID,
		Version:       1,
		Name:          "New England Circuit",
		DefaultPoints: PointsPerPosition{1: 100, 2: 80},
	}
	repo := &mockRepository{
		getCircuitFunc: func(_ context.Context, id uuid.UUID, consistency ReadConsistency) (Circuit, error) {
			assert.Equal(t, circuitID, id)
			assert.Equal(t, Strong, consistency)
			return circuit, nil
		},
	}
	first := 1
	standings := games.FinalStandings{
		EventID: eventID,
		Entries: []games.FinalTeamStanding{
			{TeamID: uuid.New(), TeamName: "Alpha Archers", Placement: &first},
			{TeamID: uuid.New(), TeamName: "DNS Archers"},
		},
	}

	t.Run("no circuit means no results and no circuit read", func(t *testing.T) {
		read := false
		unusedRepo := &mockRepository{
			getCircuitFunc: func(_ context.Context, _ uuid.UUID, _ ReadConsistency) (Circuit, error) {
				read = true
				return Circuit{}, nil
			},
		}

		results, err := TeamEventResultsForEvent(ctx, unusedRepo, nil, nil, eventID, standings)
		require.NoError(t, err)
		assert.Nil(t, results)
		assert.False(t, read)
	})

	t.Run("standings for another event are rejected", func(t *testing.T) {
		results, err := TeamEventResultsForEvent(ctx, repo, &circuitID, nil, uuid.New(), standings)
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrStandingsEventMismatch)
		assert.Nil(t, results)
	})

	t.Run("circuit default points score placed entries and DNS scores zero", func(t *testing.T) {
		results, err := TeamEventResultsForEvent(ctx, repo, &circuitID, nil, eventID, standings)
		require.NoError(t, err)
		require.Len(t, results, 2)

		assert.Equal(t, circuitID, results[0].CircuitID)
		assert.Equal(t, eventID, results[0].EventID)
		assert.Equal(t, standings.Entries[0].TeamID, results[0].TeamID)
		assert.Equal(t, "Alpha Archers", results[0].FrozenTeamName)
		assert.Equal(t, &first, results[0].Placement)
		assert.Equal(t, 100, results[0].Points)
		assert.Equal(t, PointsSourceDefault, results[0].PointsSource)

		assert.Nil(t, results[1].Placement)
		assert.Equal(t, 0, results[1].Points)
		assert.Equal(t, PointsSourceDefault, results[1].PointsSource)
	})

	t.Run("override replaces the circuit default", func(t *testing.T) {
		override := PointsPerPosition{1: 10}

		results, err := TeamEventResultsForEvent(ctx, repo, &circuitID, &override, eventID, standings)
		require.NoError(t, err)
		require.Len(t, results, 2)

		assert.Equal(t, 10, results[0].Points)
		assert.Equal(t, PointsSourceOverride, results[0].PointsSource)

		assert.Equal(t, 0, results[1].Points)
		assert.Equal(t, PointsSourceDefault, results[1].PointsSource)
	})

	t.Run("circuit read errors propagate", func(t *testing.T) {
		readErr := errors.New("circuit unavailable")
		failingRepo := &mockRepository{
			getCircuitFunc: func(_ context.Context, _ uuid.UUID, _ ReadConsistency) (Circuit, error) {
				return Circuit{}, readErr
			},
		}

		results, err := TeamEventResultsForEvent(ctx, failingRepo, &circuitID, nil, eventID, standings)
		require.ErrorIs(t, err, readErr)
		assert.Nil(t, results)
	})
}
