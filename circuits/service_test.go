package circuits

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockRepository struct {
	createCircuitFunc        func(ctx context.Context, circuit Circuit) error
	getCircuitFunc           func(ctx context.Context, id uuid.UUID, consistency ReadConsistency) (Circuit, error)
	listCircuitsFunc         func(ctx context.Context) ([]Circuit, error)
	updateCircuitFunc        func(ctx context.Context, circuit Circuit, expectedVersion int) (Circuit, error)
	listTeamEventResultsFunc func(ctx context.Context, circuitID uuid.UUID, consistency ReadConsistency) ([]TeamEventResult, error)
}

func (m *mockRepository) CreateCircuit(ctx context.Context, circuit Circuit) error {
	return m.createCircuitFunc(ctx, circuit)
}

func (m *mockRepository) GetCircuit(ctx context.Context, id uuid.UUID, consistency ReadConsistency) (Circuit, error) {
	return m.getCircuitFunc(ctx, id, consistency)
}

func (m *mockRepository) ListCircuits(ctx context.Context) ([]Circuit, error) {
	return m.listCircuitsFunc(ctx)
}

func (m *mockRepository) UpdateCircuit(ctx context.Context, circuit Circuit, expectedVersion int) (Circuit, error) {
	return m.updateCircuitFunc(ctx, circuit, expectedVersion)
}

func (m *mockRepository) ListTeamEventResults(ctx context.Context, circuitID uuid.UUID, consistency ReadConsistency) ([]TeamEventResult, error) {
	if m.listTeamEventResultsFunc != nil {
		return m.listTeamEventResultsFunc(ctx, circuitID, consistency)
	}
	return nil, nil
}

func TestCreateCircuit(t *testing.T) {
	t.Run("assigns identity, version, and default status", func(t *testing.T) {
		var created Circuit
		repo := &mockRepository{
			createCircuitFunc: func(_ context.Context, circuit Circuit) error {
				created = circuit
				return nil
			},
		}
		circuit := validCircuit()
		circuit.ID = uuid.Nil
		circuit.Version = 0
		circuit.Name = "  New England Circuit  "
		circuit.Status = ""

		got, err := CreateCircuit(context.Background(), repo, circuit)
		require.NoError(t, err)
		assert.NotEqual(t, uuid.Nil, got.ID)
		assert.Equal(t, 1, got.Version)
		assert.Equal(t, CircuitStatusPlanned, got.Status)
		assert.Equal(t, "New England Circuit", got.Name)
		assert.Equal(t, got, created)
	})

	t.Run("keeps the image name", func(t *testing.T) {
		var created Circuit
		repo := &mockRepository{
			createCircuitFunc: func(_ context.Context, circuit Circuit) error {
				created = circuit
				return nil
			},
		}
		circuit := validCircuit()
		logo := "circuit-logo.jpg"
		circuit.ImageName = &logo

		got, err := CreateCircuit(context.Background(), repo, circuit)
		require.NoError(t, err)
		assert.Equal(t, &logo, got.ImageName)
		assert.Equal(t, &logo, created.ImageName)
	})

	t.Run("keeps the rules doc link", func(t *testing.T) {
		var created Circuit
		repo := &mockRepository{
			createCircuitFunc: func(_ context.Context, circuit Circuit) error {
				created = circuit
				return nil
			},
		}
		circuit := validCircuit()
		rulesLink := "https://example.com/rules"
		circuit.RulesDocLink = &rulesLink

		got, err := CreateCircuit(context.Background(), repo, circuit)
		require.NoError(t, err)
		assert.Equal(t, &rulesLink, got.RulesDocLink)
		assert.Equal(t, &rulesLink, created.RulesDocLink)
	})

	t.Run("invalid circuit is rejected before writing", func(t *testing.T) {
		called := false
		repo := &mockRepository{
			createCircuitFunc: func(_ context.Context, _ Circuit) error {
				called = true
				return nil
			},
		}
		circuit := validCircuit()
		circuit.DefaultPoints = nil

		_, err := CreateCircuit(context.Background(), repo, circuit)
		require.Error(t, err)
		var circuitErr *Error
		require.ErrorAs(t, err, &circuitErr)
		assert.Equal(t, REASON_INVALID_CIRCUIT, circuitErr.Reason)
		assert.False(t, called)
	})
}

func TestUpdateCircuit(t *testing.T) {
	existing := validCircuit()
	existing.Version = 3
	existingID := existing.ID

	t.Run("applies patch fields and bumps the version", func(t *testing.T) {
		var written Circuit
		var expectedVersion int
		repo := &mockRepository{
			getCircuitFunc: func(_ context.Context, id uuid.UUID, _ ReadConsistency) (Circuit, error) {
				assert.Equal(t, existingID, id)
				return existing, nil
			},
			updateCircuitFunc: func(_ context.Context, circuit Circuit, expected int) (Circuit, error) {
				written = circuit
				expectedVersion = expected
				return circuit, nil
			},
		}
		name := "  Updated Circuit  "
		status := CircuitStatusActive
		points := PointsPerPosition{1: 50, 2: 25}

		got, err := UpdateCircuit(context.Background(), repo, existingID, CircuitUpdate{
			Version:       3,
			Name:          &name,
			Status:        &status,
			DefaultPoints: &points,
		})
		require.NoError(t, err)
		assert.Equal(t, "Updated Circuit", got.Name)
		assert.Equal(t, CircuitStatusActive, got.Status)
		assert.Equal(t, points, got.DefaultPoints)
		assert.Equal(t, 4, got.Version)
		assert.Equal(t, 3, expectedVersion)
		assert.Equal(t, got, written)
	})

	t.Run("sets and clears the image name", func(t *testing.T) {
		oldLogo := "old-logo.jpg"
		newLogo := "new-logo.jpg"
		stored := existing
		stored.ImageName = &oldLogo
		var written Circuit
		repo := &mockRepository{
			getCircuitFunc: func(_ context.Context, _ uuid.UUID, _ ReadConsistency) (Circuit, error) {
				return stored, nil
			},
			updateCircuitFunc: func(_ context.Context, circuit Circuit, _ int) (Circuit, error) {
				written = circuit
				return circuit, nil
			},
		}

		got, err := UpdateCircuit(context.Background(), repo, existingID, CircuitUpdate{Version: 3, ImageName: &newLogo})
		require.NoError(t, err)
		require.NotNil(t, got.ImageName)
		assert.Equal(t, newLogo, *got.ImageName)
		assert.Equal(t, &newLogo, written.ImageName)

		empty := ""
		got, err = UpdateCircuit(context.Background(), repo, existingID, CircuitUpdate{Version: 3, ImageName: &empty})
		require.NoError(t, err)
		assert.Nil(t, got.ImageName)
		assert.Nil(t, written.ImageName)
	})

	t.Run("sets and clears the rules doc link", func(t *testing.T) {
		oldLink := "https://example.com/old-rules"
		newLink := "https://example.com/new-rules"
		stored := existing
		stored.RulesDocLink = &oldLink
		var written Circuit
		repo := &mockRepository{
			getCircuitFunc: func(_ context.Context, _ uuid.UUID, _ ReadConsistency) (Circuit, error) {
				return stored, nil
			},
			updateCircuitFunc: func(_ context.Context, circuit Circuit, _ int) (Circuit, error) {
				written = circuit
				return circuit, nil
			},
		}

		got, err := UpdateCircuit(context.Background(), repo, existingID, CircuitUpdate{Version: 3, RulesDocLink: &newLink})
		require.NoError(t, err)
		require.NotNil(t, got.RulesDocLink)
		assert.Equal(t, newLink, *got.RulesDocLink)
		assert.Equal(t, &newLink, written.RulesDocLink)

		empty := ""
		got, err = UpdateCircuit(context.Background(), repo, existingID, CircuitUpdate{Version: 3, RulesDocLink: &empty})
		require.NoError(t, err)
		assert.Nil(t, got.RulesDocLink)
		assert.Nil(t, written.RulesDocLink)
	})

	t.Run("stale version is a conflict", func(t *testing.T) {
		writeCalled := false
		repo := &mockRepository{
			getCircuitFunc: func(_ context.Context, _ uuid.UUID, _ ReadConsistency) (Circuit, error) {
				return existing, nil
			},
			updateCircuitFunc: func(_ context.Context, _ Circuit, _ int) (Circuit, error) {
				writeCalled = true
				return Circuit{}, nil
			},
		}

		_, err := UpdateCircuit(context.Background(), repo, existingID, CircuitUpdate{Version: 2})
		require.Error(t, err)
		var circuitErr *Error
		require.ErrorAs(t, err, &circuitErr)
		assert.Equal(t, REASON_VERSION_CONFLICT, circuitErr.Reason)
		assert.False(t, writeCalled)
	})
}
