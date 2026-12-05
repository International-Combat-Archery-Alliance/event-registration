package api

import (
	"context"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManualGameSidesMustBeConfirmedParticipants(t *testing.T) {
	t.Run("create refuses a non-confirmed side", func(t *testing.T) {
		eventID := uuid.New()
		a, b := uuid.New(), uuid.New()
		var created bool
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
				return nil, nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
				return []teams.Participation{
					{EventID: eventID, TeamID: a, Status: teams.ParticipationStatusConfirmed, Version: 1},
					{EventID: eventID, TeamID: b, Status: teams.ParticipationStatusRegistered, Version: 1},
				}, nil
			},
			CreateScheduledGameFunc: func(ctx context.Context, id uuid.UUID, expectedVersion int, game games.Game) error {
				created = true
				return nil
			},
		}

		body := &CreateGameRequest{
			Round: 1, Seq: 1,
			SideA: GameSideInput{TeamId: &a},
			SideB: GameSideInput{TeamId: &b},
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGames(gamesCtx(),
			PostEventsV1EventIdGamesRequestObject{EventId: eventID, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGames400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
			assert.Contains(t, r.Message, "not a CONFIRMED participant")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, created)
	})

	t.Run("edit refuses a non-confirmed side", func(t *testing.T) {
		eventID := uuid.New()
		a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
		stored := scheduledGame(eventID, 3, 1, 1, a, b)
		var written bool
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, id uuid.UUID, gameNo int) (games.Game, error) {
				return stored, nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
				return []teams.Participation{
					{EventID: eventID, TeamID: c, Status: teams.ParticipationStatusConfirmed, Version: 1},
					{EventID: eventID, TeamID: d, Status: teams.ParticipationStatusWithdrawn, Version: 1},
				}, nil
			},
			UpdateGameScheduleCheckedFunc: func(ctx context.Context, id uuid.UUID, expectedVersion int, storedGame, updated games.Game) error {
				written = true
				return nil
			},
		}

		body := &GameScheduleRequest{
			Round: 1, Seq: 2,
			SideA:   GameSideInput{TeamId: &c},
			SideB:   GameSideInput{TeamId: &d},
			Version: 1,
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNo400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
			assert.Contains(t, r.Message, "not a CONFIRMED participant")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, written)
	})
}
