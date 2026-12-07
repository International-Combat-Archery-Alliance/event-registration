package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/Rhymond/go-money"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gamesTestEvent(id uuid.UUID, phase events.EventPhase, closeOffset time.Duration) events.Event {
	now := time.Now()
	return events.Event{
		ID:                    id,
		Version:               1,
		Name:                  "Games Cup",
		TimeZone:              time.UTC,
		StartTime:             now,
		EndTime:               now.Add(time.Hour),
		RegistrationCloseTime: now.Add(closeOffset),
		RegistrationOptions:   []events.EventRegistrationOption{{RegType: events.BY_TEAM, Price: money.New(1000, "USD")}},
		Phase:                 phase,
	}
}

func gamesTestAPI(mock *mockDB) *API {
	return NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })
}

func gamesCtx() context.Context {
	return ctxWithLogger(context.Background(), noopLogger)
}

func ptrInt(i int) *int {
	return &i
}

func confirmedParticipations(eventID uuid.UUID, ids []uuid.UUID) []teams.Participation {
	out := make([]teams.Participation, len(ids))
	for i, id := range ids {
		out[i] = teams.Participation{EventID: eventID, TeamID: id, Status: teams.ParticipationStatusConfirmed, Version: 1}
	}
	return out
}

func scheduledGame(eventID uuid.UUID, gameNo, round, seq int, a, b uuid.UUID) games.Game {
	return games.Game{
		ID:      uuid.New(),
		EventID: eventID,
		GameNo:  gameNo,
		Phase:   games.GamePhaseQualifying,
		Round:   round,
		Seq:     seq,
		Status:  games.GameStatusScheduled,
		SideA:   games.Side{TeamID: &a},
		SideB:   games.Side{TeamID: &b},
		Version: 1,
	}
}

func scheduledRound(eventID uuid.UUID, round, startNo int, ids []uuid.UUID) []games.Game {
	var out []games.Game
	seq := 1
	for i := 0; i+1 < len(ids); i += 2 {
		out = append(out, scheduledGame(eventID, startNo+seq-1, round, seq, ids[i], ids[i+1]))
		seq++
	}
	return out
}

func testTeamNames() func(context.Context, uuid.UUID) (teams.Team, error) {
	return func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
		return teams.Team{ID: id, Name: "T-" + id.String()[:4], Status: teams.TeamStatusActive}, nil
	}
}

func TestGetGames(t *testing.T) {
	t.Run("empty until generated", func(t *testing.T) {
		eventID := uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseSetup, -time.Hour), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return nil, nil
			},
		}

		resp, err := gamesTestAPI(mock).GetEventsV1EventIdGames(gamesCtx(), GetEventsV1EventIdGamesRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdGames200JSONResponse:
			assert.Empty(t, r.Games)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("exposes the minted game number", func(t *testing.T) {
		eventID := uuid.New()
		a, b := uuid.New(), uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseSetup, -time.Hour), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return []games.Game{scheduledGame(eventID, 42, 1, 1, a, b)}, nil
			},
			GetTeamFunc: testTeamNames(),
		}

		resp, err := gamesTestAPI(mock).GetEventsV1EventIdGames(gamesCtx(), GetEventsV1EventIdGamesRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdGames200JSONResponse:
			require.Len(t, r.Games, 1)
			require.NotNil(t, r.Games[0].GameNo)
			assert.Equal(t, 42, *r.Games[0].GameNo)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("event not found", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return events.Event{}, &events.Error{Reason: events.REASON_EVENT_DOES_NOT_EXIST}
			},
		}

		resp, err := gamesTestAPI(mock).GetEventsV1EventIdGames(gamesCtx(), GetEventsV1EventIdGamesRequestObject{EventId: uuid.New()})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdGames404JSONResponse:
			assert.Equal(t, NotFound, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("missing team names degrade instead of failing", func(t *testing.T) {
		eventID := uuid.New()
		a, b := uuid.New(), uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseSetup, -time.Hour), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return []games.Game{scheduledGame(eventID, 1, 1, 1, a, b)}, nil
			},
			GetTeamFunc: func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
				return teams.Team{}, errors.New("team directory unavailable")
			},
		}

		resp, err := gamesTestAPI(mock).GetEventsV1EventIdGames(gamesCtx(), GetEventsV1EventIdGamesRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdGames200JSONResponse:
			require.Len(t, r.Games, 1)
			assert.Nil(t, r.Games[0].SideA.TeamName)
			assert.Nil(t, r.Games[0].SideB.TeamName)
		default:
			t.Fatalf("a cosmetic name join must not fail the read: %T", resp)
		}
	})
}

func TestGenerateGuards(t *testing.T) {
	closedInProgress := func(eventID uuid.UUID) events.Event {
		return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour)
	}

	t.Run("registration open refused", func(t *testing.T) {
		eventID := uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, time.Hour), nil
			},
		}
		format := ROUNDROBIN
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("event must be QUALIFYING", func(t *testing.T) {
		eventID := uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseSetup, -time.Hour), nil
			},
		}
		format := ROUNDROBIN
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("no CONFIRMED teams refused", func(t *testing.T) {
		eventID := uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return closedInProgress(eventID), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return []teams.Participation{{
					EventID: eventID, TeamID: uuid.New(),
					Status: teams.ParticipationStatusRegistered, Version: 1,
				}}, nil
			},
		}
		format := ROUNDROBIN
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("existing games refused without replace", func(t *testing.T) {
		eventID := uuid.New()
		confirmed := confirmedParticipations(eventID, []uuid.UUID{uuid.New()})
		a, b := uuid.New(), uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return closedInProgress(eventID), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmed, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return []games.Game{scheduledGame(eventID, 1, 1, 1, a, b)}, nil
			},
		}
		format := ROUNDROBIN
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestGenerateRoundRobinHandler(t *testing.T) {
	t.Run("success stages and commits a complete revision", func(t *testing.T) {
		eventID := uuid.New()
		teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
		var staged []games.Game
		var began, committed bool
		var pending games.PendingQualifyingWrite
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, teamIDs), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return nil, nil
			},
			BeginQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, p games.PendingQualifyingWrite) error {
				began = true
				pending = p
				assert.Equal(t, 1, expectedVersion)
				assert.Equal(t, 0, p.BaseRevision)
				assert.Equal(t, 2, p.NewRevision)
				return nil
			},
			StageQualifyingGamesFunc: func(ctx context.Context, eventID uuid.UUID, p games.PendingQualifyingWrite, gameList []games.Game) error {
				assert.Equal(t, pending, p)
				staged = gameList
				return nil
			},
			CommitQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, p games.PendingQualifyingWrite) error {
				assert.Equal(t, pending, p)
				committed = true
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
		format := ROUNDROBIN
		targetScore, timeLimitSeconds := 7, 1200
		matchFormat := &MatchFormat{TargetScore: &targetScore, TimeLimitSeconds: &timeLimitSeconds}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, MatchFormat: matchFormat}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate200JSONResponse:
			assert.Len(t, r.Games, 15)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.True(t, began)
		assert.True(t, committed)
		require.Len(t, staged, 15)
		for i, g := range staged {
			assert.Equal(t, i+1, g.GameNo)
			require.NotNil(t, g.MatchFormat, "generated rows carry the requested match format")
			assert.Equal(t, targetScore, *g.MatchFormat.TargetScore)
			assert.Equal(t, timeLimitSeconds, *g.MatchFormat.TimeLimitSeconds)
		}
		assert.Equal(t, 15, pending.NewLastGameNo)
	})

	t.Run("begin, stage, and commit run only after validation", func(t *testing.T) {
		eventID := uuid.New()
		teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
		a, b := uuid.New(), uuid.New()
		var calls []string
		var pending games.PendingQualifyingWrite
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				event := gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour)
				event.LastGameNo = 7
				return event, nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, teamIDs), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return []games.Game{scheduledGame(eventID, 7, 1, 1, a, b)}, nil
			},
			BeginQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, p games.PendingQualifyingWrite) error {
				calls = append(calls, "begin")
				pending = p
				return nil
			},
			StageQualifyingGamesFunc: func(ctx context.Context, eventID uuid.UUID, p games.PendingQualifyingWrite, gameList []games.Game) error {
				calls = append(calls, "stage")
				return nil
			},
			CommitQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, p games.PendingQualifyingWrite) error {
				calls = append(calls, "commit")
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
		format, replace := ROUNDROBIN, true
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Replace: &replace}})
		require.NoError(t, err)
		switch resp.(type) {
		case PostEventsV1EventIdGamesGenerate200JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Equal(t, []string{"begin", "stage", "commit"}, calls)
		assert.Equal(t, 22, pending.NewLastGameNo, "the high-water mark covers every minted number (7 + 15)")
	})

	t.Run("generation failure takes no write step", func(t *testing.T) {
		eventID := uuid.New()
		a, b := uuid.New(), uuid.New()
		var began, staged, committed bool
		format, replace := ROUNDROBIN, true
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				// A one-team field fails pure generation.
				return confirmedParticipations(eventID, []uuid.UUID{uuid.New()}), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return []games.Game{scheduledGame(eventID, 1, 1, 1, a, b)}, nil
			},
			BeginQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, p games.PendingQualifyingWrite) error {
				began = true
				return nil
			},
			StageQualifyingGamesFunc: func(ctx context.Context, eventID uuid.UUID, p games.PendingQualifyingWrite, gameList []games.Game) error {
				staged = true
				return nil
			},
			CommitQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, p games.PendingQualifyingWrite) error {
				committed = true
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Replace: &replace}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate400JSONResponse:
			assert.Contains(t, r.Message, "field must have between")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, began, "a failed build must not begin a pending generation")
		assert.False(t, staged, "a failed build must not stage the old schedule away")
		assert.False(t, committed)
	})

	t.Run("mid-flight result aborts the replace instead of committing", func(t *testing.T) {
		eventID := uuid.New()
		teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
		a, b := uuid.New(), uuid.New()
		var committed bool
		format, replace := ROUNDROBIN, true
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, teamIDs), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return []games.Game{scheduledGame(eventID, 1, 1, 1, a, b)}, nil
			},
			StageQualifyingGamesFunc: func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, gameList []games.Game) error {
				// A result lands between chunks: the job is superseded.
				return games.NewVersionConflictError("no longer active", nil)
			},
			CommitQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite) error {
				committed = true
				return nil
			},
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Replace: &replace}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, committed, "a failed stage must not commit the new revision")
	})

	t.Run("replace refuses a result that conflicts with the regenerated pairing", func(t *testing.T) {
		eventID := uuid.New()
		teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
		a, b := uuid.New(), uuid.New()
		completed := scheduledGame(eventID, 1, 1, 1, a, b)
		completed.Status = games.GameStatusCompleted
		completed.ScoreA, completed.ScoreB = ptrInt(10), ptrInt(5)
		format, replace := ROUNDROBIN, true
		var began bool
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, teamIDs), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return []games.Game{completed}, nil
			},
			BeginQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, p games.PendingQualifyingWrite) error {
				began = true
				return nil
			},
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Replace: &replace}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, began, "the conflict check runs before any write step")
	})
}

func TestGenerateRoundRobinReplaceScope(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	a, b := uuid.New(), uuid.New()

	qualifying := scheduledGame(eventID, 1, 1, 1, a, b)

	var staged []games.Game
	format, replace := ROUNDROBIN, true
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			event := gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour)
			event.LastGameNo = 50
			return event, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return []games.Game{qualifying}, nil
		},
		StageQualifyingGamesFunc: func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, gameList []games.Game) error {
			staged = gameList
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}
	resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
		PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Replace: &replace}})
	require.NoError(t, err)
	switch resp.(type) {
	case PostEventsV1EventIdGamesGenerate200JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	require.Len(t, staged, 15, "a round-robin replace stages the full fresh revision")
	for _, g := range staged {
		assert.Greater(t, g.GameNo, 50, "only the newly minted rows are part of the target")
		assert.NotEqual(t, qualifying.ID, g.ID)
	}
}

func TestGenerateSwiss(t *testing.T) {
	sixTeams := func() []uuid.UUID {
		return []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	}
	roundsIn := func(list []games.Game) map[int]int {
		out := map[int]int{}
		for _, g := range list {
			if g.Phase == games.GamePhaseQualifying {
				out[g.Round]++
			}
		}
		return out
	}

	t.Run("replace of a non-last round carries the other rounds", func(t *testing.T) {
		eventID := uuid.New()
		ids := sixTeams()
		existing := append(scheduledRound(eventID, 1, 1, ids), scheduledRound(eventID, 2, 4, ids)...)
		existing = append(existing, scheduledRound(eventID, 3, 7, ids)...)

		var staged []games.Game
		format, replace, round := SWISS, true, 2
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				event := gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour)
				event.LastGameNo = 9
				return event, nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, ids), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return existing, nil
			},
			StageQualifyingGamesFunc: func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, gameList []games.Game) error {
				staged = gameList
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Replace: &replace, Round: &round}})
		require.NoError(t, err)
		switch resp.(type) {
		case PostEventsV1EventIdGamesGenerate200JSONResponse:
		default:
			t.Fatalf("replacing a non-last round must succeed: %T", resp)
		}
		assert.Equal(t, map[int]int{1: 3, 2: 3, 3: 3}, roundsIn(staged),
			"the target revision carries the untouched rounds and the regenerated round")
	})

	t.Run("replace preserves a result whose slot still holds the same pairing", func(t *testing.T) {
		eventID := uuid.New()
		ids := sixTeams()
		names := map[string]string{}
		for _, id := range ids {
			team, err := testTeamNames()(gamesCtx(), id)
			require.NoError(t, err)
			names[id.String()] = team.Name
		}
		roundOne := scheduledRound(eventID, 1, 1, ids)
		roundTwo, err := games.GenerateSwissRound(gamesCtx(), eventID, ids, names, roundOne, 2, nil)
		require.NoError(t, err)
		for i := range roundTwo {
			roundTwo[i].GameNo = 4 + i
		}
		roundTwo[0].Status = games.GameStatusCompleted
		roundTwo[0].ScoreA, roundTwo[0].ScoreB = ptrInt(10), ptrInt(5)
		roundTwo[0].Version = 2
		preservedTarget := 9
		roundTwo[0].MatchFormat = &games.MatchFormat{TargetScore: &preservedTarget}

		var staged []games.Game
		format, replace, round := SWISS, true, 2
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				event := gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour)
				event.LastGameNo = 6
				return event, nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, ids), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return append(append([]games.Game{}, roundOne...), roundTwo...), nil
			},
			StageQualifyingGamesFunc: func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, gameList []games.Game) error {
				staged = gameList
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Replace: &replace, Round: &round}})
		require.NoError(t, err)
		var gamesResp PostEventsV1EventIdGamesGenerate200JSONResponse
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate200JSONResponse:
			gamesResp = r
		default:
			t.Fatalf("preserving a matching result must succeed: %T", resp)
		}
		assert.Equal(t, map[int]int{1: 3, 2: 3}, roundsIn(staged),
			"the carried round and the regenerated round are both in the target")

		roundTwoResp := make([]Game, 0, 3)
		for _, g := range gamesResp.Games {
			if g.Round == 2 {
				roundTwoResp = append(roundTwoResp, g)
			}
		}
		require.Len(t, roundTwoResp, 3)
		assert.Equal(t, 4, *roundTwoResp[0].GameNo, "the preserved result keeps its identity")
		assert.Equal(t, GameStatusCOMPLETED, roundTwoResp[0].Status)
		require.NotNil(t, roundTwoResp[0].ScoreA)
		assert.Equal(t, 10, *roundTwoResp[0].ScoreA)
		require.NotNil(t, roundTwoResp[0].MatchFormat)
		require.NotNil(t, roundTwoResp[0].MatchFormat.TargetScore)
		assert.Equal(t, 9, *roundTwoResp[0].MatchFormat.TargetScore,
			"the preserved result keeps its recorded format")
		assert.Greater(t, *roundTwoResp[1].GameNo, 6, "minted rows follow the high-water mark")
	})

	t.Run("replace refuses a result whose slot holds another pairing", func(t *testing.T) {
		eventID := uuid.New()
		ids := sixTeams()
		roundTwo := scheduledRound(eventID, 2, 4, ids)
		unknownA, unknownB := uuid.New(), uuid.New()
		roundTwo[0].Status = games.GameStatusCompleted
		roundTwo[0].SideA = games.Side{TeamID: &unknownA}
		roundTwo[0].SideB = games.Side{TeamID: &unknownB}
		roundTwo[0].ScoreA, roundTwo[0].ScoreB = ptrInt(10), ptrInt(5)

		var began bool
		format, replace, round := SWISS, true, 2
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, ids), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return append(scheduledRound(eventID, 1, 1, ids), roundTwo...), nil
			},
			BeginQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, pending games.PendingQualifyingWrite) error {
				began = true
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Replace: &replace, Round: &round}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "recorded result occupies")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, began, "the conflict check must run before any write step")
	})

	t.Run("round gaps are rejected", func(t *testing.T) {
		eventID := uuid.New()
		ids := sixTeams()
		format, round := SWISS, 3
		var began bool
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, ids), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return scheduledRound(eventID, 1, 1, ids), nil
			},
			BeginQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, pending games.PendingQualifyingWrite) error {
				began = true
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Round: &round}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, began)
	})

	t.Run("next round carries prior rounds into the new revision", func(t *testing.T) {
		eventID := uuid.New()
		ids := sixTeams()
		format, round := SWISS, 2
		var staged []games.Game
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				event := gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour)
				event.LastGameNo = 3
				return event, nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, ids), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return scheduledRound(eventID, 1, 1, ids), nil
			},
			StageQualifyingGamesFunc: func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, gameList []games.Game) error {
				staged = gameList
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Round: &round}})
		require.NoError(t, err)
		switch resp.(type) {
		case PostEventsV1EventIdGamesGenerate200JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		require.Len(t, staged, 6, "prior round plus the new round")
		assert.Equal(t, map[int]int{1: 3, 2: 3}, roundsIn(staged))
		firstNo := 4
		for _, g := range staged {
			if g.Round == 2 {
				assert.GreaterOrEqual(t, g.GameNo, firstNo, "numbers continue after the existing max")
			}
		}
	})
}

func TestGenerateCrossFormatRejected(t *testing.T) {
	eventID := uuid.New()
	newMock := func() *mockDB {
		return &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return nil, nil
			},
		}
	}

	t.Run("round robin rejects explicit round", func(t *testing.T) {
		format, round := ROUNDROBIN, 2
		resp, err := gamesTestAPI(newMock()).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Round: &round}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("swiss rejects mirror", func(t *testing.T) {
		format, mirror := SWISS, true
		resp, err := gamesTestAPI(newMock()).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format, Mirror: &mirror}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestGenerateInfraFailureIs500(t *testing.T) {
	eventID := uuid.New()
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return nil, nil
		},
		StageQualifyingGamesFunc: func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, gameList []games.Game) error {
			return games.NewTimeoutError("write timed out")
		},
	}
	format := ROUNDROBIN
	resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
		PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format}})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1EventIdGamesGenerate500JSONResponse:
		assert.Equal(t, InternalError, r.Code)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestManualCreateGame(t *testing.T) {
	newMock := func(eventID uuid.UUID, existing []games.Game, participants []uuid.UUID) (*mockDB, *[]games.Game, *[]string) {
		created := &[]games.Game{}
		calls := &[]string{}
		return &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				event := gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour)
				for _, g := range existing {
					if g.GameNo > event.LastGameNo {
						event.LastGameNo = g.GameNo
					}
				}
				return event, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return existing, nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, participants), nil
			},
			CreateScheduledGameFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
				*calls = append(*calls, "create")
				assert.Equal(t, 1, expectedVersion, "the handler passes the event version it read")
				*created = append(*created, game)
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}, created, calls
	}

	t.Run("mints the next game number and folds the guard into the write", func(t *testing.T) {
		eventID := uuid.New()
		a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
		existing := []games.Game{scheduledGame(eventID, 4, 1, 1, a, b)}
		mock, created, calls := newMock(eventID, existing, []uuid.UUID{c, d})

		notes := "court 2"
		targetScore, timeLimitSeconds := 7, 1200
		body := &CreateGameRequest{
			Round: 2,
			Seq:   1,
			SideA: GameSideInput{TeamId: &c},
			SideB: GameSideInput{TeamId: &d},
			Notes: &notes,
			MatchFormat: &MatchFormat{
				TargetScore:      &targetScore,
				TimeLimitSeconds: &timeLimitSeconds,
			},
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGames(gamesCtx(),
			PostEventsV1EventIdGamesRequestObject{EventId: eventID, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGames200JSONResponse:
			require.NotNil(t, r.Game.GameNo)
			assert.Equal(t, 5, *r.Game.GameNo)
			assert.Equal(t, GameStatusSCHEDULED, r.Game.Status)
			assert.Equal(t, GamePhaseQUALIFYING, r.Game.Phase)
			require.NotNil(t, r.Game.MatchFormat)
			assert.Equal(t, targetScore, *r.Game.MatchFormat.TargetScore)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		require.Len(t, *created, 1)
		game := (*created)[0]
		assert.Equal(t, 5, game.GameNo)
		assert.Equal(t, games.GameStatusScheduled, game.Status)
		assert.Equal(t, games.GamePhaseQualifying, game.Phase)
		assert.Equal(t, notes, *game.Notes)
		require.NotNil(t, game.MatchFormat)
		assert.Equal(t, targetScore, *game.MatchFormat.TargetScore)
		assert.Equal(t, timeLimitSeconds, *game.MatchFormat.TimeLimitSeconds)
		assert.Equal(t, []string{"create"}, *calls, "guard and row write are one transaction")
	})

	t.Run("rejects an invalid match format", func(t *testing.T) {
		eventID := uuid.New()
		a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
		existing := []games.Game{scheduledGame(eventID, 4, 1, 1, a, b)}
		mock, _, _ := newMock(eventID, existing, []uuid.UUID{c, d})

		badScore := 0
		body := &CreateGameRequest{
			Round: 2, Seq: 1,
			SideA:       GameSideInput{TeamId: &c},
			SideB:       GameSideInput{TeamId: &d},
			MatchFormat: &MatchFormat{TargetScore: &badScore},
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGames(gamesCtx(),
			PostEventsV1EventIdGamesRequestObject{EventId: eventID, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGames400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("mints above the LastGameNo high-water mark", func(t *testing.T) {
		eventID := uuid.New()
		a, b := uuid.New(), uuid.New()
		created := &[]games.Game{}
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				event := gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour)
				event.LastGameNo = 9
				return event, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return nil, nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, []uuid.UUID{a, b}), nil
			},
			CreateScheduledGameFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
				*created = append(*created, game)
				return nil
			},
			GetTeamFunc: testTeamNames(),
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
		case PostEventsV1EventIdGames200JSONResponse:
			assert.Equal(t, 10, *r.Game.GameNo)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		require.Len(t, *created, 1)
		assert.Equal(t, 10, (*created)[0].GameNo, "a deleted number is never recycled")
	})

	t.Run("refuses an occupied round and position", func(t *testing.T) {
		eventID := uuid.New()
		a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
		existing := []games.Game{scheduledGame(eventID, 1, 1, 1, a, b)}
		mock, created, _ := newMock(eventID, existing, []uuid.UUID{c, d})

		body := &CreateGameRequest{
			Round: 1, Seq: 1,
			SideA: GameSideInput{TeamId: &c},
			SideB: GameSideInput{TeamId: &d},
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGames(gamesCtx(),
			PostEventsV1EventIdGamesRequestObject{EventId: eventID, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGames409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *created)
	})

	t.Run("refuses a qualifying game with a null side", func(t *testing.T) {
		eventID := uuid.New()
		b := uuid.New()
		mock, created, _ := newMock(eventID, nil, nil)
		body := &CreateGameRequest{
			Round: 1, Seq: 1,
			SideA: GameSideInput{},
			SideB: GameSideInput{TeamId: &b},
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGames(gamesCtx(),
			PostEventsV1EventIdGamesRequestObject{EventId: eventID, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGames400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
			assert.Contains(t, r.Message, "qualifying game requires two real sides")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *created)
	})

	t.Run("refuses a FINALIZED event", func(t *testing.T) {
		eventID := uuid.New()
		a, b := uuid.New(), uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseFinalized, -time.Hour), nil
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
		case PostEventsV1EventIdGames409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("invalid game is rejected", func(t *testing.T) {
		eventID := uuid.New()
		a, b := uuid.New(), uuid.New()
		mock, created, _ := newMock(eventID, nil, nil)
		body := &CreateGameRequest{
			Round: 0, Seq: 1,
			SideA: GameSideInput{TeamId: &a},
			SideB: GameSideInput{TeamId: &b},
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGames(gamesCtx(),
			PostEventsV1EventIdGamesRequestObject{EventId: eventID, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGames400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
			assert.Contains(t, r.Message, "round and seq")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *created)
	})
}

func TestScheduleEdit(t *testing.T) {
	eventID := uuid.New()
	a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	newMock := func(stored games.Game) (*mockDB, *games.Game) {
		written := &games.Game{}
		phase := events.EventPhaseQualifying
		if stored.Phase == games.GamePhasePlayoff {
			phase = events.EventPhasePlayoffs
		}
		return &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, phase, -time.Hour), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return stored, nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, []uuid.UUID{c, d}), nil
			},
			UpdateGameScheduleCheckedFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, storedGame, game games.Game) error {
				*written = game
				return nil
			},
			OverridePlayoffSidesCheckedFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, storedGame, game games.Game) error {
				*written = game
				return nil
			},
			GetBracketSnapshotFunc: func(ctx context.Context, eventID uuid.UUID) (games.BracketSnapshot, bool, error) {
				return games.BracketSnapshot{
					EventID: eventID,
					Qualifying: []games.TeamStanding{
						{TeamRecord: games.TeamRecord{TeamID: a, TeamName: "A"}, QualifyingRank: 1},
						{TeamRecord: games.TeamRecord{TeamID: b, TeamName: "B"}, QualifyingRank: 2},
						{TeamRecord: games.TeamRecord{TeamID: c, TeamName: "C"}, QualifyingRank: 3},
						{TeamRecord: games.TeamRecord{TeamID: d, TeamName: "D"}, QualifyingRank: 4},
					},
				}, true, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return nil, nil
			},
			GetTeamFunc: testTeamNames(),
		}, written
	}

	t.Run("rebuilds schedule fields and preserves identity", func(t *testing.T) {
		stored := scheduledGame(eventID, 3, 1, 1, a, b)
		mock, written := newMock(stored)

		start := time.Now().UTC().Truncate(time.Second)
		notes := "moved"
		body := &GameScheduleRequest{
			Round: 2, Seq: 4,
			SideA:     GameSideInput{TeamId: &c},
			SideB:     GameSideInput{TeamId: &d},
			StartTime: &start,
			Notes:     &notes,
			Version:   1,
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNo200JSONResponse:
			assert.Equal(t, 3, *r.Game.GameNo)
			assert.Equal(t, 2, r.Game.Round)
			assert.Equal(t, 4, r.Game.Seq)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Equal(t, stored.ID, written.ID)
		assert.Equal(t, stored.GameNo, written.GameNo)
		assert.Equal(t, stored.Phase, written.Phase)
		assert.Equal(t, games.GameStatusScheduled, written.Status)
		assert.Equal(t, c, *written.SideA.TeamID)
		assert.Equal(t, d, *written.SideB.TeamID)
		assert.True(t, start.Equal(*written.StartTime))
		assert.Equal(t, notes, *written.Notes)
		assert.Equal(t, 2, written.Version)
		require.NoError(t, written.Validate())
	})

	t.Run("only SCHEDULED games can be edited", func(t *testing.T) {
		stored := scheduledGame(eventID, 3, 1, 1, a, b)
		stored.Status = games.GameStatusCompleted
		stored.ScoreA, stored.ScoreB = ptrInt(10), ptrInt(5)
		mock, written := newMock(stored)

		body := &GameScheduleRequest{
			Round: 2, Seq: 4,
			SideA:   GameSideInput{TeamId: &c},
			SideB:   GameSideInput{TeamId: &d},
			Version: 1,
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNo409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *written, "a result row must never be edited by the schedule path")
	})

	t.Run("playoff round and position are immutable", func(t *testing.T) {
		stored := scheduledGame(eventID, 3, 2, 1, a, b)
		stored.Phase = games.GamePhasePlayoff
		mock, written := newMock(stored)

		moved := &GameScheduleRequest{
			Round: 2, Seq: 2,
			SideA:   GameSideInput{TeamId: &a},
			SideB:   GameSideInput{TeamId: &b},
			Version: 1,
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: moved})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNo409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "fixed by the bracket")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *written)

		unchangedPosition := &GameScheduleRequest{
			Round: 2, Seq: 1,
			SideA:   GameSideInput{TeamId: &a},
			SideB:   GameSideInput{TeamId: &b},
			Version: 1,
		}
		resp, err = gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: unchangedPosition})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNo200JSONResponse:
		default:
			t.Fatalf("schedule metadata edits at the same position must stay allowed: %T", resp)
		}

		changedSides := &GameScheduleRequest{
			Round: 2, Seq: 1,
			SideA:   GameSideInput{TeamId: &c},
			SideB:   GameSideInput{TeamId: &d},
			Version: 1,
		}
		resp, err = gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: changedSides})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNo200JSONResponse:
		default:
			t.Fatalf("playoff side overrides must be allowed: %T", resp)
		}
		assert.Equal(t, c, *written.SideA.TeamID)
		assert.Equal(t, d, *written.SideB.TeamID)
		assert.Nil(t, written.SideA.Seed, "admin replacements are unranked")
		assert.Nil(t, written.SideB.Seed, "admin replacements are unranked")
	})

	t.Run("stale version is a conflict", func(t *testing.T) {
		stored := scheduledGame(eventID, 3, 1, 1, a, b)
		mock, written := newMock(stored)
		body := &GameScheduleRequest{
			Round: 2, Seq: 4,
			SideA:   GameSideInput{TeamId: &c},
			SideB:   GameSideInput{TeamId: &d},
			Version: 0,
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNo409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *written)
	})

	t.Run("finalize and version conflicts are distinguished", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			err     error
			message string
		}{
			{"finalized", games.NewEventFinalizedError("finalized", nil), "FINALIZED"},
			{"version", games.NewVersionConflictError("conflict", nil), "Concurrent schedule change"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				stored := scheduledGame(eventID, 3, 1, 1, a, b)
				mock, _ := newMock(stored)
				mock.UpdateGameScheduleCheckedFunc = func(ctx context.Context, eventID uuid.UUID, expectedVersion int, storedGame, game games.Game) error {
					return tc.err
				}
				body := &GameScheduleRequest{
					Round: 2, Seq: 4,
					SideA:   GameSideInput{TeamId: &c},
					SideB:   GameSideInput{TeamId: &d},
					Version: 1,
				}
				resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
					PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: body})
				require.NoError(t, err)
				switch r := resp.(type) {
				case PutEventsV1EventIdGamesGameNo409JSONResponse:
					assert.Equal(t, Conflict, r.Code)
					assert.Contains(t, r.Message, tc.message)
				default:
					t.Fatalf("unexpected response type: %T", resp)
				}
			})
		}
	})
}

func TestPlayoffSideOverride(t *testing.T) {
	eventID := uuid.New()
	a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	nextID := uuid.New()

	newMock := func(stored games.Game, downstream []games.Game) (*mockDB, *games.Game) {
		written := &games.Game{}
		return &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhasePlayoffs, -time.Hour), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return stored, nil
			},
			GetBracketSnapshotFunc: func(ctx context.Context, eventID uuid.UUID) (games.BracketSnapshot, bool, error) {
				return games.BracketSnapshot{
					EventID: eventID,
					Qualifying: []games.TeamStanding{
						{TeamRecord: games.TeamRecord{TeamID: a, TeamName: "A"}, QualifyingRank: 1},
						{TeamRecord: games.TeamRecord{TeamID: b, TeamName: "B"}, QualifyingRank: 2},
						{TeamRecord: games.TeamRecord{TeamID: c, TeamName: "C"}, QualifyingRank: 3},
						{TeamRecord: games.TeamRecord{TeamID: d, TeamName: "D"}, QualifyingRank: 4},
					},
				}, true, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return append([]games.Game{stored}, downstream...), nil
			},
			ListGamesForEventConsistentFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return append([]games.Game{stored}, downstream...), nil
			},
			OverridePlayoffSidesCheckedFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, storedGame, game games.Game) error {
				if err := games.ValidatePlayoffSideOverride(storedGame, game); err != nil {
					return err
				}
				*written = game
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}, written
	}

	bracketGame := func() games.Game {
		game := scheduledGame(eventID, 3, 2, 1, a, b)
		game.Phase = games.GamePhasePlayoff
		game.NextGameID = &nextID
		slot := games.GameSlotA
		game.NextGameSlot = &slot
		return game
	}

	t.Run("replacement must be in the frozen qualifying field", func(t *testing.T) {
		stored := bracketGame()
		mock, written := newMock(stored, nil)
		outsider := uuid.New()
		body := &GameScheduleRequest{
			Round: 2, Seq: 1,
			SideA:   GameSideInput{TeamId: &outsider},
			SideB:   GameSideInput{TeamId: &b},
			Version: 1,
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNo400JSONResponse:
			assert.Contains(t, r.Message, "frozen qualifying field")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *written)
	})

	t.Run("downstream started refuses the override", func(t *testing.T) {
		stored := bracketGame()
		downstream := scheduledGame(eventID, 4, 3, 1, a, c)
		downstream.ID = nextID
		downstream.Phase = games.GamePhasePlayoff
		downstream.Status = games.GameStatusInProgress
		mock, written := newMock(stored, []games.Game{downstream})
		body := &GameScheduleRequest{
			Round: 2, Seq: 1,
			SideA:   GameSideInput{TeamId: &c},
			SideB:   GameSideInput{TeamId: &b},
			Version: 1,
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNo409JSONResponse:
			assert.Contains(t, r.Message, "downstream game 4")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *written)
	})

	t.Run("same team on both sides is refused", func(t *testing.T) {
		stored := bracketGame()
		mock, written := newMock(stored, nil)
		body := &GameScheduleRequest{
			Round: 2, Seq: 1,
			SideA:   GameSideInput{TeamId: &d},
			SideB:   GameSideInput{TeamId: &d},
			Version: 1,
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNo400JSONResponse:
			assert.Contains(t, r.Message, "distinct")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *written)
	})

	t.Run("recorded descendant is seen through the consistent read", func(t *testing.T) {
		stored := bracketGame()
		downstream := scheduledGame(eventID, 4, 3, 1, a, c)
		downstream.ID = nextID
		downstream.Phase = games.GamePhasePlayoff
		downstream.Status = games.GameStatusCompleted
		downstream.ScoreA, downstream.ScoreB = ptrInt(7), ptrInt(3)
		mock, written := newMock(stored, []games.Game{downstream})
		// The eventual read still shows only the upstream row; the consistent
		// read is the authority for the played-descendant check.
		mock.ListGamesForEventFunc = func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return []games.Game{stored}, nil
		}
		body := &GameScheduleRequest{
			Round: 2, Seq: 1,
			SideA:   GameSideInput{TeamId: &c},
			SideB:   GameSideInput{TeamId: &b},
			Version: 1,
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNo409JSONResponse:
			assert.Contains(t, r.Message, "downstream game 4")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *written)
	})

	t.Run("admin may substitute any ranked team", func(t *testing.T) {
		stored := bracketGame()
		mock, written := newMock(stored, nil)
		body := &GameScheduleRequest{
			Round: 2, Seq: 1,
			SideA:   GameSideInput{TeamId: &d},
			SideB:   GameSideInput{TeamId: &b},
			Version: 1,
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: body})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNo200JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Equal(t, d, *written.SideA.TeamID)
		assert.Nil(t, written.SideA.Seed, "admin replacements are unranked")
		assert.Equal(t, b, *written.SideB.TeamID)
		assert.Equal(t, stored.NextGameID, written.NextGameID)
	})

	t.Run("team active elsewhere in the bracket is refused", func(t *testing.T) {
		stored := bracketGame()
		other := scheduledGame(eventID, 4, 3, 1, c, d)
		other.Phase = games.GamePhasePlayoff
		mock, written := newMock(stored, []games.Game{other})
		body := &GameScheduleRequest{
			Round: 2, Seq: 1,
			SideA:   GameSideInput{TeamId: &c},
			SideB:   GameSideInput{TeamId: &b},
			Version: 1,
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNo400JSONResponse:
			assert.Contains(t, r.Message, "still active")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *written)
	})

	t.Run("metadata-only edit cannot wipe both sides", func(t *testing.T) {
		stored := bracketGame()
		mock, written := newMock(stored, nil)
		body := &GameScheduleRequest{
			Round: 2, Seq: 1,
			Version: 1,
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNo400JSONResponse:
			assert.Contains(t, r.Message, "both playoff sides were empty")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *written)
	})

	t.Run("one side can be cleared while the other is supplied", func(t *testing.T) {
		stored := bracketGame()
		mock, written := newMock(stored, nil)
		body := &GameScheduleRequest{
			Round: 2, Seq: 1,
			SideB:   GameSideInput{TeamId: &b},
			Version: 1,
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 3, Body: body})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNo200JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Nil(t, written.SideA.TeamID)
		assert.Equal(t, b, *written.SideB.TeamID)
	})
}

func TestDeleteGame(t *testing.T) {
	eventID := uuid.New()
	a, b := uuid.New(), uuid.New()

	t.Run("deletes a SCHEDULED game", func(t *testing.T) {
		stored := scheduledGame(eventID, 9, 1, 1, a, b)
		var deleted []int
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return stored, nil
			},
			DeleteScheduledGameFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
				deleted = []int{game.GameNo}
				return nil
			},
		}
		resp, err := gamesTestAPI(mock).DeleteEventsV1EventIdGamesGameNo(gamesCtx(),
			DeleteEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 9})
		require.NoError(t, err)
		switch resp.(type) {
		case DeleteEventsV1EventIdGamesGameNo204Response:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Equal(t, []int{9}, deleted)
	})

	t.Run("refuses a PLAYOFF row", func(t *testing.T) {
		stored := scheduledGame(eventID, 9, 1, 1, a, b)
		stored.Phase = games.GamePhasePlayoff
		deleted := false
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return stored, nil
			},
			DeleteScheduledGameFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
				deleted = true
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).DeleteEventsV1EventIdGamesGameNo(gamesCtx(),
			DeleteEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 9})
		require.NoError(t, err)
		switch r := resp.(type) {
		case DeleteEventsV1EventIdGamesGameNo409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "regenerate")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, deleted)
	})

	t.Run("refuses a game holding a result", func(t *testing.T) {
		stored := scheduledGame(eventID, 9, 1, 1, a, b)
		stored.Status = games.GameStatusCompleted
		stored.ScoreA, stored.ScoreB = ptrInt(10), ptrInt(5)
		var deleted bool
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return stored, nil
			},
			DeleteScheduledGameFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
				deleted = true
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).DeleteEventsV1EventIdGamesGameNo(gamesCtx(),
			DeleteEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 9})
		require.NoError(t, err)
		switch r := resp.(type) {
		case DeleteEventsV1EventIdGamesGameNo409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, deleted)
	})

	t.Run("refuses a FINALIZED event", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseFinalized, -time.Hour), nil
			},
		}
		resp, err := gamesTestAPI(mock).DeleteEventsV1EventIdGamesGameNo(gamesCtx(),
			DeleteEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 9})
		require.NoError(t, err)
		switch r := resp.(type) {
		case DeleteEventsV1EventIdGamesGameNo409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("missing game is 404", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return games.Game{}, games.NewGameDoesNotExistError("missing", nil)
			},
		}
		resp, err := gamesTestAPI(mock).DeleteEventsV1EventIdGamesGameNo(gamesCtx(),
			DeleteEventsV1EventIdGamesGameNoRequestObject{EventId: eventID, GameNo: 9})
		require.NoError(t, err)
		switch r := resp.(type) {
		case DeleteEventsV1EventIdGamesGameNo404JSONResponse:
			assert.Equal(t, NotFound, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestGameResultEndpoint(t *testing.T) {
	eventID := uuid.New()
	a, b := uuid.New(), uuid.New()

	newMock := func(stored games.Game) (*mockDB, *games.Game) {
		written := &games.Game{}
		return &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				phase := events.EventPhaseQualifying
				if stored.Phase == games.GamePhasePlayoff {
					phase = events.EventPhasePlayoffs
				}
				return gamesTestEvent(eventID, phase, -time.Hour), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return stored, nil
			},
			UpdateGameCheckedFunc: func(ctx context.Context, eventID uuid.UUID, game games.Game) error {
				*written = game
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}, written
	}

	t.Run("full shape replaces the whole result", func(t *testing.T) {
		stored := scheduledGame(eventID, 2, 1, 1, a, b)
		stored.Status = games.GameStatusCompleted
		stored.ScoreA, stored.ScoreB = ptrInt(10), ptrInt(5)
		mock, written := newMock(stored)

		// Sending SCHEDULED with no scores retracts the result: omitted
		// result fields clear rather than being preserved.
		body := &GameResultRequest{Status: GameStatusSCHEDULED, Version: 1}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{EventId: eventID, GameNo: 2, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
			assert.Equal(t, GameStatusSCHEDULED, r.Game.Status)
			assert.Nil(t, r.Game.ScoreA)
			assert.Nil(t, r.Game.ScoreB)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Equal(t, games.GameStatusScheduled, written.Status)
		assert.Nil(t, written.ScoreA)
		assert.Nil(t, written.ScoreB)
		assert.Nil(t, written.ForfeitSide)
		assert.Equal(t, 2, written.Version)
	})

	t.Run("forfeit side is cleared when omitted", func(t *testing.T) {
		stored := scheduledGame(eventID, 2, 1, 1, a, b)
		stored.Status = games.GameStatusForfeit
		slot := games.GameSlotA
		stored.ForfeitSide = &slot
		mock, written := newMock(stored)

		scoreA, scoreB := 4, 6
		body := &GameResultRequest{Status: GameStatusCOMPLETED, ScoreA: &scoreA, ScoreB: &scoreB, Version: 1}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{EventId: eventID, GameNo: 2, Body: body})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Equal(t, games.GameStatusCompleted, written.Status)
		assert.Nil(t, written.ForfeitSide)
		assert.Equal(t, 4, *written.ScoreA)
		assert.Equal(t, 6, *written.ScoreB)
	})

	t.Run("playoff ties are rejected", func(t *testing.T) {
		stored := scheduledGame(eventID, 2, 1, 1, a, b)
		stored.Phase = games.GamePhasePlayoff
		mock, written := newMock(stored)
		body := &GameResultRequest{Status: GameStatusCOMPLETED, ScoreA: ptrInt(7), ScoreB: ptrInt(7), Version: 1}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{EventId: eventID, GameNo: 2, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
			assert.Contains(t, r.Message, "tie")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *written)
	})

	t.Run("playoff unequal scores are accepted", func(t *testing.T) {
		stored := scheduledGame(eventID, 2, 1, 1, a, b)
		stored.Phase = games.GamePhasePlayoff
		mock, _ := newMock(stored)
		body := &GameResultRequest{Status: GameStatusCOMPLETED, ScoreA: ptrInt(9), ScoreB: ptrInt(7), Version: 1}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{EventId: eventID, GameNo: 2, Body: body})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("qualifying ties remain allowed", func(t *testing.T) {
		stored := scheduledGame(eventID, 2, 1, 1, a, b)
		mock, written := newMock(stored)
		body := &GameResultRequest{Status: GameStatusCOMPLETED, ScoreA: ptrInt(7), ScoreB: ptrInt(7), Version: 1}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{EventId: eventID, GameNo: 2, Body: body})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Equal(t, 7, *written.ScoreA)
		assert.Equal(t, 7, *written.ScoreB)
	})

	t.Run("version conflict does not write", func(t *testing.T) {
		stored := scheduledGame(eventID, 2, 1, 1, a, b)
		mock, written := newMock(stored)
		body := &GameResultRequest{Status: GameStatusSCHEDULED, Version: 2}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{EventId: eventID, GameNo: 2, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *written)
	})

	t.Run("invalid result shape is rejected", func(t *testing.T) {
		stored := scheduledGame(eventID, 2, 1, 1, a, b)
		mock, written := newMock(stored)
		body := &GameResultRequest{Status: GameStatusCOMPLETED, Version: 1}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{EventId: eventID, GameNo: 2, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
			assert.Contains(t, r.Message, "both scores")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Empty(t, *written)
	})

	t.Run("finalized event is a conflict", func(t *testing.T) {
		stored := scheduledGame(eventID, 2, 1, 1, a, b)
		mock, _ := newMock(stored)
		mock.UpdateGameCheckedFunc = func(ctx context.Context, eventID uuid.UUID, game games.Game) error {
			return games.NewEventFinalizedError("finalized", nil)
		}
		body := &GameResultRequest{Status: GameStatusSCHEDULED, Version: 1}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{EventId: eventID, GameNo: 2, Body: body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "FINALIZED")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestGetStandingsHandler(t *testing.T) {
	t.Run("derived with names, draws, and DNS", func(t *testing.T) {
		eventID := uuid.New()
		a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
		scoreW, scoreL, scoreDraw := 10, 5, 7
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return []teams.Participation{
					{EventID: eventID, TeamID: a, Status: teams.ParticipationStatusConfirmed, Version: 1},
					{EventID: eventID, TeamID: b, Status: teams.ParticipationStatusConfirmed, Version: 1},
					{EventID: eventID, TeamID: c, Status: teams.ParticipationStatusRegistered, Version: 1},
					{EventID: eventID, TeamID: d, Status: teams.ParticipationStatusConfirmed, Version: 1},
				}, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return []games.Game{
					{
						ID: uuid.New(), EventID: eventID, GameNo: 1, Phase: games.GamePhaseQualifying,
						Round: 1, Seq: 1, Status: games.GameStatusCompleted,
						SideA: games.Side{TeamID: &a}, SideB: games.Side{TeamID: &b},
						ScoreA: &scoreW, ScoreB: &scoreL, Version: 1,
					},
					{
						ID: uuid.New(), EventID: eventID, GameNo: 2, Phase: games.GamePhaseQualifying,
						Round: 1, Seq: 2, Status: games.GameStatusCompleted,
						SideA: games.Side{TeamID: &a}, SideB: games.Side{TeamID: &d},
						ScoreA: &scoreDraw, ScoreB: &scoreDraw, Version: 1,
					},
				}, nil
			},
			GetTeamFunc: testTeamNames(),
		}

		resp, err := gamesTestAPI(mock).GetEventsV1EventIdStandings(gamesCtx(), GetEventsV1EventIdStandingsRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdStandings200JSONResponse:
			require.Len(t, r.Standings, 4)
			assert.Equal(t, a, r.Standings[0].TeamId)
			assert.Equal(t, 1, r.Standings[0].QualifyingRank)
			assert.Equal(t, 1, r.Standings[0].Draws)
			assert.Equal(t, 1, r.Standings[0].Wins)

			// The REGISTERED team never played a counted game: DNS/unranked.
			var registered Standing
			for _, s := range r.Standings {
				if s.TeamId == c {
					registered = s
				}
			}
			assert.True(t, registered.Dns)
			assert.Equal(t, 0, registered.QualifyingRank)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestPutGameFormat(t *testing.T) {
	targetScore, timeLimit := 5, 900

	newMock := func(eventPhase events.EventPhase, stored games.Game, updated *games.Game) *mockDB {
		return &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return gamesTestEvent(stored.EventID, eventPhase, -time.Hour), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return stored, nil
			},
			UpdateGameFormatCheckedFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
				assert.Equal(t, 1, expectedVersion)
				*updated = game
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
	}

	t.Run("updates a completed game without touching its result", func(t *testing.T) {
		eventID := uuid.New()
		stored := scheduledGame(eventID, 7, 2, 1, uuid.New(), uuid.New())
		stored.Status = games.GameStatusCompleted
		stored.ScoreA, stored.ScoreB = ptrInt(10), ptrInt(2)
		stored.Version = 4
		var updated games.Game

		resp, err := gamesTestAPI(newMock(events.EventPhaseQualifying, stored, &updated)).PutEventsV1EventIdGamesGameNoFormat(
			gamesCtx(),
			PutEventsV1EventIdGamesGameNoFormatRequestObject{
				EventId: eventID,
				GameNo:  7,
				Body: &GameFormatRequest{
					Version: 4,
					MatchFormat: &MatchFormat{
						TargetScore:      &targetScore,
						TimeLimitSeconds: &timeLimit,
					},
				},
			},
		)
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNoFormat200JSONResponse:
			require.NotNil(t, r.Game.MatchFormat)
			assert.Equal(t, targetScore, *r.Game.MatchFormat.TargetScore)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Equal(t, games.GameStatusCompleted, updated.Status)
		assert.Equal(t, 5, updated.Version)
		require.NotNil(t, updated.MatchFormat)
		assert.Equal(t, targetScore, *updated.MatchFormat.TargetScore)
		assert.Equal(t, timeLimit, *updated.MatchFormat.TimeLimitSeconds)
	})

	t.Run("stale version is a conflict", func(t *testing.T) {
		eventID := uuid.New()
		stored := scheduledGame(eventID, 7, 2, 1, uuid.New(), uuid.New())
		stored.Version = 4
		var updated games.Game

		resp, err := gamesTestAPI(newMock(events.EventPhaseQualifying, stored, &updated)).PutEventsV1EventIdGamesGameNoFormat(
			gamesCtx(),
			PutEventsV1EventIdGamesGameNoFormatRequestObject{
				EventId: eventID,
				GameNo:  7,
				Body:    &GameFormatRequest{Version: 3},
			},
		)
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNoFormat409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("finalized event is a conflict", func(t *testing.T) {
		eventID := uuid.New()
		stored := scheduledGame(eventID, 7, 2, 1, uuid.New(), uuid.New())
		var updated games.Game

		resp, err := gamesTestAPI(newMock(events.EventPhaseFinalized, stored, &updated)).PutEventsV1EventIdGamesGameNoFormat(
			gamesCtx(),
			PutEventsV1EventIdGamesGameNoFormatRequestObject{
				EventId: eventID,
				GameNo:  7,
				Body:    &GameFormatRequest{Version: 1},
			},
		)
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNoFormat409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("invalid format is a bad request", func(t *testing.T) {
		eventID := uuid.New()
		stored := scheduledGame(eventID, 7, 2, 1, uuid.New(), uuid.New())
		var updated games.Game
		badScore := 0

		resp, err := gamesTestAPI(newMock(events.EventPhaseQualifying, stored, &updated)).PutEventsV1EventIdGamesGameNoFormat(
			gamesCtx(),
			PutEventsV1EventIdGamesGameNoFormatRequestObject{
				EventId: eventID,
				GameNo:  7,
				Body: &GameFormatRequest{
					Version:     1,
					MatchFormat: &MatchFormat{TargetScore: &badScore},
				},
			},
		)
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNoFormat400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestGenerateUsesConsistentAuthoritativeInputs(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	var eventualParticipations, eventualGames, consistentParticipations, consistentGames bool
	var began, committed bool

	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			eventualParticipations = true
			return nil, errors.New("eventual participation read must not be used for generation")
		},
		ListParticipationsForEventConsistentFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			consistentParticipations = true
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			eventualGames = true
			return nil, errors.New("eventual game read must not be used for generation")
		},
		ListGamesForEventConsistentFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			consistentGames = true
			return nil, nil
		},
		BeginQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, pending games.PendingQualifyingWrite) error {
			began = true
			return nil
		},
		CommitQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite) error {
			committed = true
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}

	format := ROUNDROBIN
	resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
		PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: format}})
	require.NoError(t, err)
	switch resp.(type) {
	case PostEventsV1EventIdGamesGenerate200JSONResponse:
	default:
		t.Fatalf("generation must use the consistent ports: %T", resp)
	}
	assert.True(t, consistentParticipations)
	assert.True(t, consistentGames)
	assert.False(t, eventualParticipations, "generation must not use the eventual participation read")
	assert.False(t, eventualGames, "generation must not use the eventual game read")
	assert.True(t, began)
	assert.True(t, committed)
}
