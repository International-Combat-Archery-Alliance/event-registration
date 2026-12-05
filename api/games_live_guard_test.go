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

// TestReplaceRefusesLiveQualifyingGames pins the regeneration preflight: a
// replace must refuse before BeginScheduleWrite and before DeleteGames when a
// game in its scope is still live, so an unplayed schedule is never swept out
// from under an in-progress game.
func TestReplaceRefusesLiveQualifyingGames(t *testing.T) {
	newMock := func(eventID uuid.UUID, ids []uuid.UUID, existing []games.Game, granted, deleted, created *bool) *mockDB {
		return &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, ids), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
				return existing, nil
			},
			BeginScheduleWriteFunc: func(ctx context.Context, id uuid.UUID, expectedVersion int) (int, error) {
				*granted = true
				return expectedVersion + 1, nil
			},
			DeleteGamesFunc: func(ctx context.Context, id uuid.UUID, epochVersion int, gameNos []int) error {
				*deleted = true
				return nil
			},
			CreateGamesFunc: func(ctx context.Context, id uuid.UUID, epochVersion int, gameList []games.Game) error {
				*created = true
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
	}

	ids := func() []uuid.UUID {
		return []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	}

	t.Run("round robin refuses any live qualifying game", func(t *testing.T) {
		eventID := uuid.New()
		teamsInField := ids()
		live := scheduledGame(eventID, 2, 1, 2, teamsInField[2], teamsInField[3])
		live.Status = games.GameStatusInProgress
		existing := []games.Game{
			scheduledGame(eventID, 1, 1, 1, teamsInField[0], teamsInField[1]),
			live,
		}

		var granted, deleted, created bool
		mock := newMock(eventID, teamsInField, existing, &granted, &deleted, &created)
		format, replace := ROUNDROBIN, true
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Replace: &replace}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "Game 2 is still live")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, granted, "the refusal must run before the epoch grant")
		assert.False(t, deleted, "the refusal must run before any delete")
		assert.False(t, created)
	})

	t.Run("swiss refuses a live game in the replaced round", func(t *testing.T) {
		eventID := uuid.New()
		teamsInField := ids()
		roundOne := scheduledRound(eventID, 1, 1, teamsInField)
		roundTwo := scheduledRound(eventID, 2, 4, teamsInField)
		roundTwo[0].Status = games.GameStatusInProgress
		existing := append(append([]games.Game{}, roundOne...), roundTwo...)

		var granted, deleted, created bool
		mock := newMock(eventID, teamsInField, existing, &granted, &deleted, &created)
		format, replace, round := SWISS, true, 2
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Replace: &replace, Round: &round}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "Game 4 is still live")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, granted, "the refusal must run before the epoch grant")
		assert.False(t, deleted, "the refusal must run before any delete")
		assert.False(t, created)
	})

	t.Run("swiss ignores a live game outside the replaced round", func(t *testing.T) {
		eventID := uuid.New()
		teamsInField := ids()
		roundOne := scheduledRound(eventID, 1, 1, teamsInField)
		roundOne[0].Status = games.GameStatusInProgress
		roundTwo := scheduledRound(eventID, 2, 4, teamsInField)
		existing := append(append([]games.Game{}, roundOne...), roundTwo...)

		var granted, deleted, created bool
		mock := newMock(eventID, teamsInField, existing, &granted, &deleted, &created)
		format, replace, round := SWISS, true, 2
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Replace: &replace, Round: &round}})
		require.NoError(t, err)
		switch resp.(type) {
		case PostEventsV1EventIdGamesGenerate200JSONResponse:
		default:
			t.Fatalf("a live game in another round must not block the scoped replace: %T", resp)
		}
		assert.True(t, granted)
		assert.True(t, deleted)
		assert.True(t, created)
	})
}
