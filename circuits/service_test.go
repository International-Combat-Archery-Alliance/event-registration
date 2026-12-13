package circuits

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockRepository struct {
	createCircuitFunc              func(ctx context.Context, circuit Circuit) error
	getCircuitFunc                 func(ctx context.Context, id uuid.UUID) (Circuit, error)
	listCircuitsFunc               func(ctx context.Context) ([]Circuit, error)
	updateCircuitFunc              func(ctx context.Context, circuit Circuit, expectedVersion int) (Circuit, error)
	addMemberEventFunc             func(ctx context.Context, circuitID uuid.UUID, expectedVersion int, member MemberEvent) (Circuit, error)
	updateMemberEventFunc          func(ctx context.Context, circuitID uuid.UUID, expectedVersion int, member MemberEvent) (Circuit, error)
	removeMemberEventFunc          func(ctx context.Context, circuitID uuid.UUID, expectedVersion int, eventID uuid.UUID) (Circuit, error)
	listMemberCircuitsForEventFunc func(ctx context.Context, eventID uuid.UUID) ([]EventMembership, error)
}

func (m *mockRepository) CreateCircuit(ctx context.Context, circuit Circuit) error {
	return m.createCircuitFunc(ctx, circuit)
}

func (m *mockRepository) GetCircuit(ctx context.Context, id uuid.UUID) (Circuit, error) {
	return m.getCircuitFunc(ctx, id)
}

func (m *mockRepository) ListCircuits(ctx context.Context) ([]Circuit, error) {
	return m.listCircuitsFunc(ctx)
}

func (m *mockRepository) UpdateCircuit(ctx context.Context, circuit Circuit, expectedVersion int) (Circuit, error) {
	return m.updateCircuitFunc(ctx, circuit, expectedVersion)
}

func (m *mockRepository) AddMemberEvent(ctx context.Context, circuitID uuid.UUID, expectedVersion int, member MemberEvent) (Circuit, error) {
	return m.addMemberEventFunc(ctx, circuitID, expectedVersion, member)
}

func (m *mockRepository) UpdateMemberEvent(ctx context.Context, circuitID uuid.UUID, expectedVersion int, member MemberEvent) (Circuit, error) {
	return m.updateMemberEventFunc(ctx, circuitID, expectedVersion, member)
}

func (m *mockRepository) RemoveMemberEvent(ctx context.Context, circuitID uuid.UUID, expectedVersion int, eventID uuid.UUID) (Circuit, error) {
	return m.removeMemberEventFunc(ctx, circuitID, expectedVersion, eventID)
}

func (m *mockRepository) ListMemberCircuitsForEvent(ctx context.Context, eventID uuid.UUID) ([]EventMembership, error) {
	if m.listMemberCircuitsForEventFunc != nil {
		return m.listMemberCircuitsForEventFunc(ctx, eventID)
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
			getCircuitFunc: func(_ context.Context, id uuid.UUID) (Circuit, error) {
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

	t.Run("stale version is a conflict", func(t *testing.T) {
		writeCalled := false
		repo := &mockRepository{
			getCircuitFunc: func(_ context.Context, _ uuid.UUID) (Circuit, error) {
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

func TestMembershipService(t *testing.T) {
	existing := validCircuit()
	existing.Version = 7
	existing.Members = []MemberEvent{
		{EventID: uuid.New(), OrderIndex: 0},
		{EventID: uuid.New(), OrderIndex: 5},
	}
	circuitID := existing.ID
	existingMemberID := existing.Members[1].EventID

	t.Run("add computes the next order index", func(t *testing.T) {
		var written MemberEvent
		var expectedVersion int
		repo := &mockRepository{
			getCircuitFunc: func(_ context.Context, _ uuid.UUID) (Circuit, error) {
				return existing, nil
			},
			addMemberEventFunc: func(_ context.Context, id uuid.UUID, expected int, member MemberEvent) (Circuit, error) {
				assert.Equal(t, circuitID, id)
				expectedVersion = expected
				written = member
				return existing, nil
			},
		}
		eventID := uuid.New()

		_, err := AddMemberEvent(context.Background(), repo, circuitID, eventID, nil)
		require.NoError(t, err)
		assert.Equal(t, 7, expectedVersion)
		assert.Equal(t, eventID, written.EventID)
		assert.Equal(t, 6, written.OrderIndex)
	})

	t.Run("add rejects a duplicate member", func(t *testing.T) {
		repo := &mockRepository{
			getCircuitFunc: func(_ context.Context, _ uuid.UUID) (Circuit, error) {
				return existing, nil
			},
		}

		_, err := AddMemberEvent(context.Background(), repo, circuitID, existingMemberID, nil)
		require.Error(t, err)
		var circuitErr *Error
		require.ErrorAs(t, err, &circuitErr)
		assert.Equal(t, REASON_MEMBER_EVENT_ALREADY_EXISTS, circuitErr.Reason)
	})

	t.Run("add rejects an event already in another circuit", func(t *testing.T) {
		otherCircuitID := uuid.New()
		eventID := uuid.New()
		repo := &mockRepository{
			getCircuitFunc: func(_ context.Context, _ uuid.UUID) (Circuit, error) {
				return existing, nil
			},
			listMemberCircuitsForEventFunc: func(_ context.Context, _ uuid.UUID) ([]EventMembership, error) {
				return []EventMembership{{CircuitID: otherCircuitID}}, nil
			},
		}

		_, err := AddMemberEvent(context.Background(), repo, circuitID, eventID, nil)
		require.Error(t, err)
		var circuitErr *Error
		require.ErrorAs(t, err, &circuitErr)
		assert.Equal(t, REASON_EVENT_ALREADY_IN_CIRCUIT, circuitErr.Reason)
		assert.Contains(t, circuitErr.Message, otherCircuitID.String())
	})

	t.Run("update applies order index and override", func(t *testing.T) {
		var written MemberEvent
		repo := &mockRepository{
			getCircuitFunc: func(_ context.Context, _ uuid.UUID) (Circuit, error) {
				return existing, nil
			},
			updateMemberEventFunc: func(_ context.Context, _ uuid.UUID, _ int, member MemberEvent) (Circuit, error) {
				written = member
				return existing, nil
			},
		}
		orderIndex := 2
		override := PointsPerPosition{1: 10}

		_, err := UpdateMemberEvent(context.Background(), repo, circuitID, existingMemberID, &orderIndex, &override)
		require.NoError(t, err)
		assert.Equal(t, 2, written.OrderIndex)
		require.NotNil(t, written.PointsOverride)
		assert.Equal(t, override, *written.PointsOverride)
	})

	t.Run("update of a missing member is not found", func(t *testing.T) {
		repo := &mockRepository{
			getCircuitFunc: func(_ context.Context, _ uuid.UUID) (Circuit, error) {
				return existing, nil
			},
		}

		_, err := UpdateMemberEvent(context.Background(), repo, circuitID, uuid.New(), nil, nil)
		require.Error(t, err)
		var circuitErr *Error
		require.ErrorAs(t, err, &circuitErr)
		assert.Equal(t, REASON_MEMBER_EVENT_DOES_NOT_EXIST, circuitErr.Reason)
	})

	t.Run("remove deletes an existing member", func(t *testing.T) {
		var removedEventID uuid.UUID
		var expectedVersion int
		repo := &mockRepository{
			getCircuitFunc: func(_ context.Context, _ uuid.UUID) (Circuit, error) {
				return existing, nil
			},
			removeMemberEventFunc: func(_ context.Context, _ uuid.UUID, expected int, eventID uuid.UUID) (Circuit, error) {
				expectedVersion = expected
				removedEventID = eventID
				return existing, nil
			},
		}

		_, err := RemoveMemberEvent(context.Background(), repo, circuitID, existingMemberID)
		require.NoError(t, err)
		assert.Equal(t, existingMemberID, removedEventID)
		assert.Equal(t, 7, expectedVersion)
	})

	t.Run("remove of a missing member is not found", func(t *testing.T) {
		repo := &mockRepository{
			getCircuitFunc: func(_ context.Context, _ uuid.UUID) (Circuit, error) {
				return existing, nil
			},
		}

		_, err := RemoveMemberEvent(context.Background(), repo, circuitID, uuid.New())
		require.Error(t, err)
		var circuitErr *Error
		require.ErrorAs(t, err, &circuitErr)
		assert.Equal(t, REASON_MEMBER_EVENT_DOES_NOT_EXIST, circuitErr.Reason)
	})
}
