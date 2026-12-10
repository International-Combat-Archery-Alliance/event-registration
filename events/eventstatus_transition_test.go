package events

import (
	"context"
	"testing"

	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func TestUpdateEventStatus(t *testing.T) {
	eventID := uuid.New()

	t.Run("empty status preserves existing", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Status: EventStatusInProgress}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				assert.Equal(t, EventStatusInProgress, event.Status)
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E"})
		assert.NoError(t, err)
		assert.Equal(t, EventStatusInProgress, result.Status)
	})

	t.Run("empty existing defaults to OPENED", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				// Pre-status row: no Status attribute.
				return Event{ID: eventID, Version: 1, Name: "E"}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				assert.Equal(t, EventStatusOpened, event.Status)
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E"})
		assert.NoError(t, err)
		assert.Equal(t, EventStatusOpened, result.Status)
	})

	t.Run("forward transitions allowed", func(t *testing.T) {
		for _, tc := range []struct {
			from EventStatus
			to   EventStatus
		}{
			{EventStatusOpened, EventStatusInProgress},
			{EventStatusOpened, EventStatusFinalized},
			{EventStatusInProgress, EventStatusFinalized},
		} {
			repo := &mockRepository{
				GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
					return Event{ID: eventID, Version: 1, Name: "E", Status: tc.from}, nil
				},
				ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
					return []games.Game{{EventID: eventID, GameNo: 1, Status: games.GameStatusCompleted}}, nil
				},
				UpdateEventFunc: func(ctx context.Context, event Event) error {
					assert.Equal(t, tc.to, event.Status)
					return nil
				},
			}

			result, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E", Status: tc.to})
			assert.NoError(t, err)
			assert.Equal(t, tc.to, result.Status)
		}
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
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				repo := &mockRepository{
					GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
						return Event{ID: eventID, Version: 1, Name: "E", Status: EventStatusInProgress}, nil
					},
					ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
						return tc.games, nil
					},
					UpdateEventFunc: func(ctx context.Context, event Event) error {
						t.Fatal("UpdateEvent must not run when finalize is refused")
						return nil
					},
				}

				_, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E", Status: EventStatusFinalized})
				assert.Error(t, err)
				var eventErr *Error
				assert.ErrorAs(t, err, &eventErr)
				assert.Equal(t, REASON_FINALIZE_PRECONDITION, eventErr.Reason)
				assert.Contains(t, eventErr.Message, tc.message)
			})
		}
	})

	t.Run("re-patching an already FINALIZED event does not re-check games", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Status: EventStatusFinalized}, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				t.Fatal("an already-FINALIZED event must not load games")
				return nil, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error { return nil },
		}

		result, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E", Status: EventStatusFinalized})
		assert.NoError(t, err)
		assert.Equal(t, EventStatusFinalized, result.Status)
	})

	t.Run("backward transitions rejected", func(t *testing.T) {
		for _, tc := range []struct {
			from EventStatus
			to   EventStatus
		}{
			{EventStatusInProgress, EventStatusOpened},
			{EventStatusFinalized, EventStatusOpened},
			{EventStatusFinalized, EventStatusInProgress},
		} {
			repo := &mockRepository{
				GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
					return Event{ID: eventID, Version: 1, Name: "E", Status: tc.from}, nil
				},
				UpdateEventFunc: func(ctx context.Context, event Event) error {
					t.Fatalf("UpdateEvent should not be called for %s -> %s", tc.from, tc.to)
					return nil
				},
			}

			_, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E", Status: tc.to})
			assert.Error(t, err)
			var eventErr *Error
			assert.ErrorAs(t, err, &eventErr)
			assert.Equal(t, REASON_INVALID_STATUS_TRANSITION, eventErr.Reason)
		}
	})

	t.Run("invalid status value rejected", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Status: EventStatusOpened}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				t.Fatal("UpdateEvent should not be called for invalid status")
				return nil
			},
		}

		_, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E", Status: EventStatus("BOGUS")})
		assert.Error(t, err)
		var eventErr *Error
		assert.ErrorAs(t, err, &eventErr)
		assert.Equal(t, REASON_INVALID_EVENT_STATUS, eventErr.Reason)
	})

	t.Run("corrupt existing status rejected", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Status: EventStatus("BOGUS")}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				t.Fatal("UpdateEvent should not be called for corrupt existing status")
				return nil
			},
		}

		_, err := UpdateEvent(context.Background(), repo, eventID, Event{Name: "E"})
		assert.Error(t, err)
		var eventErr *Error
		assert.ErrorAs(t, err, &eventErr)
		assert.Equal(t, REASON_INVALID_EVENT_STATUS, eventErr.Reason)
	})
}
