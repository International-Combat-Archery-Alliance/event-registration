package events

import (
	"context"
	"fmt"
	"testing"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockCircuitRepository struct {
	CreateCircuitFunc        func(ctx context.Context, circuit circuits.Circuit) error
	GetCircuitFunc           func(ctx context.Context, id uuid.UUID, consistency circuits.ReadConsistency) (circuits.Circuit, error)
	ListCircuitsFunc         func(ctx context.Context) ([]circuits.Circuit, error)
	UpdateCircuitFunc        func(ctx context.Context, circuit circuits.Circuit, expectedVersion int) (circuits.Circuit, error)
	ListTeamEventResultsFunc func(ctx context.Context, circuitID uuid.UUID, consistency circuits.ReadConsistency) ([]circuits.TeamEventResult, error)
}

func (m *mockCircuitRepository) CreateCircuit(ctx context.Context, circuit circuits.Circuit) error {
	if m.CreateCircuitFunc != nil {
		return m.CreateCircuitFunc(ctx, circuit)
	}
	return nil
}

func (m *mockCircuitRepository) GetCircuit(ctx context.Context, id uuid.UUID, consistency circuits.ReadConsistency) (circuits.Circuit, error) {
	if m.GetCircuitFunc != nil {
		return m.GetCircuitFunc(ctx, id, consistency)
	}
	return circuits.Circuit{}, fmt.Errorf("unexpected GetCircuit(%s)", id)
}

func (m *mockCircuitRepository) ListCircuits(ctx context.Context) ([]circuits.Circuit, error) {
	if m.ListCircuitsFunc != nil {
		return m.ListCircuitsFunc(ctx)
	}
	return nil, nil
}

func (m *mockCircuitRepository) UpdateCircuit(ctx context.Context, circuit circuits.Circuit, expectedVersion int) (circuits.Circuit, error) {
	if m.UpdateCircuitFunc != nil {
		return m.UpdateCircuitFunc(ctx, circuit, expectedVersion)
	}
	return circuits.Circuit{}, nil
}

func (m *mockCircuitRepository) ListTeamEventResults(ctx context.Context, circuitID uuid.UUID, consistency circuits.ReadConsistency) ([]circuits.TeamEventResult, error) {
	if m.ListTeamEventResultsFunc != nil {
		return m.ListTeamEventResultsFunc(ctx, circuitID, consistency)
	}
	return nil, nil
}

func finalizeRepoForCircuit(t *testing.T, eventID uuid.UUID, existing Event, capResults func(results []circuits.TeamEventResult)) *mockRepository {
	t.Helper()

	allGames, _, participations, names := finalizeFixture(t, eventID, false)
	return &mockRepository{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
			return existing, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
			return allGames, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
			return participations, nil
		},
		GetTeamFunc: func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
			return teams.Team{ID: id, Name: names[id.String()], Status: teams.TeamStatusActive}, nil
		},
		FinalizeEventFunc: func(ctx context.Context, event Event, expectedVersion int, expectedPhase EventPhase, standings games.FinalStandings, results []circuits.TeamEventResult) error {
			if capResults != nil {
				capResults(results)
			}
			return nil
		},
	}
}

func TestUpdateEventFinalizeScoresTheExistingCircuit(t *testing.T) {
	eventID := uuid.New()
	existingCircuitID := uuid.New()
	patchCircuitID := uuid.New()
	override := circuits.PointsPerPosition{1: 50, 2: 25, 3: 10}

	var results []circuits.TeamEventResult
	repo := finalizeRepoForCircuit(t, eventID, Event{
		ID:                    eventID,
		Version:               1,
		Name:                  "E",
		Phase:                 EventPhaseQualifying,
		CircuitID:             &existingCircuitID,
		CircuitPointsOverride: &override,
	}, func(got []circuits.TeamEventResult) {
		results = got
	})

	var lookedUp uuid.UUID
	circuitRepo := &mockCircuitRepository{
		GetCircuitFunc: func(ctx context.Context, id uuid.UUID, _ circuits.ReadConsistency) (circuits.Circuit, error) {
			lookedUp = id
			return circuits.Circuit{ID: id, DefaultPoints: circuits.PointsPerPosition{1: 100}}, nil
		},
	}

	patchOverride := circuits.PointsPerPosition{1: 1}
	result, err := UpdateEvent(context.Background(), repo, circuitRepo, eventID, Event{
		Name:                  "E",
		Phase:                 EventPhaseFinalized,
		CircuitID:             &patchCircuitID,
		CircuitPointsOverride: &patchOverride,
	})
	require.NoError(t, err)
	assert.Equal(t, existingCircuitID, lookedUp)
	assert.Equal(t, patchCircuitID, *result.CircuitID)
	require.Len(t, results, 3)
	for _, result := range results {
		assert.Equal(t, existingCircuitID, result.CircuitID)
		require.NotNil(t, result.Placement)
		assert.Equal(t, override[*result.Placement], result.Points)
		assert.Equal(t, circuits.PointsSourceOverride, result.PointsSource)
	}
}

func TestUpdateEventFinalizeWrapsStandingsMismatch(t *testing.T) {
	eventID := uuid.New()
	circuitID := uuid.New()

	repo := finalizeRepoForCircuit(t, eventID, Event{
		ID:        eventID,
		Version:   1,
		Name:      "E",
		Phase:     EventPhaseQualifying,
		CircuitID: &circuitID,
	}, nil)
	circuitRepo := &mockCircuitRepository{
		GetCircuitFunc: func(ctx context.Context, id uuid.UUID, _ circuits.ReadConsistency) (circuits.Circuit, error) {
			return circuits.Circuit{}, fmt.Errorf("lookup: %w", circuits.ErrStandingsEventMismatch)
		},
	}

	_, err := UpdateEvent(context.Background(), repo, circuitRepo, eventID, Event{Name: "E", Phase: EventPhaseFinalized})
	require.Error(t, err)
	assert.ErrorIs(t, err, circuits.ErrStandingsEventMismatch)
	var eventErr *Error
	require.ErrorAs(t, err, &eventErr)
	assert.Equal(t, REASON_FINALIZE_PRECONDITION, eventErr.Reason)
}
