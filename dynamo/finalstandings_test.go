package dynamo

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

func finalStandingsFixture(eventID uuid.UUID, teamIDs ...uuid.UUID) games.FinalStandings {
	entries := make([]games.FinalTeamStanding, 0, len(teamIDs))
	for i, teamID := range teamIDs {
		placement := i + 1
		entries = append(entries, games.FinalTeamStanding{
			TeamID:         teamID,
			TeamName:       "Frozen Team",
			Placement:      &placement,
			QualifyingRank: i + 1,
			GP:             1,
			Wins:           1,
			PF:             10,
			PA:             5,
			Net:            5,
		})
	}
	return games.FinalStandings{EventID: eventID, Entries: entries}
}

func finalizeEventRow(t *testing.T, ctx context.Context, eventID uuid.UUID, expected events.EventPhase, standings games.FinalStandings) events.Event {
	t.Helper()

	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	updated := event
	updated.Phase = events.EventPhaseFinalized
	updated.Version = event.Version + 1
	require.NoError(t, db.FinalizeEvent(ctx, updated, event.Version, expected, standings, nil))
	return updated
}

func TestFinalizeEventCommitsSnapshotAtomically(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	standings := finalStandingsFixture(eventID, uuid.New(), uuid.New())

	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	finalized := finalizeEventRow(t, ctx, eventID, events.EventPhaseQualifying, standings)

	gotEvent, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, events.EventPhaseFinalized, gotEvent.Phase)
	assert.Equal(t, event.Version+1, gotEvent.Version)
	assert.Nil(t, gotEvent.PendingQualifyingWrite)
	assert.Equal(t, finalized.Version, gotEvent.Version)

	got, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, standings, got)
}

func TestFinalizeEventStaleVersionLeavesNoSnapshot(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	// Move the event to version 2 between the caller's read and finalize.
	stale, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	require.Equal(t, 1, stale.Version)

	current := stale
	current.Name = "Renamed Before Finalize"
	current.Version++
	require.NoError(t, db.UpdateEvent(ctx, current))

	finalizedFromStale := stale
	finalizedFromStale.Phase = events.EventPhaseFinalized
	finalizedFromStale.Version = stale.Version + 1
	err = db.FinalizeEvent(ctx, finalizedFromStale, stale.Version, events.EventPhaseQualifying, finalStandingsFixture(eventID, uuid.New()), nil)
	require.Error(t, err)
	var eventErr *events.Error
	require.ErrorAs(t, err, &eventErr)
	assert.Equal(t, events.REASON_VERSION_CONFLICT, eventErr.Reason)

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, events.EventPhaseQualifying, after.Phase)
	assert.Equal(t, 2, after.Version)

	_, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	assert.False(t, ok, "a failed finalize writes no snapshot")
}

func TestFinalizeEventRejectsWrongExpectedPhase(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)

	updated := event
	updated.Phase = events.EventPhaseFinalized
	updated.Version = event.Version + 1
	err = db.FinalizeEvent(ctx, updated, event.Version, events.EventPhasePlayoffs, finalStandingsFixture(eventID, uuid.New()), nil)
	require.Error(t, err)

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, events.EventPhaseQualifying, after.Phase)
	_, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestPendingGenerationCannotCommitAfterFinalize(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	createActiveGames(t, ctx, eventID, []games.Game{
		testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
	})

	_, pending := beginPending(t, ctx, eventID, 10)
	require.NoError(t, db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
		testGame(eventID, 2, games.GamePhaseQualifying, 2, 1),
	}))

	finalizeEventRow(t, ctx, eventID, events.EventPhaseQualifying, games.FinalStandings{EventID: eventID})

	err := db.CommitQualifyingWrite(ctx, eventID, pending)
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, events.EventPhaseFinalized, after.Phase)
	assert.Nil(t, after.PendingQualifyingWrite)
}

func TestResultCannotLandAfterFinalize(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	createActiveGames(t, ctx, eventID, []games.Game{
		testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
	})
	finalizeEventRow(t, ctx, eventID, events.EventPhaseQualifying, games.FinalStandings{EventID: eventID})

	game := activeGame(t, ctx, eventID, 1)
	game.Status = games.GameStatusCancelled
	game.Version++
	err := db.UpdateGameChecked(ctx, eventID, game)
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_EVENT_FINALIZED, gameErr.Reason)
}

func TestBracketMutationRejectedAfterFinalize(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	createActiveGames(t, ctx, eventID, []games.Game{
		testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
	})
	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	finalizeEventRow(t, ctx, eventID, events.EventPhaseQualifying, games.FinalStandings{EventID: eventID})

	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	snapshot, last, bracket := bracketFixture(eventID, teamIDs, 20)
	snapshot.Version = event.Version + 1
	err = db.ReplaceBracket(ctx, eventID, event.Version, events.EventPhaseQualifying, snapshot, last, bracket)
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, events.EventPhaseFinalized, after.Phase)
}

func TestFinalizedSnapshotSurvivesTeamRename(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	teamIDs := []uuid.UUID{uuid.New(), uuid.New()}
	for i, teamID := range teamIDs {
		require.NoError(t, db.CreateTeam(ctx, teams.Team{
			ID:        teamID,
			Version:   1,
			Name:      []string{"Alpha Archers", "Beta Bowmen"}[i],
			HomeCity:  "Test City",
			Status:    teams.TeamStatusActive,
			CreatedAt: time.Now().UTC(),
			UpdatedAt: time.Now().UTC(),
		}))
		require.NoError(t, db.SeedParticipation(ctx, teams.Participation{
			EventID: eventID,
			TeamID:  teamID,
			Status:  teams.ParticipationStatusConfirmed,
			Version: 1,
		}, teams.TeamHistory{
			TeamID:    teamID,
			EventID:   eventID,
			EventName: "Games Test Event",
			EventDate: time.Now().UTC(),
			Status:    teams.ParticipationStatusConfirmed,
			Version:   1,
		}, mustEventVersion(t, ctx, eventID)))
	}

	game := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
	game.SideA = games.Side{TeamID: &teamIDs[0]}
	game.SideB = games.Side{TeamID: &teamIDs[1]}
	game.Status = games.GameStatusCompleted
	game.ScoreA, game.ScoreB = ptrInt(10), ptrInt(5)
	createActiveGames(t, ctx, eventID, []games.Game{game})

	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	body := event
	body.Phase = events.EventPhaseFinalized
	_, err = events.UpdateEvent(ctx, db, db, eventID, body)
	require.NoError(t, err)

	frozen, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, frozen.Entries, 2)
	assert.Equal(t, "Alpha Archers", frozen.Entries[0].TeamName)
	assert.Equal(t, 10, frozen.Entries[0].PF)

	team, err := db.GetTeam(ctx, teamIDs[0])
	require.NoError(t, err)
	renamed := team
	renamed.Name = "Renamed Archers"
	renamed.Version++
	_, err = db.UpdateTeam(ctx, renamed, team.Name, team.Version)
	require.NoError(t, err)

	afterRename, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, frozen, afterRename, "official names and stats are frozen")
}

func TestStrictNameFailureLeavesEventUnfinalized(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	game := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
	game.Status = games.GameStatusCompleted
	game.ScoreA, game.ScoreB = ptrInt(10), ptrInt(5)
	createActiveGames(t, ctx, eventID, []games.Game{game})

	// A participation whose team row does not exist makes the competitive
	// name read fail.
	missingTeamID := uuid.New()
	require.NoError(t, db.SeedParticipation(ctx, teams.Participation{
		EventID: eventID,
		TeamID:  missingTeamID,
		Status:  teams.ParticipationStatusConfirmed,
		Version: 1,
	}, teams.TeamHistory{
		TeamID:    missingTeamID,
		EventID:   eventID,
		EventName: "Games Test Event",
		EventDate: time.Now().UTC(),
		Status:    teams.ParticipationStatusConfirmed,
		Version:   1,
	}, mustEventVersion(t, ctx, eventID)))

	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	body := event
	body.Phase = events.EventPhaseFinalized
	_, err = events.UpdateEvent(ctx, db, db, eventID, body)
	require.Error(t, err)

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, events.EventPhaseQualifying, after.Phase)
	_, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestCreateFinalizedEventWritesEmptySnapshot(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseFinalized)

	final, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	require.True(t, ok, "the backfill path writes an explicit snapshot")
	assert.Equal(t, eventID, final.EventID)
	assert.Empty(t, final.Entries)
}

func mustEventVersion(t *testing.T, ctx context.Context, eventID uuid.UUID) int {
	t.Helper()
	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	return event.Version
}

func TestFinalizedBodyUpdateKeepsSnapshot(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	finalizeEventRow(t, ctx, eventID, events.EventPhaseQualifying, finalStandingsFixture(eventID, uuid.New()))

	frozen, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	require.True(t, ok)

	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	body := event
	body.Name = "Renamed After Finalize"
	body.Phase = ""
	updated, err := events.UpdateEvent(ctx, db, db, eventID, body)
	require.NoError(t, err)
	assert.Equal(t, events.EventPhaseFinalized, updated.Phase)
	assert.Equal(t, event.Version+1, updated.Version)

	after, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, frozen, after, "a body-only patch never rewrites the frozen record")
}

func TestFinalizedPlayoffRecordSurvivesLiveInputChanges(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	teamNames := []string{"Alpha Archers", "Beta Bowmen", "Gamma Guild"}
	for i, teamID := range teamIDs {
		require.NoError(t, db.CreateTeam(ctx, teams.Team{
			ID:        teamID,
			Version:   1,
			Name:      teamNames[i],
			HomeCity:  "Test City",
			Status:    teams.TeamStatusActive,
			CreatedAt: time.Now().UTC(),
			UpdatedAt: time.Now().UTC(),
		}))
		require.NoError(t, db.SeedParticipation(ctx, teams.Participation{
			EventID: eventID,
			TeamID:  teamID,
			Status:  teams.ParticipationStatusConfirmed,
			Version: 1,
		}, teams.TeamHistory{
			TeamID:    teamID,
			EventID:   eventID,
			EventName: "Games Test Event",
			EventDate: time.Now().UTC(),
			Status:    teams.ParticipationStatusConfirmed,
			Version:   1,
		}, mustEventVersion(t, ctx, eventID)))
	}

	// Each team plays one counted game so the qualifying order is complete.
	qualifying := []games.Game{
		completedQualifyingFixture(eventID, 1, teamIDs[0], teamIDs[1]),
		completedQualifyingFixture(eventID, 2, teamIDs[1], teamIDs[2]),
		completedQualifyingFixture(eventID, 3, teamIDs[2], teamIDs[0]),
	}
	event := createActiveGames(t, ctx, eventID, qualifying)
	participations, err := db.ListParticipationsForEventConsistent(ctx, eventID)
	require.NoError(t, err)
	names := map[string]string{}
	for i, teamID := range teamIDs {
		names[teamID.String()] = teamNames[i]
	}
	standings := games.ComputeStandings(qualifying, games.StandingTeams(participations), names, nil)
	snapshot := games.BracketSnapshot{EventID: eventID, Version: event.Version + 1}
	for _, standing := range standings {
		if standing.DNS {
			continue
		}
		snapshot.Qualifying = append(snapshot.Qualifying, standing)
	}
	seeds := []uuid.UUID{teamIDs[0], teamIDs[1], teamIDs[2]}
	for i, teamID := range seeds {
		snapshot.Seeds = append(snapshot.Seeds, games.BracketSeed{TeamID: teamID, Seed: i + 1, QualifyingRank: i + 1})
	}

	bracket, err := games.GenerateSingleElimination(eventID, seeds)
	require.NoError(t, err)
	for i := range bracket {
		bracket[i].GameNo = event.LastGameNo + i + 1
	}
	resolveDynamoBracket(t, bracket)
	last := event.LastGameNo + len(bracket)
	require.NoError(t, db.ReplaceBracket(ctx, eventID, event.Version, events.EventPhaseQualifying, snapshot, last, bracket))

	event, err = db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	body := event
	body.Phase = events.EventPhaseFinalized
	_, err = events.UpdateEvent(ctx, db, db, eventID, body)
	require.NoError(t, err)

	frozen, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, frozen.Entries, 3)
	assert.Equal(t, "Alpha Archers", frozen.Entries[0].TeamName)
	assert.Equal(t, 1, *frozen.Entries[0].Placement)

	// Rename every team and overwrite the live games out of band. Official
	// reads must keep returning the frozen record.
	for _, teamID := range teamIDs {
		team, err := db.GetTeam(ctx, teamID)
		require.NoError(t, err)
		renamed := team
		renamed.Name = "Renamed " + team.Name
		renamed.Version++
		_, err = db.UpdateTeam(ctx, renamed, team.Name, team.Version)
		require.NoError(t, err)
	}
	changed := qualifying[0]
	changed.ScoreA, changed.ScoreB = ptrInt(1), ptrInt(99)
	changed.Version++
	putGameRows(t, ctx, changed)

	after, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, frozen, after, "renames and live game edits cannot rewrite the final record")
}

func completedQualifyingFixture(eventID uuid.UUID, gameNo int, a, b uuid.UUID) games.Game {
	game := testGame(eventID, gameNo, games.GamePhaseQualifying, 1, gameNo)
	game.SideA = games.Side{TeamID: &a}
	game.SideB = games.Side{TeamID: &b}
	game.Status = games.GameStatusCompleted
	game.ScoreA, game.ScoreB = ptrInt(10), ptrInt(5)
	return game
}

func resolveDynamoBracket(t *testing.T, bracket []games.Game) {
	t.Helper()

	byID := make(map[uuid.UUID]*games.Game, len(bracket))
	maxRound := 0
	for i := range bracket {
		byID[bracket[i].ID] = &bracket[i]
		if bracket[i].Round > maxRound {
			maxRound = bracket[i].Round
		}
	}

	for round := 1; round <= maxRound; round++ {
		for i := range bracket {
			game := &bracket[i]
			if game.Round != round {
				continue
			}
			if game.Status == games.GameStatusScheduled && game.SideA.Real() && game.SideB.Real() {
				game.Status = games.GameStatusCompleted
				game.ScoreA, game.ScoreB = ptrInt(10), ptrInt(5)
			}
			for _, change := range games.ResolveSlotChanges(bracket, *game) {
				target, ok := byID[change.TargetID]
				require.True(t, ok)
				var side games.Side
				if change.TeamID != nil {
					feederID := game.ID
					side = games.Side{TeamID: change.TeamID, Seed: change.Seed, AdvancedFrom: &feederID}
				}
				switch change.Slot {
				case games.GameSlotA:
					target.SideA = side
				case games.GameSlotB:
					target.SideB = side
				}
			}
		}
	}
	require.NoError(t, games.ValidateBracket(bracket))
	require.True(t, games.BracketResolved(bracket))
}

// A result committed between finalize's read and its write must win: the
// finalize CAS is the event Version, and every result write bumps it.
func TestFinalizeRaceWithQualifyingResult(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	createActiveGames(t, ctx, eventID, []games.Game{
		testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
	})

	// Finalize reads the event and authoritative games at this version.
	stale, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	staleGames, err := db.ListGamesForEventConsistent(ctx, eventID)
	require.NoError(t, err)
	require.Len(t, staleGames, 1)

	// A result lands after that read and bumps the event version.
	result := activeGame(t, ctx, eventID, 1)
	result.Status = games.GameStatusCompleted
	result.ScoreA, result.ScoreB = ptrInt(9), ptrInt(4)
	result.Version++
	require.NoError(t, db.UpdateGameChecked(ctx, eventID, result))

	afterResult, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, stale.Version+1, afterResult.Version)

	finalized := stale
	finalized.Phase = events.EventPhaseFinalized
	finalized.Version = stale.Version + 1
	standings := games.FinalStandings{EventID: eventID, Entries: []games.FinalTeamStanding{}}
	err = db.FinalizeEvent(ctx, finalized, stale.Version, events.EventPhaseQualifying, standings, nil)
	require.Error(t, err)
	var eventErr *events.Error
	require.ErrorAs(t, err, &eventErr)
	assert.Equal(t, events.REASON_VERSION_CONFLICT, eventErr.Reason)

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, events.EventPhaseQualifying, after.Phase)
	assert.Equal(t, afterResult.Version, after.Version)

	gotResult, err := db.GetGameByNumber(ctx, eventID, 1)
	require.NoError(t, err)
	assert.Equal(t, games.GameStatusCompleted, gotResult.Status, "the racing result survives")

	_, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	assert.False(t, ok, "a failed finalize writes no snapshot")
}

func TestFinalizeRaceWithPlayoffResult(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhasePlayoffs)
	createActiveGames(t, ctx, eventID, []games.Game{
		testGame(eventID, 1, games.GamePhasePlayoff, 1, 1),
	})

	stale, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	staleGames, err := db.ListGamesForEventConsistent(ctx, eventID)
	require.NoError(t, err)
	require.Len(t, staleGames, 1)

	result := activeGame(t, ctx, eventID, 1)
	result.Status = games.GameStatusCompleted
	result.ScoreA, result.ScoreB = ptrInt(6), ptrInt(2)
	result.Version++
	require.NoError(t, db.UpdateGameResultAdvancing(ctx, eventID, result, nil, games.ChampionChange{}))

	afterResult, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, stale.Version+1, afterResult.Version)

	finalized := stale
	finalized.Phase = events.EventPhaseFinalized
	finalized.Version = stale.Version + 1
	standings := games.FinalStandings{EventID: eventID, Entries: []games.FinalTeamStanding{}}
	err = db.FinalizeEvent(ctx, finalized, stale.Version, events.EventPhasePlayoffs, standings, nil)
	require.Error(t, err)
	var eventErr *events.Error
	require.ErrorAs(t, err, &eventErr)
	assert.Equal(t, events.REASON_VERSION_CONFLICT, eventErr.Reason)

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, events.EventPhasePlayoffs, after.Phase)
	assert.Equal(t, afterResult.Version, after.Version)

	gotResult, err := db.GetGameByNumber(ctx, eventID, 1)
	require.NoError(t, err)
	assert.Equal(t, games.GameStatusCompleted, gotResult.Status, "the racing result survives")

	_, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	assert.False(t, ok, "a failed finalize writes no snapshot")
}
