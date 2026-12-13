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

func finalStandingEntry(teamID uuid.UUID, name string, placement *int, rank int, dns bool) games.FinalTeamStanding {
	return games.FinalTeamStanding{
		TeamID:         teamID,
		TeamName:       name,
		Placement:      placement,
		QualifyingRank: rank,
		GP:             3,
		Wins:           2,
		Draws:          1,
		Losses:         0,
		PF:             30,
		PA:             10,
		Net:            20,
		DNS:            dns,
	}
}

func TestOfficialReadsUseConsistentEventRead(t *testing.T) {
	eventID := uuid.New()
	teamOne, teamTwo := uuid.New(), uuid.New()
	final := games.FinalStandings{EventID: eventID, Entries: []games.FinalTeamStanding{
		finalStandingEntry(teamOne, "Frozen One", ptrInt(1), 1, false),
		finalStandingEntry(teamTwo, "Frozen Two", ptrInt(2), 2, false),
	}}
	finalEvent := gamesTestEvent(eventID, events.EventPhaseFinalized, -time.Hour)

	t.Run("standings", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				t.Fatal("official standings must not use the eventually consistent event read")
				return events.Event{}, nil
			},
			GetEventConsistentFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return finalEvent, nil
			},
			GetFinalStandingsFunc: func(ctx context.Context, id uuid.UUID, _ circuits.ReadConsistency) (games.FinalStandings, bool, error) {
				return final, true, nil
			},
		}

		resp, err := gamesTestAPI(mock).GetEventsV1EventIdStandings(gamesCtx(),
			GetEventsV1EventIdStandingsRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdStandings200JSONResponse:
			require.Len(t, r.Standings, 2)
			assert.Equal(t, "Frozen One", r.Standings[0].TeamName)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("bracket", func(t *testing.T) {
		game := games.Game{
			ID:      uuid.New(),
			EventID: eventID,
			GameNo:  1,
			Phase:   games.GamePhasePlayoff,
			Round:   1,
			Seq:     1,
			Status:  games.GameStatusScheduled,
			SideA:   games.Side{TeamID: &teamOne},
			SideB:   games.Side{TeamID: &teamTwo},
			Version: 1,
		}
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				t.Fatal("official bracket read must not use the eventually consistent event read")
				return events.Event{}, nil
			},
			GetEventConsistentFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return finalEvent, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
				return []games.Game{game}, nil
			},
			GetFinalStandingsFunc: func(ctx context.Context, id uuid.UUID, _ circuits.ReadConsistency) (games.FinalStandings, bool, error) {
				return final, true, nil
			},
			GetTeamFunc: testTeamNames(),
		}

		resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracket(gamesCtx(),
			GetEventsV1EventIdBracketRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdBracket200JSONResponse:
			require.Len(t, r.Placement, 2)
			assert.Equal(t, teamOne, r.Placement[0].TeamId)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestFinalizedStandingsUseFrozenSnapshot(t *testing.T) {
	eventID := uuid.New()
	first, second, dnsTeam := uuid.New(), uuid.New(), uuid.New()
	final := games.FinalStandings{EventID: eventID, Entries: []games.FinalTeamStanding{
		finalStandingEntry(first, "Frozen First", ptrInt(1), 1, false),
		finalStandingEntry(second, "Frozen Second", ptrInt(2), 2, false),
		finalStandingEntry(dnsTeam, "Frozen DNS", nil, 0, true),
	}}

	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventPhaseFinalized, -time.Hour), nil
		},
		GetFinalStandingsFunc: func(ctx context.Context, id uuid.UUID, _ circuits.ReadConsistency) (games.FinalStandings, bool, error) {
			return final, true, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
			t.Fatal("finalized standings must not read live games")
			return nil, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
			t.Fatal("finalized standings must not read participations")
			return nil, nil
		},
		GetTeamFunc: func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
			t.Fatal("finalized standings must not read current team names")
			return teams.Team{}, nil
		},
	}

	resp, err := gamesTestAPI(mock).GetEventsV1EventIdStandings(gamesCtx(),
		GetEventsV1EventIdStandingsRequestObject{EventId: eventID})
	require.NoError(t, err)
	switch r := resp.(type) {
	case GetEventsV1EventIdStandings200JSONResponse:
		require.Len(t, r.Standings, 3)
		assert.Equal(t, "Frozen First", r.Standings[0].TeamName)
		require.NotNil(t, r.Standings[0].Placement)
		assert.Equal(t, 1, *r.Standings[0].Placement)
		assert.Equal(t, 1, r.Standings[0].QualifyingRank)
		assert.Equal(t, 3, r.Standings[0].Gp)
		assert.Equal(t, 30, r.Standings[0].Pf)
		require.NotNil(t, r.Standings[1].Placement)
		assert.Equal(t, 2, *r.Standings[1].Placement)
		assert.Nil(t, r.Standings[2].Placement, "DNS entries have no placement")
		assert.True(t, r.Standings[2].Dns)
		assert.Equal(t, "Frozen DNS", r.Standings[2].TeamName)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestLiveStandingsHaveNoPlacement(t *testing.T) {
	eventID := uuid.New()
	teamA, teamB := uuid.New(), uuid.New()
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
			return []games.Game{completedQualifyingGame(eventID, 1, 1, 1, teamA, teamB, 10, 5)}, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, []uuid.UUID{teamA, teamB}), nil
		},
		GetTeamFunc: testTeamNames(),
		GetFinalStandingsFunc: func(ctx context.Context, id uuid.UUID, _ circuits.ReadConsistency) (games.FinalStandings, bool, error) {
			t.Fatal("a live standings read must not use the final snapshot")
			return games.FinalStandings{}, false, nil
		},
	}

	resp, err := gamesTestAPI(mock).GetEventsV1EventIdStandings(gamesCtx(),
		GetEventsV1EventIdStandingsRequestObject{EventId: eventID})
	require.NoError(t, err)
	switch r := resp.(type) {
	case GetEventsV1EventIdStandings200JSONResponse:
		require.Len(t, r.Standings, 2)
		for _, standing := range r.Standings {
			assert.Nil(t, standing.Placement)
		}
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestFinalizedStandingsRequireSnapshot(t *testing.T) {
	eventID := uuid.New()
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventPhaseFinalized, -time.Hour), nil
		},
		GetFinalStandingsFunc: func(ctx context.Context, id uuid.UUID, _ circuits.ReadConsistency) (games.FinalStandings, bool, error) {
			return games.FinalStandings{}, false, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
			t.Fatal("must not fall back to live games")
			return nil, nil
		},
	}

	resp, err := gamesTestAPI(mock).GetEventsV1EventIdStandings(gamesCtx(),
		GetEventsV1EventIdStandingsRequestObject{EventId: eventID})
	require.NoError(t, err)
	switch resp.(type) {
	case GetEventsV1EventIdStandings500JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestFinalizedBracketPlacementUsesFrozenSnapshot(t *testing.T) {
	eventID := uuid.New()
	first, second := uuid.New(), uuid.New()
	final := games.FinalStandings{EventID: eventID, Entries: []games.FinalTeamStanding{
		finalStandingEntry(first, "Frozen Champion", ptrInt(1), 1, false),
		finalStandingEntry(second, "Frozen Runner-Up", ptrInt(2), 2, false),
	}}
	champion := first

	game := games.Game{
		ID:      uuid.New(),
		EventID: eventID,
		GameNo:  1,
		Phase:   games.GamePhasePlayoff,
		Round:   1,
		Seq:     1,
		Status:  games.GameStatusScheduled,
		SideA:   games.Side{TeamID: &first},
		SideB:   games.Side{TeamID: &second},
		Version: 1,
	}

	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			event := gamesTestEvent(eventID, events.EventPhaseFinalized, -time.Hour)
			event.ChampionTeamID = &champion
			return event, nil
		},
		ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
			// Deliberately unresolved: placement must not be recomputed.
			return []games.Game{game}, nil
		},
		GetBracketSnapshotFunc: func(ctx context.Context, id uuid.UUID) (games.BracketSnapshot, bool, error) {
			t.Fatal("finalized bracket placement must not read the seed snapshot")
			return games.BracketSnapshot{}, false, nil
		},
		GetFinalStandingsFunc: func(ctx context.Context, id uuid.UUID, _ circuits.ReadConsistency) (games.FinalStandings, bool, error) {
			return final, true, nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).GetEventsV1EventIdBracket(gamesCtx(),
		GetEventsV1EventIdBracketRequestObject{EventId: eventID})
	require.NoError(t, err)
	switch r := resp.(type) {
	case GetEventsV1EventIdBracket200JSONResponse:
		require.Len(t, r.Placement, 2)
		assert.Equal(t, first, r.Placement[0].TeamId)
		assert.Equal(t, 1, r.Placement[0].Placement)
		require.NotNil(t, r.Placement[0].TeamName)
		assert.Equal(t, "Frozen Champion", *r.Placement[0].TeamName)
		assert.Equal(t, second, r.Placement[1].TeamId)
		require.NotNil(t, r.ChampionTeamId)
		assert.Equal(t, champion, *r.ChampionTeamId)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestFinalizeStrictNameFailureWritesNothing(t *testing.T) {
	eventID := uuid.New()
	teamID := uuid.New()
	game := completedQualifyingGame(eventID, 1, 1, 1, teamID, uuid.New(), 10, 5)

	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
			return []games.Game{game}, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, []uuid.UUID{teamID}), nil
		},
		GetTeamFunc: func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
			return teams.Team{}, teams.NewTeamDoesNotExistError("missing", nil)
		},
		FinalizeEventFunc: func(ctx context.Context, event events.Event, expectedVersion int, expectedPhase events.EventPhase, standings games.FinalStandings, results []circuits.TeamEventResult) error {
			t.Fatal("finalize must not run without competitive names")
			return nil
		},
		UpdateEventFunc: func(ctx context.Context, event events.Event) error {
			t.Fatal("a refused finalize must not write the event")
			return nil
		},
	}

	body := Event{
		Name:                  "E",
		StartTime:             time.Now(),
		EndTime:               time.Now().Add(time.Hour),
		RegistrationCloseTime: time.Now(),
		RegistrationOptions:   []EventRegistrationOption{{RegistrationType: ByIndividual, Price: Money{Amount: 5000, Currency: "USD"}}},
		Status:                ptrStatus(EventStatusFINALIZED),
		SignUpStats:           &SignUpStats{},
	}
	resp, err := gamesTestAPI(mock).PatchEventsV1Id(gamesCtx(),
		PatchEventsV1IdRequestObject{Id: eventID, Body: &body})
	require.NoError(t, err)
	switch resp.(type) {
	case PatchEventsV1Id500JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestFinalizeErrorMappingIncludesMissingBracketSnapshot(t *testing.T) {
	eventID := uuid.New()
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return gamesTestEvent(eventID, events.EventPhasePlayoffs, -time.Hour), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
			return []games.Game{{EventID: eventID, GameNo: 1, Phase: games.GamePhasePlayoff, Status: games.GameStatusCompleted}}, nil
		},
		GetBracketSnapshotFunc: func(ctx context.Context, id uuid.UUID) (games.BracketSnapshot, bool, error) {
			return games.BracketSnapshot{}, false, nil
		},
		FinalizeEventFunc: func(ctx context.Context, event events.Event, expectedVersion int, expectedPhase events.EventPhase, standings games.FinalStandings, results []circuits.TeamEventResult) error {
			t.Fatal("missing bracket snapshot must refuse finalize")
			return nil
		},
	}

	body := Event{
		Name:                  "E",
		StartTime:             time.Now(),
		EndTime:               time.Now().Add(time.Hour),
		RegistrationCloseTime: time.Now(),
		RegistrationOptions:   []EventRegistrationOption{{RegistrationType: ByIndividual, Price: Money{Amount: 5000, Currency: "USD"}}},
		Status:                ptrStatus(EventStatusFINALIZED),
		SignUpStats:           &SignUpStats{},
	}
	resp, err := gamesTestAPI(mock).PatchEventsV1Id(gamesCtx(),
		PatchEventsV1IdRequestObject{Id: eventID, Body: &body})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PatchEventsV1Id409JSONResponse:
		assert.Equal(t, Conflict, r.Code)
		assert.Contains(t, r.Message, "bracket snapshot")
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}
