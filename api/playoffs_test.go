package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func completedQualifyingGame(eventID uuid.UUID, gameNo, round, seq int, a, b uuid.UUID, scoreA, scoreB int) games.Game {
	g := scheduledGame(eventID, gameNo, round, seq, a, b)
	g.Status = games.GameStatusCompleted
	g.ScoreA, g.ScoreB = ptrInt(scoreA), ptrInt(scoreB)
	return g
}

func playoffGameAt(t *testing.T, bracket []games.Game, round, seq int) games.Game {
	t.Helper()
	for _, g := range bracket {
		if g.Round == round && g.Seq == seq {
			return g
		}
	}
	t.Fatalf("playoff game round=%d seq=%d not found", round, seq)
	return games.Game{}
}

func TestPlayoffsGenerateHappyPath(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	existing := []games.Game{
		completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5),
		completedQualifyingGame(eventID, 2, 1, 2, teamIDs[2], teamIDs[3], 10, 5),
	}

	var reserved int
	var created []games.Game
	deleteCalled := false
	playoffGranted, scheduleGranted := false, false
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return existing, nil
		},
		DeleteGamesFunc: func(ctx context.Context, eventID uuid.UUID, epochVersion int, gameNos []int) error {
			deleteCalled = true
			return nil
		},
		BeginPlayoffWriteFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int) (int, error) {
			playoffGranted = true
			return expectedVersion + 1, nil
		},
		BeginScheduleWriteFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int) (int, error) {
			scheduleGranted = true
			return expectedVersion + 1, nil
		},
		ReserveGameNumbersFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, lastGameNo int) (int, error) {
			reserved = lastGameNo
			return expectedVersion + 1, nil
		},
		CreateGamesFunc: func(ctx context.Context, eventID uuid.UUID, epochVersion int, gameList []games.Game) error {
			created = gameList
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}

	targetScore, timeLimitSeconds := 5, 900
	matchFormat := &MatchFormat{TargetScore: &targetScore, TimeLimitSeconds: &timeLimitSeconds}
	resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
		PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION, MatchFormat: matchFormat}})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1EventIdPlayoffsGenerate200JSONResponse:
		require.Len(t, r.Games, 4, "four seeds make two semifinals, a final, and a third-place game")
		withWinnerEdge := 0
		for _, g := range r.Games {
			assert.Equal(t, PLAYOFF, g.Phase)
			if g.NextGameId != nil {
				withWinnerEdge++
			}
			require.NotNil(t, g.MatchFormat)
			assert.Equal(t, targetScore, *g.MatchFormat.TargetScore)
			assert.Equal(t, timeLimitSeconds, *g.MatchFormat.TimeLimitSeconds)
		}
		assert.Equal(t, 2, withWinnerEdge, "both semifinals feed the final")
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}

	assert.False(t, deleteCalled, "no playoff rows existed to sweep")
	assert.True(t, playoffGranted, "bracket generation takes the playoff epoch")
	assert.False(t, scheduleGranted, "a bracket generation must not take a qualifying schedule epoch")
	require.Len(t, created, 4)
	assert.Equal(t, 6, reserved, "the high-water mark moves past every minted number")
	for i, g := range created {
		assert.Equal(t, i+3, g.GameNo, "numbers mint from one past the existing high-water mark")
		assert.Equal(t, games.GamePhasePlayoff, g.Phase)
		require.NotNil(t, g.MatchFormat)
		assert.Equal(t, targetScore, *g.MatchFormat.TargetScore)
	}
}

func TestPlayoffsGenerateSeedsFromPostMarkerConsistentRead(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}

	// The consistent read's standings: A beats B and C, B beats C, so the
	// seed order is A(1), B(2), C(3). A stale pre-marker read would see
	// every game unresolved (no seeds at all).
	fresh := []games.Game{
		completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5),
		completedQualifyingGame(eventID, 2, 1, 2, teamIDs[0], teamIDs[2], 10, 5),
		completedQualifyingGame(eventID, 3, 2, 1, teamIDs[1], teamIDs[2], 10, 5),
	}
	// The eventual pre-flight read sees the opposite order. It is only used
	// for fast refusal; the bracket must be built from the fresh consistent
	// snapshot taken after the marker.
	stale := []games.Game{
		completedQualifyingGame(eventID, 10, 1, 1, teamIDs[2], teamIDs[0], 10, 5),
		completedQualifyingGame(eventID, 11, 1, 2, teamIDs[2], teamIDs[1], 10, 5),
		completedQualifyingGame(eventID, 12, 2, 1, teamIDs[1], teamIDs[0], 10, 5),
	}

	var calls []string
	var created []games.Game
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			calls = append(calls, "participations-eventual")
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListParticipationsForEventConsistentFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			calls = append(calls, "participations")
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			calls = append(calls, "games-eventual")
			return stale, nil
		},
		ListGamesForEventConsistentFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			calls = append(calls, "games-consistent")
			return fresh, nil
		},
		BeginPlayoffWriteFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int) (int, error) {
			calls = append(calls, "marker")
			return expectedVersion + 1, nil
		},
		ReserveGameNumbersFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, lastGameNo int) (int, error) {
			return expectedVersion + 1, nil
		},
		CreateGamesFunc: func(ctx context.Context, eventID uuid.UUID, epochVersion int, gameList []games.Game) error {
			created = gameList
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
		PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1EventIdPlayoffsGenerate200JSONResponse:
		require.Len(t, r.Games, 3, "three seeds: bye game, semifinal, final")
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}

	require.Len(t, created, 3)
	// Seed 1 is A, so A gets the bye row and B(2) v C(3) is the real
	// round-one game.
	bye := playoffGameAt(t, created, 1, 1)
	assert.Equal(t, games.GameStatusBye, bye.Status)
	require.NotNil(t, bye.SideA.TeamID)
	assert.Equal(t, teamIDs[0], *bye.SideA.TeamID)
	semi := playoffGameAt(t, created, 1, 2)
	require.NotNil(t, semi.SideA.TeamID)
	require.NotNil(t, semi.SideB.TeamID)
	assert.Equal(t, teamIDs[1], *semi.SideA.TeamID)
	assert.Equal(t, teamIDs[2], *semi.SideB.TeamID)

	// The marker epoch is granted AFTER the cheap pre-flight validation but
	// BEFORE the authoritative consistent snapshot. The eventual read is only
	// for fast refusal; the bracket seeds come from the consistent read.
	markerIndex, consistentIndex := -1, -1
	for i, call := range calls {
		switch call {
		case "marker":
			if markerIndex == -1 {
				markerIndex = i
			}
		case "games-consistent":
			if consistentIndex == -1 {
				consistentIndex = i
			}
		}
	}
	require.NotEqual(t, -1, markerIndex, "the playoff marker must be taken")
	require.NotEqual(t, -1, consistentIndex, "the authoritative snapshot must be consistent")
	assert.Less(t, markerIndex, consistentIndex, "the marker must precede the consistent seed snapshot")
	assert.Contains(t, calls, "games-eventual", "the pre-flight read guards against a refused generate taking the marker")
}

func TestPlayoffsGenerateRejections(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}

	baseMock := func(status events.EventStatus, existing []games.Game) *mockDB {
		return &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, status, -time.Hour), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, teamIDs), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return existing, nil
			},
			GetTeamFunc: testTeamNames(),
		}
	}

	t.Run("double elimination is unsupported", func(t *testing.T) {
		mock := baseMock(events.EventStatusInProgress, nil)
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
			PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: DOUBLEELIMINATION}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdPlayoffsGenerate400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
			assert.Contains(t, r.Message, "SINGLE_ELIMINATION")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("numTeams out of range is a bad request", func(t *testing.T) {
		mock := baseMock(events.EventStatusInProgress, nil)
		tooFew := 2
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
			PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION, NumTeams: &tooFew}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdPlayoffsGenerate400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
			assert.Contains(t, r.Message, "numTeams")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("fewer than three qualified teams conflicts", func(t *testing.T) {
		two := teamIDs[:2]
		existing := []games.Game{completedQualifyingGame(eventID, 1, 1, 1, two[0], two[1], 10, 5)}
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, two), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return existing, nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
			PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdPlayoffsGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "Not enough qualified teams")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("a result refuses regeneration", func(t *testing.T) {
		result := completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5)
		result.Phase = games.GamePhasePlayoff
		mock := baseMock(events.EventStatusInProgress, []games.Game{result})
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
			PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdPlayoffsGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "results")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("event must be in progress", func(t *testing.T) {
		mock := baseMock(events.EventStatusOpened, nil)
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
			PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdPlayoffsGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "IN_PROGRESS")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("an existing bracket locks qualifying generation", func(t *testing.T) {
		bracketGame := scheduledGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1])
		bracketGame.Phase = games.GamePhasePlayoff
		mock := baseMock(events.EventStatusInProgress, []games.Game{bracketGame})
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: ROUNDROBIN}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "locked")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestPlayoffsGenerateRefusesUnresolvedQualifying(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	pending := scheduledGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1])

	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return []games.Game{pending}, nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
		PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1EventIdPlayoffsGenerate409JSONResponse:
		assert.Equal(t, Conflict, r.Code)
		assert.Contains(t, r.Message, "Resolve all qualifying games")
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestPlayoffsGenerateRequiresNumTeamsOverSixteen(t *testing.T) {
	eventID := uuid.New()
	teamIDs := make([]uuid.UUID, 17)
	for i := range teamIDs {
		teamIDs[i] = uuid.New()
	}
	// Give every team a counted qualifying game so none is DNS.
	var qualifying []games.Game
	for i := 0; i < 16; i++ {
		qualifying = append(qualifying, completedQualifyingGame(eventID, i+1, 1, i+1, teamIDs[i], teamIDs[16], 10, 5))
	}

	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return qualifying, nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
		PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1EventIdPlayoffsGenerate409JSONResponse:
		assert.Equal(t, Conflict, r.Code)
		assert.Contains(t, r.Message, "specify numTeams")
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestQualifyingWriteLockedByBracket(t *testing.T) {
	eventID := uuid.New()
	a, b := uuid.New(), uuid.New()
	qualifying := scheduledGame(eventID, 1, 1, 1, a, b)
	bracketGame := scheduledGame(eventID, 2, 1, 1, a, b)
	bracketGame.Phase = games.GamePhasePlayoff

	lockedMock := func() *mockDB {
		return &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return qualifying, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return []games.Game{qualifying, bracketGame}, nil
			},
			GetTeamFunc: testTeamNames(),
		}
	}

	t.Run("create", func(t *testing.T) {
		written := false
		mock := lockedMock()
		mock.CreateScheduledGameFunc = func(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
			written = true
			return nil
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGames(gamesCtx(),
			PostEventsV1EventIdGamesRequestObject{EventId: eventID, Body: &CreateGameRequest{
				Round: 2, Seq: 1,
				SideA: GameSideInput{TeamId: &a},
				SideB: GameSideInput{TeamId: &b},
			}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGames409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "locked")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, written)
	})

	t.Run("schedule edit", func(t *testing.T) {
		written := false
		mock := lockedMock()
		mock.UpdateGameScheduleCheckedFunc = func(ctx context.Context, eventID uuid.UUID, expectedVersion int, stored, updated games.Game) error {
			written = true
			return nil
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: qualifying.GameNo, Body: &GameScheduleRequest{
				Round: 1, Seq: 2,
				SideA:   GameSideInput{TeamId: &a},
				SideB:   GameSideInput{TeamId: &b},
				Version: qualifying.Version,
			}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNo409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "locked")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, written)
	})

	t.Run("delete", func(t *testing.T) {
		deleted := false
		mock := lockedMock()
		mock.DeleteScheduledGameFunc = func(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
			deleted = true
			return nil
		}
		resp, err := gamesTestAPI(mock).DeleteEventsV1EventIdGamesGameNo(gamesCtx(),
			DeleteEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: qualifying.GameNo})
		require.NoError(t, err)
		switch r := resp.(type) {
		case DeleteEventsV1EventIdGamesGameNo409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "locked")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, deleted)
	})
}

type advancingCall struct {
	game      games.Game
	advances  []games.ResultAdvancement
	champion  games.ChampionChange
	wasCalled bool
}

func captureAdvancing(mock *mockDB, call *advancingCall) {
	mock.UpdateGameResultAdvancingFunc = func(ctx context.Context, eventID uuid.UUID, game games.Game, advances []games.ResultAdvancement, champion games.ChampionChange) error {
		call.wasCalled = true
		call.game = game
		call.advances = advances
		call.champion = champion
		return nil
	}
}

func fourTeamBracket(t *testing.T, eventID uuid.UUID) ([]games.Game, []uuid.UUID) {
	t.Helper()
	seeds := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	bracket, err := games.GenerateSingleElimination(eventID, seeds)
	require.NoError(t, err)
	for i := range bracket {
		bracket[i].GameNo = i + 1
	}
	return bracket, seeds
}

func TestPlayoffResultAdvancesSlots(t *testing.T) {
	eventID := uuid.New()
	bracket, _ := fourTeamBracket(t, eventID)
	semi := playoffGameAt(t, bracket, 1, 1)

	var call advancingCall
	mock := &mockDB{
		GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
			return semi, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return bracket, nil
		},
		GetTeamFunc: testTeamNames(),
	}
	captureAdvancing(mock, &call)

	resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
		PutEventsV1EventIdGamesGameNoResultRequestObject{
			EventId: eventID,
			GameNo:  semi.GameNo,
			Body:    &GameResultRequest{Status: GameStatusCOMPLETED, ScoreA: ptrInt(10), ScoreB: ptrInt(5), Version: semi.Version},
		})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
		assert.Equal(t, GameStatusCOMPLETED, r.Game.Status)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}

	require.True(t, call.wasCalled)
	assert.Equal(t, games.GameStatusCompleted, call.game.Status)

	require.Len(t, call.advances, 2, "a semifinal advances both its winner and its loser")
	winner := *semi.SideA.TeamID
	loser := *semi.SideB.TeamID

	winnerFill := call.advances[0]
	assert.Equal(t, *semi.NextGameID, winnerFill.TargetID)
	assert.Equal(t, *semi.NextGameSlot, winnerFill.Slot)
	assert.Equal(t, winner, winnerFill.TeamID)
	assert.Equal(t, winner, *winnerFill.Target.SideA.TeamID)
	assert.Equal(t, winnerFill.Target.Version, winnerFill.TargetVersion)
	assert.Nil(t, winnerFill.Target.SideB.TeamID)

	loserFill := call.advances[1]
	assert.Equal(t, *semi.LoserNextGameID, loserFill.TargetID)
	assert.Equal(t, *semi.LoserNextGameSlot, loserFill.Slot)
	assert.Equal(t, loser, loserFill.TeamID)
	assert.Equal(t, loser, *loserFill.Target.SideA.TeamID)

	assert.Nil(t, call.champion.Set)
	assert.False(t, call.champion.Clear)
}

func TestPlayoffResultInProgressHasNoAdvancement(t *testing.T) {
	eventID := uuid.New()
	bracket, _ := fourTeamBracket(t, eventID)
	semi := playoffGameAt(t, bracket, 1, 1)

	var call advancingCall
	listed := false
	mock := &mockDB{
		GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
			return semi, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			listed = true
			return bracket, nil
		},
		GetTeamFunc: testTeamNames(),
	}
	captureAdvancing(mock, &call)

	resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
		PutEventsV1EventIdGamesGameNoResultRequestObject{
			EventId: eventID,
			GameNo:  semi.GameNo,
			Body:    &GameResultRequest{Status: GameStatusINPROGRESS, ScoreA: ptrInt(3), ScoreB: ptrInt(2), Version: semi.Version},
		})
	require.NoError(t, err)
	switch resp.(type) {
	case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}

	require.True(t, call.wasCalled)
	assert.Empty(t, call.advances)
	assert.Nil(t, call.champion.Set)
	assert.False(t, call.champion.Clear)
	// The handler reads the bracket to discover (and retract) any slot this
	// game previously auto-filled; an in-progress game itself never advances.
	assert.True(t, listed)
}

// apiAdvancingFixture builds a four-team bracket whose first semifinal has
// already advanced its winner and loser into the final and third-place game,
// with provenance recorded on both target sides.
func apiAdvancingFixture(t *testing.T, eventID uuid.UUID) (bracket []games.Game, semi games.Game, seeds []uuid.UUID) {
	t.Helper()
	bracket, seeds = fourTeamBracket(t, eventID)
	semi = playoffGameAt(t, bracket, 1, 1)
	winner := *semi.SideA.TeamID
	loser := *semi.SideB.TeamID
	semi.Status = games.GameStatusCompleted
	semi.ScoreA, semi.ScoreB = ptrInt(10), ptrInt(4)
	semi.Version = 2

	for i := range bracket {
		switch bracket[i].ID {
		case *semi.NextGameID:
			bracket[i].SideA = games.Side{TeamID: &winner, AdvancedFrom: &semi.ID}
		case *semi.LoserNextGameID:
			bracket[i].SideA = games.Side{TeamID: &loser, AdvancedFrom: &semi.ID}
		}
	}
	return bracket, semi, seeds
}

func TestPlayoffResultCorrectionAndRetraction(t *testing.T) {
	eventID := uuid.New()

	t.Run("a corrected result refills the downstream slots", func(t *testing.T) {
		bracket, semi, _ := apiAdvancingFixture(t, eventID)
		winner, loser := *semi.SideA.TeamID, *semi.SideB.TeamID

		var call advancingCall
		mock := &mockDB{
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return semi, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return bracket, nil
			},
			GetTeamFunc: testTeamNames(),
		}
		captureAdvancing(mock, &call)

		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{
				EventId: eventID,
				GameNo:  semi.GameNo,
				Body:    &GameResultRequest{Status: GameStatusCOMPLETED, ScoreA: ptrInt(4), ScoreB: ptrInt(10), Version: semi.Version},
			})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}

		require.Len(t, call.advances, 2)
		assert.Equal(t, *semi.NextGameID, call.advances[0].TargetID)
		assert.Equal(t, loser, call.advances[0].TeamID, "the corrected winner fills the final")
		require.NotNil(t, call.advances[0].Target.SideA.TeamID)
		assert.Equal(t, loser, *call.advances[0].Target.SideA.TeamID)
		require.NotNil(t, call.advances[0].Target.SideA.AdvancedFrom)
		assert.Equal(t, semi.ID, *call.advances[0].Target.SideA.AdvancedFrom)

		assert.Equal(t, *semi.LoserNextGameID, call.advances[1].TargetID)
		assert.Equal(t, winner, call.advances[1].TeamID, "the corrected loser fills the third-place game")
	})

	t.Run("retracting a result clears the downstream slots", func(t *testing.T) {
		bracket, semi, _ := apiAdvancingFixture(t, eventID)

		var call advancingCall
		mock := &mockDB{
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return semi, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return bracket, nil
			},
			GetTeamFunc: testTeamNames(),
		}
		captureAdvancing(mock, &call)

		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{
				EventId: eventID,
				GameNo:  semi.GameNo,
				Body:    &GameResultRequest{Status: GameStatusSCHEDULED, Version: semi.Version},
			})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}

		require.Len(t, call.advances, 2)
		for _, advance := range call.advances {
			assert.Equal(t, uuid.Nil, advance.TeamID, "a clear carries no advancing team")
			assert.Nil(t, advance.Target.SideA.TeamID)
			assert.Nil(t, advance.Target.SideA.AdvancedFrom)
		}
	})

	t.Run("an admin override survives a correction", func(t *testing.T) {
		bracket, semi, _ := apiAdvancingFixture(t, eventID)
		adminTeam := uuid.New()
		for i := range bracket {
			if bracket[i].ID == *semi.NextGameID {
				bracket[i].SideA = games.Side{TeamID: &adminTeam}
			}
		}

		var call advancingCall
		mock := &mockDB{
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return semi, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return bracket, nil
			},
			GetTeamFunc: testTeamNames(),
		}
		captureAdvancing(mock, &call)

		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{
				EventId: eventID,
				GameNo:  semi.GameNo,
				Body:    &GameResultRequest{Status: GameStatusCOMPLETED, ScoreA: ptrInt(4), ScoreB: ptrInt(10), Version: semi.Version},
			})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}

		require.Len(t, call.advances, 1, "only the third-place slot is this game's own fill")
		assert.Equal(t, *semi.LoserNextGameID, call.advances[0].TargetID)
	})
}

func TestPlayoffFinalChampionSetAndClear(t *testing.T) {
	eventID := uuid.New()

	t.Run("completed final sets the champion", func(t *testing.T) {
		bracket, seeds := fourTeamBracket(t, eventID)
		final := playoffGameAt(t, bracket, 2, 1)
		final.SideA = games.Side{TeamID: &seeds[0]}
		final.SideB = games.Side{TeamID: &seeds[1]}

		var call advancingCall
		mock := &mockDB{
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return final, nil
			},
			GetTeamFunc: testTeamNames(),
		}
		captureAdvancing(mock, &call)

		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{
				EventId: eventID,
				GameNo:  final.GameNo,
				Body:    &GameResultRequest{Status: GameStatusCOMPLETED, ScoreA: ptrInt(11), ScoreB: ptrInt(4), Version: final.Version},
			})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		require.NotNil(t, call.champion.Set)
		assert.Equal(t, *final.SideA.TeamID, *call.champion.Set)
		assert.False(t, call.champion.Clear)
		assert.Empty(t, call.advances)
	})

	t.Run("retracting a final result clears the champion", func(t *testing.T) {
		bracket, seeds := fourTeamBracket(t, eventID)
		final := playoffGameAt(t, bracket, 2, 1)
		final.SideA = games.Side{TeamID: &seeds[0]}
		final.SideB = games.Side{TeamID: &seeds[1]}
		final.Status = games.GameStatusCompleted
		final.ScoreA, final.ScoreB = ptrInt(11), ptrInt(4)

		var call advancingCall
		mock := &mockDB{
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return final, nil
			},
			GetTeamFunc: testTeamNames(),
		}
		captureAdvancing(mock, &call)

		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{
				EventId: eventID,
				GameNo:  final.GameNo,
				Body:    &GameResultRequest{Status: GameStatusSCHEDULED, Version: final.Version},
			})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Nil(t, call.champion.Set)
		assert.True(t, call.champion.Clear)
	})
}

func TestQualifyingResultLockedByBracket(t *testing.T) {
	eventID := uuid.New()
	a, b := uuid.New(), uuid.New()
	stored := scheduledGame(eventID, 1, 1, 1, a, b)

	playoff := scheduledGame(eventID, 2, 1, 1, a, b)
	playoff.Phase = games.GamePhasePlayoff

	checked := false
	mock := &mockDB{
		GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
			return stored, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return []games.Game{stored, playoff}, nil
		},
		UpdateGameCheckedFunc: func(ctx context.Context, eventID uuid.UUID, game games.Game) error {
			checked = true
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
		PutEventsV1EventIdGamesGameNoResultRequestObject{
			EventId: eventID,
			GameNo:  stored.GameNo,
			Body:    &GameResultRequest{Status: GameStatusSCHEDULED, Version: stored.Version},
		})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PutEventsV1EventIdGamesGameNoResult409JSONResponse:
		assert.Equal(t, Conflict, r.Code)
		assert.Contains(t, r.Message, "locked")
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	assert.False(t, checked)
}

func TestQualifyingResultWithoutBracketUsesCheckedUpdate(t *testing.T) {
	eventID := uuid.New()
	a, b := uuid.New(), uuid.New()
	stored := scheduledGame(eventID, 1, 1, 1, a, b)

	checked := false
	advancing := false
	mock := &mockDB{
		GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
			return stored, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return []games.Game{stored}, nil
		},
		UpdateGameCheckedFunc: func(ctx context.Context, eventID uuid.UUID, game games.Game) error {
			checked = true
			return nil
		},
		UpdateGameResultAdvancingFunc: func(ctx context.Context, eventID uuid.UUID, game games.Game, advances []games.ResultAdvancement, champion games.ChampionChange) error {
			advancing = true
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
		PutEventsV1EventIdGamesGameNoResultRequestObject{
			EventId: eventID,
			GameNo:  stored.GameNo,
			Body:    &GameResultRequest{Status: GameStatusSCHEDULED, Version: stored.Version},
		})
	require.NoError(t, err)
	switch resp.(type) {
	case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	assert.True(t, checked)
	assert.False(t, advancing)
}

func resolvedFourTeamBracket(t *testing.T, eventID uuid.UUID) ([]games.Game, []uuid.UUID) {
	t.Helper()
	bracket, seeds := fourTeamBracket(t, eventID)

	semi1 := playoffGameAt(t, bracket, 1, 1)
	semi2 := playoffGameAt(t, bracket, 1, 2)
	final := playoffGameAt(t, bracket, 2, 1)
	third := playoffGameAt(t, bracket, 3, 1)

	for i := range bracket {
		switch bracket[i].ID {
		case semi1.ID:
			bracket[i].Status = games.GameStatusCompleted
			bracket[i].SideA = games.Side{TeamID: &seeds[0]}
			bracket[i].SideB = games.Side{TeamID: &seeds[3]}
			bracket[i].ScoreA, bracket[i].ScoreB = ptrInt(10), ptrInt(4)
		case semi2.ID:
			bracket[i].Status = games.GameStatusCompleted
			bracket[i].SideA = games.Side{TeamID: &seeds[1]}
			bracket[i].SideB = games.Side{TeamID: &seeds[2]}
			bracket[i].ScoreA, bracket[i].ScoreB = ptrInt(10), ptrInt(5)
		case final.ID:
			bracket[i].Status = games.GameStatusCompleted
			bracket[i].SideA = games.Side{TeamID: &seeds[0]}
			bracket[i].SideB = games.Side{TeamID: &seeds[1]}
			bracket[i].ScoreA, bracket[i].ScoreB = ptrInt(10), ptrInt(6)
		case third.ID:
			bracket[i].Status = games.GameStatusCompleted
			bracket[i].SideA = games.Side{TeamID: &seeds[3]}
			bracket[i].SideB = games.Side{TeamID: &seeds[2]}
			bracket[i].ScoreA, bracket[i].ScoreB = ptrInt(10), ptrInt(7)
		}
	}
	return bracket, seeds
}

func TestGetBracketResolved(t *testing.T) {
	eventID := uuid.New()
	bracket, seeds := resolvedFourTeamBracket(t, eventID)
	qualifying := []games.Game{
		completedQualifyingGame(eventID, 1, 1, 1, seeds[0], seeds[1], 10, 5),
		completedQualifyingGame(eventID, 2, 1, 2, seeds[2], seeds[3], 10, 5),
	}
	all := append(append([]games.Game{}, bracket...), qualifying...)

	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return all, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, seeds), nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracket(gamesCtx(), GetEventsV1EventIdBracketRequestObject{EventId: eventID})
	require.NoError(t, err)
	switch r := resp.(type) {
	case GetEventsV1EventIdBracket200JSONResponse:
		require.Len(t, r.Games, 4)
		require.NotNil(t, r.ChampionTeamId)
		assert.Equal(t, seeds[0], *r.ChampionTeamId, "the event mirror is nil, so the final decides")
		require.Len(t, r.Placement, 4)
		assert.Equal(t, seeds[0], r.Placement[0].TeamId)
		assert.Equal(t, 1, r.Placement[0].Placement)
		assert.Equal(t, seeds[1], r.Placement[1].TeamId)
		assert.Equal(t, 2, r.Placement[1].Placement)

		var semi Game
		for _, g := range r.Games {
			if g.Round == 1 && g.Seq == 1 {
				semi = g
			}
		}
		assert.NotNil(t, semi.NextGameId)
		assert.NotNil(t, semi.NextGameSlot)
		assert.NotNil(t, semi.LoserNextGameId)
		assert.NotNil(t, semi.LoserNextGameSlot)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestGetBracketPlacementDerivationFailureIsNot500(t *testing.T) {
	eventID := uuid.New()
	bracket, seeds := resolvedFourTeamBracket(t, eventID)
	// Drop a bracket team from the qualifying list: the bracket is resolved
	// but placement cannot be derived, which must not fail the public read.
	qualifying := []games.Game{
		completedQualifyingGame(eventID, 1, 1, 1, seeds[0], seeds[1], 10, 5),
	}
	all := append(append([]games.Game{}, bracket...), qualifying...)

	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return all, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, seeds[:3]), nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracket(gamesCtx(), GetEventsV1EventIdBracketRequestObject{EventId: eventID})
	require.NoError(t, err)
	switch r := resp.(type) {
	case GetEventsV1EventIdBracket200JSONResponse:
		assert.Len(t, r.Games, 4)
		assert.Empty(t, r.Placement, "an undeliverable placement is served empty, not as a 500")
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestGetBracketUnresolvedHasEmptyPlacement(t *testing.T) {
	eventID := uuid.New()
	bracket, seeds := fourTeamBracket(t, eventID)
	qualifying := []games.Game{
		completedQualifyingGame(eventID, 1, 1, 1, seeds[0], seeds[1], 10, 5),
		completedQualifyingGame(eventID, 2, 1, 2, seeds[2], seeds[3], 10, 5),
	}
	all := append(append([]games.Game{}, bracket...), qualifying...)

	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return all, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, seeds), nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracket(gamesCtx(), GetEventsV1EventIdBracketRequestObject{EventId: eventID})
	require.NoError(t, err)
	switch r := resp.(type) {
	case GetEventsV1EventIdBracket200JSONResponse:
		assert.Len(t, r.Games, 4)
		assert.Nil(t, r.ChampionTeamId)
		assert.Empty(t, r.Placement)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestGetBracketUnknownEvent(t *testing.T) {
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return events.Event{}, events.NewEventDoesNotExistsError("missing", nil)
		},
	}
	resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracket(gamesCtx(), GetEventsV1EventIdBracketRequestObject{EventId: uuid.New()})
	require.NoError(t, err)
	switch r := resp.(type) {
	case GetEventsV1EventIdBracket404JSONResponse:
		assert.Equal(t, NotFound, r.Code)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestProjectedBracket(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	fieldSize := 4
	existing := []games.Game{
		completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5),
		completedQualifyingGame(eventID, 2, 1, 2, teamIDs[2], teamIDs[3], 10, 5),
	}

	newMock := func(status events.EventStatus, size *int, gamesList []games.Game) *mockDB {
		return &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				event := gamesTestEvent(eventID, status, -time.Hour)
				event.PlayoffFieldSize = size
				return event, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
				return gamesList, nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, teamIDs), nil
			},
			GetTeamFunc: testTeamNames(),
		}
	}

	t.Run("projects the configured field from current results", func(t *testing.T) {
		resp, err := gamesTestAPI(newMock(events.EventStatusInProgress, &fieldSize, existing)).
			GetEventsV1EventIdBracketProjection(gamesCtx(), GetEventsV1EventIdBracketProjectionRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdBracketProjection200JSONResponse:
			require.Len(t, r.Games, 4, "four seeds make two semifinals, a final, and a third-place game")
			for _, g := range r.Games {
				assert.Equal(t, PLAYOFF, g.Phase)
			}
			assert.Nil(t, r.ChampionTeamId)
			assert.Empty(t, r.Placement)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("hides when the field size is unset", func(t *testing.T) {
		resp, err := gamesTestAPI(newMock(events.EventStatusInProgress, nil, existing)).
			GetEventsV1EventIdBracketProjection(gamesCtx(), GetEventsV1EventIdBracketProjectionRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdBracketProjection200JSONResponse:
			assert.Empty(t, r.Games)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("hides until enough teams have played", func(t *testing.T) {
		short := []games.Game{
			completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5),
		}
		resp, err := gamesTestAPI(newMock(events.EventStatusInProgress, &fieldSize, short)).
			GetEventsV1EventIdBracketProjection(gamesCtx(), GetEventsV1EventIdBracketProjectionRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdBracketProjection200JSONResponse:
			assert.Empty(t, r.Games)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("hides outside IN_PROGRESS", func(t *testing.T) {
		resp, err := gamesTestAPI(newMock(events.EventStatusOpened, &fieldSize, existing)).
			GetEventsV1EventIdBracketProjection(gamesCtx(), GetEventsV1EventIdBracketProjectionRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdBracketProjection200JSONResponse:
			assert.Empty(t, r.Games)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestPlayoffsGenerateUsesEventFieldSize(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	existing := []games.Game{
		completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5),
		completedQualifyingGame(eventID, 2, 1, 2, teamIDs[2], teamIDs[3], 10, 5),
	}
	fieldSize := 3
	var created []games.Game
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			event := gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour)
			event.PlayoffFieldSize = &fieldSize
			return event, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
			return existing, nil
		},
		BeginPlayoffWriteFunc: func(ctx context.Context, id uuid.UUID, expectedVersion int) (int, error) {
			return expectedVersion + 1, nil
		},
		ReserveGameNumbersFunc: func(ctx context.Context, id uuid.UUID, expectedVersion int, lastGameNo int) (int, error) {
			return expectedVersion + 1, nil
		},
		CreateGamesFunc: func(ctx context.Context, id uuid.UUID, epochVersion int, gameList []games.Game) error {
			created = gameList
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(
		gamesCtx(),
		PostEventsV1EventIdPlayoffsGenerateRequestObject{
			EventId: eventID,
			Body:    &PlayoffGenerateRequest{Type: SINGLEELIMINATION},
		},
	)
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1EventIdPlayoffsGenerate200JSONResponse:
		require.Len(t, r.Games, 3, "the event field size trims the field to three seeds")
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	require.Len(t, created, 3)
}

func TestPlayoffsGenerateRefusalDoesNotTakeMarker(t *testing.T) {
	eventID := uuid.New()
	a, b := uuid.New(), uuid.New()
	existing := []games.Game{scheduledGame(eventID, 1, 1, 1, a, b)}
	granted := false

	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
			return existing, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, []uuid.UUID{a, b}), nil
		},
		BeginPlayoffWriteFunc: func(ctx context.Context, id uuid.UUID, expectedVersion int) (int, error) {
			granted = true
			return expectedVersion + 1, nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(
		gamesCtx(),
		PostEventsV1EventIdPlayoffsGenerateRequestObject{
			EventId: eventID,
			Body:    &PlayoffGenerateRequest{Type: SINGLEELIMINATION},
		},
	)
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1EventIdPlayoffsGenerate409JSONResponse:
		assert.Equal(t, Conflict, r.Code)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	assert.False(t, granted, "a refused generate must not take the permanent playoff marker")
}

func TestPlayoffsGenerateRollsBackMarkerOnWriteFailure(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	existing := []games.Game{
		completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5),
		completedQualifyingGame(eventID, 2, 1, 2, teamIDs[0], teamIDs[2], 10, 5),
		completedQualifyingGame(eventID, 3, 2, 1, teamIDs[1], teamIDs[2], 10, 5),
	}
	granted, aborted := false, false
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventStatusInProgress, -time.Hour), nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListParticipationsForEventConsistentFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
			return existing, nil
		},
		ListGamesForEventConsistentFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
			return existing, nil
		},
		BeginPlayoffWriteFunc: func(ctx context.Context, id uuid.UUID, expectedVersion int) (int, error) {
			granted = true
			return expectedVersion + 1, nil
		},
		AbortPlayoffWriteFunc: func(ctx context.Context, id uuid.UUID) error {
			aborted = true
			return nil
		},
		ReserveGameNumbersFunc: func(ctx context.Context, id uuid.UUID, expectedVersion int, lastGameNo int) (int, error) {
			return expectedVersion + 1, nil
		},
		CreateGamesFunc: func(ctx context.Context, id uuid.UUID, epochVersion int, gameList []games.Game) error {
			return errors.New("write failed")
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(
		gamesCtx(),
		PostEventsV1EventIdPlayoffsGenerateRequestObject{
			EventId: eventID,
			Body:    &PlayoffGenerateRequest{Type: SINGLEELIMINATION},
		},
	)
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1EventIdPlayoffsGenerate500JSONResponse:
		assert.Equal(t, InternalError, r.Code)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	assert.True(t, granted)
	assert.True(t, aborted, "a failed write must clear the permanent playoff marker")
}
