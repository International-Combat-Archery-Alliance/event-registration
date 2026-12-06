package events

import (
	"context"
	"testing"

	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func TestUpdateEventPhase(t *testing.T) {
	eventID := uuid.New()

	t.Run("empty phase preserves existing", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Phase: EventPhaseQualifying}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				assert.Equal(t, EventPhaseQualifying, event.Phase)
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E"})
		assert.NoError(t, err)
		assert.Equal(t, EventPhaseQualifying, result.Phase)
	})

	t.Run("empty existing defaults to SETUP", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				// Pre-phase row: no Phase attribute.
				return Event{ID: eventID, Version: 1, Name: "E"}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				assert.Equal(t, EventPhaseSetup, event.Phase)
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E"})
		assert.NoError(t, err)
		assert.Equal(t, EventPhaseSetup, result.Phase)
	})

	t.Run("patch transitions allowed", func(t *testing.T) {
		for _, tc := range []struct {
			from EventPhase
			to   EventPhase
		}{
			{EventPhaseSetup, EventPhaseQualifying},
			{EventPhaseQualifying, EventPhaseFinalized},
			{EventPhasePlayoffs, EventPhaseFinalized},
		} {
			repo := &mockRepository{
				GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
					return Event{ID: eventID, Version: 1, Name: "E", Phase: tc.from}, nil
				},
				ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
					return []games.Game{{EventID: eventID, GameNo: 1, Status: games.GameStatusCompleted}}, nil
				},
				UpdateEventFunc: func(ctx context.Context, event Event) error {
					assert.Equal(t, tc.to, event.Phase)
					return nil
				},
			}

			result, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E", Phase: tc.to})
			assert.NoError(t, err)
			assert.Equal(t, tc.to, result.Phase)
		}
	})

	t.Run("patch cannot enter PLAYOFFS", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Phase: EventPhaseQualifying}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				t.Fatal("UpdateEvent must not run for an invalid phase transition")
				return nil
			},
		}

		_, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E", Phase: EventPhasePlayoffs})
		assert.Error(t, err)
		var eventErr *Error
		assert.ErrorAs(t, err, &eventErr)
		assert.Equal(t, REASON_INVALID_PHASE_TRANSITION, eventErr.Reason)
	})

	t.Run("finalize requires a settled schedule", func(t *testing.T) {
		cases := []struct {
			name    string
			games   []games.Game
			message string
		}{
			{
				name:    "zero games",
				games:   nil,
				message: "no games",
			},
			{
				name: "scheduled game",
				games: []games.Game{
					{EventID: eventID, GameNo: 7, Status: games.GameStatusScheduled},
				},
				message: "game 7 (SCHEDULED)",
			},
			{
				name: "in-progress game",
				games: []games.Game{
					{EventID: eventID, GameNo: 3, Status: games.GameStatusInProgress},
					{EventID: eventID, GameNo: 9, Status: games.GameStatusScheduled},
				},
				message: "2 unresolved game(s): game 3 (IN_PROGRESS), game 9 (SCHEDULED)",
			},
			{
				name: "cancelled playoff game blocks finalize",
				games: []games.Game{
					{EventID: eventID, GameNo: 4, Phase: games.GamePhasePlayoff, Status: games.GameStatusCancelled},
				},
				message: "game 4 (CANCELLED)",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				repo := &mockRepository{
					GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
						return Event{ID: eventID, Version: 1, Name: "E", Phase: EventPhaseQualifying}, nil
					},
					ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
						return tc.games, nil
					},
					UpdateEventFunc: func(ctx context.Context, event Event) error {
						t.Fatal("UpdateEvent must not run when finalize is refused")
						return nil
					},
				}

				_, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E", Phase: EventPhaseFinalized})
				assert.Error(t, err)
				var eventErr *Error
				assert.ErrorAs(t, err, &eventErr)
				assert.Equal(t, REASON_FINALIZE_PRECONDITION, eventErr.Reason)
				assert.Contains(t, eventErr.Message, tc.message)
			})
		}
	})

	t.Run("finalize from playoffs requires a resolved bracket", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Phase: EventPhasePlayoffs}, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return []games.Game{
					{EventID: eventID, GameNo: 1, Phase: games.GamePhaseQualifying, Status: games.GameStatusCompleted},
					{EventID: eventID, GameNo: 2, Phase: games.GamePhasePlayoff, Status: games.GameStatusCompleted},
				}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				assert.Equal(t, EventPhaseFinalized, event.Phase)
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E", Phase: EventPhaseFinalized})
		assert.NoError(t, err)
		assert.Equal(t, EventPhaseFinalized, result.Phase)
	})

	t.Run("backward transitions rejected", func(t *testing.T) {
		for _, tc := range []struct {
			from EventPhase
			to   EventPhase
		}{
			{EventPhaseQualifying, EventPhaseSetup},
			{EventPhasePlayoffs, EventPhaseSetup},
			{EventPhasePlayoffs, EventPhaseQualifying},
			{EventPhaseFinalized, EventPhaseQualifying},
			{EventPhaseFinalized, EventPhasePlayoffs},
		} {
			repo := &mockRepository{
				GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
					return Event{ID: eventID, Version: 1, Name: "E", Phase: tc.from}, nil
				},
			}

			_, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E", Phase: tc.to})
			assert.Error(t, err)
			var eventErr *Error
			assert.ErrorAs(t, err, &eventErr)
			assert.Equal(t, REASON_INVALID_PHASE_TRANSITION, eventErr.Reason)
		}
	})

	t.Run("invalid phase rejected", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Phase: EventPhaseSetup}, nil
			},
		}

		_, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E", Phase: EventPhase("BOGUS")})
		assert.Error(t, err)
		var eventErr *Error
		assert.ErrorAs(t, err, &eventErr)
		assert.Equal(t, REASON_INVALID_EVENT_PHASE, eventErr.Reason)
	})
}
