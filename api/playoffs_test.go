package api

import (
	"context"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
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

func playoffTestEvent(eventID uuid.UUID, phase events.EventPhase, fieldSize *int, lastGameNo int) events.Event {
	event := gamesTestEvent(eventID, phase, -time.Hour)
	event.PlayoffFieldSize = fieldSize
	event.LastGameNo = lastGameNo
	return event
}

func generatedBracket(t *testing.T, eventID uuid.UUID, firstGameNo int, teamIDs []uuid.UUID) []games.Game {
	t.Helper()
	bracket, err := games.GenerateSingleElimination(eventID, teamIDs)
	require.NoError(t, err)
	for i := range bracket {
		bracket[i].GameNo = firstGameNo + i
	}
	return bracket
}

func TestPlayoffsGenerateHappyPath(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	existing := []games.Game{
		completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5),
		completedQualifyingGame(eventID, 2, 1, 2, teamIDs[2], teamIDs[3], 10, 5),
	}
	fieldSize := 4

	var capturedVersion int
	var capturedPhase events.EventPhase
	var capturedSnapshot games.BracketSnapshot
	var capturedLast int
	var created []games.Game
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return playoffTestEvent(eventID, events.EventPhaseQualifying, &fieldSize, 2), nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return existing, nil
		},
		ReplaceBracketFunc: func(ctx context.Context, gotEventID uuid.UUID, expectedVersion int, expectedPhase events.EventPhase, snapshot games.BracketSnapshot, lastGameNo int, bracket []games.Game) error {
			assert.Equal(t, eventID, gotEventID)
			capturedVersion = expectedVersion
			capturedPhase = expectedPhase
			capturedSnapshot = snapshot
			capturedLast = lastGameNo
			created = bracket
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
			assert.Equal(t, GamePhasePLAYOFF, g.Phase)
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

	assert.Equal(t, 1, capturedVersion)
	assert.Equal(t, events.EventPhaseQualifying, capturedPhase)
	assert.Equal(t, 6, capturedLast, "the high-water mark moves past every minted number")
	require.Len(t, capturedSnapshot.Seeds, 4)
	require.Len(t, capturedSnapshot.Qualifying, 4, "the snapshot freezes every ranked team, not just the bracket field")
	assert.Equal(t, 2, capturedSnapshot.Version)
	for i, seed := range capturedSnapshot.Seeds {
		assert.Equal(t, i+1, seed.Seed)
		assert.Equal(t, i+1, seed.QualifyingRank)
	}
	require.Len(t, created, 4)
	for i, g := range created {
		assert.Equal(t, i+3, g.GameNo, "numbers mint from one past the high-water mark")
		assert.Equal(t, games.GamePhasePlayoff, g.Phase)
		require.NotNil(t, g.MatchFormat)
		assert.Equal(t, targetScore, *g.MatchFormat.TargetScore)
	}
}

func TestPlayoffsGenerateRequiresFieldSize(t *testing.T) {
	eventID := uuid.New()
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return playoffTestEvent(eventID, events.EventPhaseQualifying, nil, 0), nil
		},
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
		PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1EventIdPlayoffsGenerate409JSONResponse:
		assert.Equal(t, Conflict, r.Code)
		assert.Contains(t, r.Message, "field size")
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestPlayoffsGenerateRejections(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	fieldSize := 3

	baseMock := func(phase events.EventPhase, existing []games.Game) *mockDB {
		return &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return playoffTestEvent(eventID, phase, &fieldSize, 0), nil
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
		resp, err := gamesTestAPI(baseMock(events.EventPhaseQualifying, nil)).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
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

	t.Run("phase must be qualifying or playoffs", func(t *testing.T) {
		for _, phase := range []events.EventPhase{events.EventPhaseSetup, events.EventPhaseFinalized} {
			resp, err := gamesTestAPI(baseMock(phase, nil)).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
				PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
			require.NoError(t, err)
			switch r := resp.(type) {
			case PostEventsV1EventIdPlayoffsGenerate409JSONResponse:
				assert.Equal(t, Conflict, r.Code)
				assert.Contains(t, r.Message, "QUALIFYING or PLAYOFFS")
			default:
				t.Fatalf("unexpected response type for phase %s: %T", phase, resp)
			}
		}
	})

	t.Run("unresolved qualifying games block", func(t *testing.T) {
		unresolved := scheduledGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1])
		resp, err := gamesTestAPI(baseMock(events.EventPhaseQualifying, []games.Game{unresolved})).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
			PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdPlayoffsGenerate409JSONResponse:
			assert.Contains(t, r.Message, "Resolve all qualifying games")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("existing playoff result blocks regeneration", func(t *testing.T) {
		result := completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5)
		result.Phase = games.GamePhasePlayoff
		resp, err := gamesTestAPI(baseMock(events.EventPhasePlayoffs, []games.Game{result})).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
			PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdPlayoffsGenerate409JSONResponse:
			assert.Contains(t, r.Message, "retract")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("field larger than qualified teams is a conflict", func(t *testing.T) {
		eight := 8
		existing := []games.Game{
			completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5),
		}
		mock := baseMock(events.EventPhaseQualifying, existing)
		event := playoffTestEvent(eventID, events.EventPhaseQualifying, &eight, 0)
		mock.GetEventFunc = func(ctx context.Context, id uuid.UUID) (events.Event, error) { return event, nil }

		resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
			PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdPlayoffsGenerate409JSONResponse:
			assert.Contains(t, r.Message, "qualified")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("registration must be closed", func(t *testing.T) {
		mock := baseMock(events.EventPhaseQualifying, nil)
		mock.GetEventFunc = func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventPhaseQualifying, time.Hour), nil
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
			PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdPlayoffsGenerate409JSONResponse:
			assert.Contains(t, r.Message, "Registration")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("atomic commit conflict is reported", func(t *testing.T) {
		existing := []games.Game{
			completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5),
			completedQualifyingGame(eventID, 2, 1, 2, teamIDs[0], teamIDs[2], 10, 5),
		}
		mock := baseMock(events.EventPhasePlayoffs, existing)
		mock.ReplaceBracketFunc = func(ctx context.Context, eventID uuid.UUID, expectedVersion int, expectedPhase events.EventPhase, snapshot games.BracketSnapshot, lastGameNo int, bracket []games.Game) error {
			return games.NewVersionConflictError("stale", nil)
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
			PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdPlayoffsGenerate409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestPlayoffsGenerateRegenerationKeepsPlayoffsPhase(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	fieldSize := 4
	existing := []games.Game{
		completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5),
		completedQualifyingGame(eventID, 2, 1, 2, teamIDs[2], teamIDs[3], 10, 5),
	}

	var capturedPhase events.EventPhase
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return playoffTestEvent(eventID, events.EventPhasePlayoffs, &fieldSize, 8), nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return existing, nil
		},
		ReplaceBracketFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, expectedPhase events.EventPhase, snapshot games.BracketSnapshot, lastGameNo int, bracket []games.Game) error {
			capturedPhase = expectedPhase
			assert.Equal(t, 9, bracket[0].GameNo)
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
		PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
	require.NoError(t, err)
	switch resp.(type) {
	case PostEventsV1EventIdPlayoffsGenerate200JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	assert.Equal(t, events.EventPhasePlayoffs, capturedPhase)
}

func resolvedThreeTeamBracket(t *testing.T, eventID uuid.UUID, a, b, c uuid.UUID) ([]games.Game, games.BracketSnapshot) {
	t.Helper()
	bracket := generatedBracket(t, eventID, 1, []uuid.UUID{a, b, c})
	bye := playoffGameAt(t, bracket, 1, 1)
	require.Equal(t, games.GameStatusBye, bye.Status)
	semi := playoffGameAt(t, bracket, 1, 2)
	semi.Status = games.GameStatusCompleted
	semi.ScoreA, semi.ScoreB = ptrInt(10), ptrInt(5)
	final := playoffGameAt(t, bracket, 2, 1)
	final.Status = games.GameStatusCompleted
	final.ScoreA, final.ScoreB = ptrInt(11), ptrInt(7)
	semiWinner := *semi.SideA.TeamID
	semiSeed := *semi.SideA.Seed
	final.SideB = games.Side{TeamID: &semiWinner, Seed: &semiSeed}
	for i := range bracket {
		if bracket[i].ID == semi.ID {
			bracket[i] = semi
		}
		if bracket[i].ID == final.ID {
			bracket[i] = final
		}
	}

	snapshot := games.BracketSnapshot{
		EventID: eventID,
		Version: 2,
		Qualifying: []games.TeamStanding{
			{TeamRecord: games.TeamRecord{TeamID: a, TeamName: "Alpha"}, QualifyingRank: 1},
			{TeamRecord: games.TeamRecord{TeamID: b, TeamName: "Bravo"}, QualifyingRank: 2},
			{TeamRecord: games.TeamRecord{TeamID: c, TeamName: "Charlie"}, QualifyingRank: 3},
		},
		Seeds: []games.BracketSeed{
			{TeamID: a, Seed: 1, QualifyingRank: 1},
			{TeamID: b, Seed: 2, QualifyingRank: 2},
			{TeamID: c, Seed: 3, QualifyingRank: 3},
		},
	}
	return bracket, snapshot
}

func TestGetBracketUsesSnapshotForPlacement(t *testing.T) {
	eventID := uuid.New()
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	bracket, snapshot := resolvedThreeTeamBracket(t, eventID, a, b, c)
	champion := a

	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return events.Event{ID: eventID, Version: 3, Phase: events.EventPhasePlayoffs, ChampionTeamID: &champion}, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return bracket, nil
		},
		GetBracketSnapshotFunc: func(ctx context.Context, eventID uuid.UUID) (games.BracketSnapshot, bool, error) {
			return snapshot, true, nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracket(gamesCtx(), GetEventsV1EventIdBracketRequestObject{EventId: eventID})
	require.NoError(t, err)
	switch r := resp.(type) {
	case GetEventsV1EventIdBracket200JSONResponse:
		require.NotNil(t, r.ChampionTeamId)
		assert.Equal(t, a, *r.ChampionTeamId)
		require.Len(t, r.Placement, 3)
		assert.Equal(t, a, r.Placement[0].TeamId)
		assert.Equal(t, 1, r.Placement[0].Placement)
		assert.Equal(t, "Alpha", *r.Placement[0].TeamName)
		assert.Equal(t, c, r.Placement[2].TeamId)
		assert.Equal(t, 3, r.Placement[2].Placement)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestGetBracketWithoutSnapshotHasNoPlacement(t *testing.T) {
	eventID := uuid.New()
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	bracket, _ := resolvedThreeTeamBracket(t, eventID, a, b, c)

	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return events.Event{ID: eventID, Version: 3, Phase: events.EventPhasePlayoffs}, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return bracket, nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracket(gamesCtx(), GetEventsV1EventIdBracketRequestObject{EventId: eventID})
	require.NoError(t, err)
	switch r := resp.(type) {
	case GetEventsV1EventIdBracket200JSONResponse:
		assert.Empty(t, r.Placement)
		assert.NotNil(t, r.ChampionTeamId)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestGetBracketFinalizedPlacementIgnoresLiveRows(t *testing.T) {
	eventID := uuid.New()
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	_, snapshot := resolvedThreeTeamBracket(t, eventID, a, b, c)
	champion := a
	one, two, three := 1, 2, 3
	final := games.FinalStandings{
		EventID: eventID,
		Entries: []games.FinalTeamStanding{
			{TeamID: a, TeamName: "Alpha", Placement: &one, QualifyingRank: 1},
			{TeamID: b, TeamName: "Bravo", Placement: &two, QualifyingRank: 2},
			{TeamID: c, TeamName: "Charlie", Placement: &three, QualifyingRank: 3},
		},
	}

	t.Run("bracket event with no live rows", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return events.Event{ID: eventID, Version: 4, Phase: events.EventPhaseFinalized, ChampionTeamID: &champion}, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return nil, nil
			},
			GetBracketSnapshotFunc: func(ctx context.Context, eventID uuid.UUID) (games.BracketSnapshot, bool, error) {
				return snapshot, true, nil
			},
			GetFinalStandingsFunc: func(ctx context.Context, eventID uuid.UUID, _ circuits.ReadConsistency) (games.FinalStandings, bool, error) {
				return final, true, nil
			},
			GetTeamFunc: testTeamNames(),
		}

		resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracket(gamesCtx(), GetEventsV1EventIdBracketRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdBracket200JSONResponse:
			require.NotNil(t, r.ChampionTeamId)
			assert.Equal(t, a, *r.ChampionTeamId)
			require.Len(t, r.Placement, 3)
			assert.Equal(t, a, r.Placement[0].TeamId)
			assert.Equal(t, 1, r.Placement[0].Placement)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("qualifying-only finalized event stays empty", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return events.Event{ID: eventID, Version: 4, Phase: events.EventPhaseFinalized}, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return nil, nil
			},
			GetFinalStandingsFunc: func(ctx context.Context, eventID uuid.UUID, _ circuits.ReadConsistency) (games.FinalStandings, bool, error) {
				return final, true, nil
			},
			GetTeamFunc: testTeamNames(),
		}

		resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracket(gamesCtx(), GetEventsV1EventIdBracketRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdBracket200JSONResponse:
			assert.Empty(t, r.Placement)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestGetBracketUnknownEvent(t *testing.T) {
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return events.Event{}, events.NewEventDoesNotExistsError("missing", nil)
		},
	}
	resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracket(gamesCtx(), GetEventsV1EventIdBracketRequestObject{EventId: uuid.New()})
	require.NoError(t, err)
	switch resp.(type) {
	case GetEventsV1EventIdBracket404JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestProjectedBracket(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	fieldSize := 4
	played := []games.Game{
		completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5),
		completedQualifyingGame(eventID, 2, 1, 2, teamIDs[2], teamIDs[3], 10, 5),
		completedQualifyingGame(eventID, 3, 2, 1, teamIDs[0], teamIDs[2], 10, 5),
		completedQualifyingGame(eventID, 4, 2, 2, teamIDs[1], teamIDs[3], 10, 5),
	}
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return playoffTestEvent(eventID, events.EventPhaseQualifying, &fieldSize, 0), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return played, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracketProjection(gamesCtx(), GetEventsV1EventIdBracketProjectionRequestObject{EventId: eventID})
	require.NoError(t, err)
	switch r := resp.(type) {
	case GetEventsV1EventIdBracketProjection200JSONResponse:
		assert.NotEmpty(t, r.Games)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestProjectedBracketRequiresFieldSizeAndQualifyingPhase(t *testing.T) {
	eventID := uuid.New()
	t.Run("missing field size is a conflict", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return playoffTestEvent(eventID, events.EventPhaseQualifying, nil, 0), nil
			},
		}
		resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracketProjection(gamesCtx(), GetEventsV1EventIdBracketProjectionRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdBracketProjection409JSONResponse:
			assert.Contains(t, r.Message, "field size")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("non-qualifying phase returns empty", func(t *testing.T) {
		fieldSize := 4
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return playoffTestEvent(eventID, events.EventPhasePlayoffs, &fieldSize, 0), nil
			},
		}
		resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracketProjection(gamesCtx(), GetEventsV1EventIdBracketProjectionRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdBracketProjection200JSONResponse:
			assert.Empty(t, r.Games)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestPlayoffResultAdvancesSlots(t *testing.T) {
	eventID := uuid.New()
	teams := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	bracket := generatedBracket(t, eventID, 1, teams)
	semi := playoffGameAt(t, bracket, 1, 1)
	final := playoffGameAt(t, bracket, 2, 1)

	stored := semi
	var advances []games.ResultAdvancement
	var champion games.ChampionChange
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return playoffTestEvent(eventID, events.EventPhasePlayoffs, nil, 4), nil
		},
		GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
			return stored, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return bracket, nil
		},
		UpdateGameResultAdvancingFunc: func(ctx context.Context, eventID uuid.UUID, game games.Game, planned []games.ResultAdvancement, champ games.ChampionChange) error {
			advances = planned
			champion = champ
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}
	winner := *semi.SideA.TeamID
	resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
		PutEventsV1EventIdGamesGameNoResultRequestObject{
			EventId: eventID,
			GameNo:  semi.GameNo,
			Body: &GameResultRequest{
				Status:  GameStatusCOMPLETED,
				ScoreA:  ptrInt(10),
				ScoreB:  ptrInt(5),
				Version: semi.Version,
			},
		})
	require.NoError(t, err)
	switch resp.(type) {
	case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}

	require.Len(t, advances, 2, "the winner path feeds the final; the loser path feeds the third-place game")
	var finalAdvance *games.ResultAdvancement
	for i := range advances {
		if advances[i].TargetID == final.ID {
			finalAdvance = &advances[i]
		}
	}
	require.NotNil(t, finalAdvance)
	assert.Equal(t, winner, finalAdvance.TeamID)
	assert.Nil(t, champion.Set)
	assert.False(t, champion.Clear)
}

func TestPlayoffResultInProgressHasNoAdvancement(t *testing.T) {
	eventID := uuid.New()
	teams := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	bracket := generatedBracket(t, eventID, 1, teams)
	semi := playoffGameAt(t, bracket, 1, 1)

	var advanceCalled bool
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return playoffTestEvent(eventID, events.EventPhasePlayoffs, nil, 4), nil
		},
		GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
			return semi, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return bracket, nil
		},
		UpdateGameResultAdvancingFunc: func(ctx context.Context, eventID uuid.UUID, game games.Game, planned []games.ResultAdvancement, champ games.ChampionChange) error {
			advanceCalled = true
			assert.Empty(t, planned)
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}
	resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
		PutEventsV1EventIdGamesGameNoResultRequestObject{
			EventId: eventID,
			GameNo:  semi.GameNo,
			Body: &GameResultRequest{
				Status:  GameStatusINPROGRESS,
				Version: semi.Version,
			},
		})
	require.NoError(t, err)
	switch resp.(type) {
	case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	assert.True(t, advanceCalled)
}

func TestPlayoffResultCorrectionAndRetraction(t *testing.T) {
	eventID := uuid.New()
	teams := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	bracket := generatedBracket(t, eventID, 1, teams)
	semiIndex := -1
	for i := range bracket {
		if bracket[i].Round == 1 && bracket[i].Seq == 1 {
			semiIndex = i
		}
	}
	require.NotEqual(t, -1, semiIndex)
	semi := bracket[semiIndex]
	semi.Status = games.GameStatusCompleted
	semi.ScoreA, semi.ScoreB = ptrInt(10), ptrInt(5)
	bracket[semiIndex] = semi
	finalIndex := -1
	for i := range bracket {
		if bracket[i].Round == 2 && bracket[i].Seq == 1 {
			finalIndex = i
		}
	}
	require.NotEqual(t, -1, finalIndex)

	t.Run("a recorded result cannot be replaced in place", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return playoffTestEvent(eventID, events.EventPhasePlayoffs, nil, 4), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return semi, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return bracket, nil
			},
			UpdateGameResultAdvancingFunc: func(ctx context.Context, eventID uuid.UUID, game games.Game, planned []games.ResultAdvancement, champ games.ChampionChange) error {
				t.Fatal("a replacement must not reach the write")
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{
				EventId: eventID,
				GameNo:  semi.GameNo,
				Body: &GameResultRequest{
					Status:  GameStatusCOMPLETED,
					ScoreA:  ptrInt(11),
					ScoreB:  ptrInt(5),
					Version: semi.Version,
				},
			})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult409JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("retraction is refused while a consumer has a result", func(t *testing.T) {
		withFinal := append([]games.Game(nil), bracket...)
		withFinal[finalIndex].Status = games.GameStatusCompleted
		withFinal[finalIndex].ScoreA, withFinal[finalIndex].ScoreB = ptrInt(9), ptrInt(8)
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return playoffTestEvent(eventID, events.EventPhasePlayoffs, nil, 4), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return semi, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return withFinal, nil
			},
			UpdateGameResultAdvancingFunc: func(ctx context.Context, eventID uuid.UUID, game games.Game, planned []games.ResultAdvancement, champ games.ChampionChange) error {
				t.Fatal("a blocked retraction must not reach the write")
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{
				EventId: eventID,
				GameNo:  semi.GameNo,
				Body: &GameResultRequest{
					Status:  GameStatusCANCELLED,
					Version: semi.Version,
				},
			})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult409JSONResponse:
			assert.Contains(t, r.Message, "retract")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("retraction clears a scheduled consumer", func(t *testing.T) {
		withFill := append([]games.Game(nil), bracket...)
		final := withFill[finalIndex]
		winner := *semi.SideA.TeamID
		seed := semi.SideA.Seed
		feeder := semi.ID
		final.SideA = games.Side{TeamID: &winner, Seed: seed, AdvancedFrom: &feeder}
		withFill[finalIndex] = final

		var advances []games.ResultAdvancement
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return playoffTestEvent(eventID, events.EventPhasePlayoffs, nil, 4), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return semi, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return withFill, nil
			},
			UpdateGameResultAdvancingFunc: func(ctx context.Context, eventID uuid.UUID, game games.Game, planned []games.ResultAdvancement, champ games.ChampionChange) error {
				advances = planned
				return nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{
				EventId: eventID,
				GameNo:  semi.GameNo,
				Body: &GameResultRequest{
					Status:  GameStatusCANCELLED,
					Version: semi.Version,
				},
			})
		require.NoError(t, err)
		switch resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		require.Len(t, advances, 1)
		assert.Equal(t, final.ID, advances[0].TargetID)
		assert.Equal(t, uuid.Nil, advances[0].TeamID)
	})
}

func TestPlayoffByeRowsAreImmutable(t *testing.T) {
	eventID := uuid.New()
	teams := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	bracket := generatedBracket(t, eventID, 1, teams)
	bye := playoffGameAt(t, bracket, 1, 1)
	require.Equal(t, games.GameStatusBye, bye.Status)

	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return playoffTestEvent(eventID, events.EventPhasePlayoffs, nil, 4), nil
		},
		GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
			return bye, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return bracket, nil
		},
		UpdateGameResultAdvancingFunc: func(ctx context.Context, eventID uuid.UUID, game games.Game, planned []games.ResultAdvancement, champ games.ChampionChange) error {
			t.Fatal("a BYE row must not be written")
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}
	resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
		PutEventsV1EventIdGamesGameNoResultRequestObject{
			EventId: eventID,
			GameNo:  bye.GameNo,
			Body: &GameResultRequest{
				Status:  GameStatusCANCELLED,
				Version: bye.Version,
			},
		})
	require.NoError(t, err)
	switch resp.(type) {
	case PutEventsV1EventIdGamesGameNoResult409JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestPlayoffFinalChampionSetAndClear(t *testing.T) {
	eventID := uuid.New()
	teams := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	bracket := generatedBracket(t, eventID, 1, teams)
	final := playoffGameAt(t, bracket, 2, 1)
	winner := teams[0]
	final.SideA = games.Side{TeamID: &winner, Seed: ptrInt(1)}
	final.SideB = games.Side{TeamID: &teams[1], Seed: ptrInt(2)}

	var champion games.ChampionChange
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return playoffTestEvent(eventID, events.EventPhasePlayoffs, nil, 4), nil
		},
		GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
			return final, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return bracket, nil
		},
		UpdateGameResultAdvancingFunc: func(ctx context.Context, eventID uuid.UUID, game games.Game, planned []games.ResultAdvancement, champ games.ChampionChange) error {
			champion = champ
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
		PutEventsV1EventIdGamesGameNoResultRequestObject{
			EventId: eventID,
			GameNo:  final.GameNo,
			Body: &GameResultRequest{
				Status:  GameStatusCOMPLETED,
				ScoreA:  ptrInt(10),
				ScoreB:  ptrInt(5),
				Version: final.Version,
			},
		})
	require.NoError(t, err)
	switch resp.(type) {
	case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	if assert.NotNil(t, champion.Set) {
		assert.Equal(t, winner, *champion.Set)
	}
	assert.False(t, champion.Clear)

	// Retracting the final clears the champion.
	resp, err = gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
		PutEventsV1EventIdGamesGameNoResultRequestObject{
			EventId: eventID,
			GameNo:  final.GameNo,
			Body: &GameResultRequest{
				Status:  GameStatusCANCELLED,
				Version: final.Version,
			},
		})
	require.NoError(t, err)
	switch resp.(type) {
	case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	assert.Nil(t, champion.Set)
	assert.True(t, champion.Clear)
}

func TestQualifyingWriteLockedByBracket(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	qualifying := scheduledGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1])

	t.Run("schedule generate is refused", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return playoffTestEvent(eventID, events.EventPhasePlayoffs, ptrInt(4), 2), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return confirmedParticipations(eventID, teamIDs), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return []games.Game{qualifying}, nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
			PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: ROUNDROBIN}})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdGamesGenerate409JSONResponse:
			assert.Equal(t, playoffLockedText, r.Message)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("schedule edit is refused", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return playoffTestEvent(eventID, events.EventPhasePlayoffs, ptrInt(4), 2), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return qualifying, nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNo(gamesCtx(),
			PutEventsV1EventIdGamesGameNoRequestObject{
				EventId: eventID,
				GameNo:  qualifying.GameNo,
				Body: &GameScheduleRequest{
					Round: 1, Seq: 1,
					SideA:   GameSideInput{TeamId: &teamIDs[0]},
					SideB:   GameSideInput{TeamId: &teamIDs[1]},
					Version: qualifying.Version,
				},
			})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNo409JSONResponse:
			assert.Equal(t, playoffLockedText, r.Message)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("qualifying result is refused", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return playoffTestEvent(eventID, events.EventPhasePlayoffs, ptrInt(4), 2), nil
			},
			GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
				return qualifying, nil
			},
			GetTeamFunc: testTeamNames(),
		}
		resp, err := gamesTestAPI(mock).PutEventsV1EventIdGamesGameNoResult(gamesCtx(),
			PutEventsV1EventIdGamesGameNoResultRequestObject{
				EventId: eventID,
				GameNo:  qualifying.GameNo,
				Body: &GameResultRequest{
					Status:  GameStatusCOMPLETED,
					ScoreA:  ptrInt(10),
					ScoreB:  ptrInt(5),
					Version: qualifying.Version,
				},
			})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PutEventsV1EventIdGamesGameNoResult409JSONResponse:
			assert.Equal(t, playoffLockedText, r.Message)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestQualifyingResultWithoutBracketUsesCheckedUpdate(t *testing.T) {
	eventID := uuid.New()
	teams := []uuid.UUID{uuid.New(), uuid.New()}
	qualifying := scheduledGame(eventID, 1, 1, 1, teams[0], teams[1])

	var checked bool
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return playoffTestEvent(eventID, events.EventPhaseQualifying, nil, 1), nil
		},
		GetGameByNumberFunc: func(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
			return qualifying, nil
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
			GameNo:  qualifying.GameNo,
			Body: &GameResultRequest{
				Status:  GameStatusCOMPLETED,
				ScoreA:  ptrInt(10),
				ScoreB:  ptrInt(5),
				Version: qualifying.Version,
			},
		})
	require.NoError(t, err)
	switch resp.(type) {
	case PutEventsV1EventIdGamesGameNoResult200JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	assert.True(t, checked)
}

func TestPlayoffsGenerateRequiresCompetitiveNames(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	fieldSize := 3
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return playoffTestEvent(eventID, events.EventPhaseQualifying, &fieldSize, 0), nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return []games.Game{
				completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5),
			}, nil
		},
		GetTeamFunc: func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
			if id == teamIDs[2] {
				return teams.Team{}, teams.NewTeamDoesNotExistError("missing", nil)
			}
			return teams.Team{ID: id, Name: "T-" + id.String()[:4], Status: teams.TeamStatusActive}, nil
		},
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
		PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
	require.NoError(t, err)
	switch resp.(type) {
	case PostEventsV1EventIdPlayoffsGenerate500JSONResponse:
	default:
		t.Fatalf("a missing competitive name must fail seed derivation: %T", resp)
	}
}

func TestPlayoffsGenerateUsesStronglyConsistentReads(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	fieldSize := 3
	existing := []games.Game{
		completedQualifyingGame(eventID, 1, 1, 1, teamIDs[0], teamIDs[1], 10, 5),
		completedQualifyingGame(eventID, 2, 1, 2, teamIDs[0], teamIDs[2], 10, 5),
	}

	var gamesConsistent, participationsConsistent bool
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return playoffTestEvent(eventID, events.EventPhaseQualifying, &fieldSize, 2), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			t.Fatal("bracket generation must not use the eventually-consistent games read")
			return nil, nil
		},
		ListGamesForEventConsistentFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			gamesConsistent = true
			return existing, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			t.Fatal("bracket generation must not use the eventually-consistent participation read")
			return nil, nil
		},
		ListParticipationsForEventConsistentFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			participationsConsistent = true
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ReplaceBracketFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, expectedPhase events.EventPhase, snapshot games.BracketSnapshot, lastGameNo int, bracket []games.Game) error {
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdPlayoffsGenerate(gamesCtx(),
		PostEventsV1EventIdPlayoffsGenerateRequestObject{EventId: eventID, Body: &PlayoffGenerateRequest{Type: SINGLEELIMINATION}})
	require.NoError(t, err)
	switch resp.(type) {
	case PostEventsV1EventIdPlayoffsGenerate200JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	assert.True(t, gamesConsistent)
	assert.True(t, participationsConsistent)
}
