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
// replace must refuse before BeginQualifyingWrite when a game in its scope is
// still live, so the active revision is never superseded under an in-progress
// game.
func TestReplaceRefusesLiveQualifyingGames(t *testing.T) {
	newMock := func(eventID uuid.UUID, ids []uuid.UUID, existing []games.Game, began, staged, committed *bool) *mockDB {
		return &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, ids), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
				return existing, nil
			},
			BeginQualifyingWriteFunc: func(ctx context.Context, id uuid.UUID, expectedVersion int, pending games.PendingQualifyingWrite) error {
				*began = true
				return nil
			},
			StageQualifyingGamesFunc: func(ctx context.Context, id uuid.UUID, pending games.PendingQualifyingWrite, gameList []games.Game) error {
				*staged = true
				return nil
			},
			CommitQualifyingWriteFunc: func(ctx context.Context, id uuid.UUID, pending games.PendingQualifyingWrite) error {
				*committed = true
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

		var began, staged, committed bool
		mock := newMock(eventID, teamsInField, existing, &began, &staged, &committed)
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
		assert.False(t, began, "the refusal must run before the begin")
		assert.False(t, staged, "the refusal must run before any staging")
		assert.False(t, committed, "the refusal must run before commit")
	})

	t.Run("swiss refuses a live game in the replaced round", func(t *testing.T) {
		eventID := uuid.New()
		teamsInField := ids()
		roundOne := scheduledRound(eventID, 1, 1, teamsInField)
		roundTwo := scheduledRound(eventID, 2, 4, teamsInField)
		roundTwo[0].Status = games.GameStatusInProgress
		existing := append(append([]games.Game{}, roundOne...), roundTwo...)

		var began, staged, committed bool
		mock := newMock(eventID, teamsInField, existing, &began, &staged, &committed)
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
		assert.False(t, began, "the refusal must run before the begin")
		assert.False(t, staged, "the refusal must run before any staging")
		assert.False(t, committed, "the refusal must run before commit")
	})

	t.Run("swiss ignores a live game outside the replaced round", func(t *testing.T) {
		eventID := uuid.New()
		teamsInField := ids()
		roundOne := scheduledRound(eventID, 1, 1, teamsInField)
		roundOne[0].Status = games.GameStatusInProgress
		roundTwo := scheduledRound(eventID, 2, 4, teamsInField)
		existing := append(append([]games.Game{}, roundOne...), roundTwo...)

		var began, staged, committed bool
		mock := newMock(eventID, teamsInField, existing, &began, &staged, &committed)
		format, replace, round := SWISS, true, 2
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Replace: &replace, Round: &round}})
		require.NoError(t, err)
		switch resp.(type) {
		case PostEventsV1EventIdGamesGenerate200JSONResponse:
		default:
			t.Fatalf("a live game in another round must not block the scoped replace: %T", resp)
		}
		assert.True(t, began)
		assert.True(t, staged)
		assert.True(t, committed)
	})
}
