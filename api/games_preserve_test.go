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

func gameCountByNo(list []games.Game, gameNo int) int {
	count := 0
	for _, g := range list {
		if g.GameNo == gameNo {
			count++
		}
	}
	return count
}

func finalTestNames(ids []uuid.UUID) map[string]string {
	names := make(map[string]string, len(ids))
	for _, id := range ids {
		names[id.String()] = "T-" + id.String()[:4]
	}
	return names
}

func TestReplaceRoundRobinPreservesOutOfSchemeRecordedResult(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	generated, err := games.GenerateRoundRobin(eventID, teamIDs, false)
	require.NoError(t, err)
	for i := range generated {
		generated[i].GameNo = i + 1
	}
	completed := generated[0]
	completed.Status = games.GameStatusCompleted
	completed.ScoreA, completed.ScoreB = ptrInt(10), ptrInt(5)
	completed.Version = 2
	generated[0] = completed

	manualA, manualB := *completed.SideA.TeamID, *completed.SideB.TeamID
	manual := games.Game{
		ID:      uuid.New(),
		EventID: eventID,
		GameNo:  7,
		Phase:   games.GamePhaseQualifying,
		Round:   9,
		Seq:     1,
		Status:  games.GameStatusCompleted,
		SideA:   games.Side{TeamID: &manualA},
		SideB:   games.Side{TeamID: &manualB},
		ScoreA:  ptrInt(8),
		ScoreB:  ptrInt(7),
		Version: 2,
	}
	existing := append(append([]games.Game{}, generated...), manual)

	var staged []games.Game
	replace := true
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			event := gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour)
			event.LastGameNo = manual.GameNo
			return event, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return existing, nil
		},
		StageQualifyingGamesFunc: func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, list []games.Game) error {
			staged = append([]games.Game(nil), list...)
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
		PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: ROUNDROBIN, Replace: &replace}})
	require.NoError(t, err)
	switch resp.(type) {
	case PostEventsV1EventIdGamesGenerate200JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}

	require.Len(t, staged, len(generated)+1, "the extra out-of-scheme result is carried into the target")
	assert.Equal(t, 1, gameCountByNo(staged, manual.GameNo), "the out-of-scheme result is preserved exactly once")
	assert.Equal(t, 1, gameCountByNo(staged, completed.GameNo), "the same-slot result is preserved exactly once")

	standings := games.ComputeStandings(staged,
		games.StandingTeams(confirmedParticipations(eventID, teamIDs)),
		finalTestNames(teamIDs), nil)
	gpByTeam := map[uuid.UUID]int{}
	for _, standing := range standings {
		gpByTeam[standing.TeamID] = standing.GP
	}
	withoutManual := make([]games.Game, 0, len(staged))
	for _, g := range staged {
		if g.GameNo != manual.GameNo {
			withoutManual = append(withoutManual, g)
		}
	}
	standingsWithout := games.ComputeStandings(withoutManual,
		games.StandingTeams(confirmedParticipations(eventID, teamIDs)),
		finalTestNames(teamIDs), nil)
	gpWithout := map[uuid.UUID]int{}
	for _, standing := range standingsWithout {
		gpWithout[standing.TeamID] = standing.GP
	}
	assert.Equal(t, gpWithout[manualA]+1, gpByTeam[manualA], "standings count the preserved manual result")
	assert.Equal(t, gpWithout[manualB]+1, gpByTeam[manualB], "standings count the preserved manual result")
}

func TestReplaceRoundRobinRefusesOutOfSchemeDuplicatePairing(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	generated, err := games.GenerateRoundRobin(eventID, teamIDs, false)
	require.NoError(t, err)
	for i := range generated {
		generated[i].GameNo = i + 1
	}

	// The manual result is outside every generated slot, but its pairing is
	// still scheduled by a remaining generated row.
	manualA, manualB := *generated[0].SideA.TeamID, *generated[0].SideB.TeamID
	manual := games.Game{
		ID:      uuid.New(),
		EventID: eventID,
		GameNo:  len(generated) + 1,
		Phase:   games.GamePhaseQualifying,
		Round:   9,
		Seq:     1,
		Status:  games.GameStatusCompleted,
		SideA:   games.Side{TeamID: &manualA},
		SideB:   games.Side{TeamID: &manualB},
		ScoreA:  ptrInt(8),
		ScoreB:  ptrInt(7),
		Version: 2,
	}
	existing := append(append([]games.Game{}, generated...), manual)

	var began, staged, committed bool
	replace := true
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			event := gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour)
			event.LastGameNo = manual.GameNo
			return event, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return existing, nil
		},
		BeginQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, expectedVersion int, pending games.PendingQualifyingWrite) error {
			began = true
			return nil
		},
		StageQualifyingGamesFunc: func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, list []games.Game) error {
			staged = true
			return nil
		},
		CommitQualifyingWriteFunc: func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite) error {
			committed = true
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
		PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: ROUNDROBIN, Replace: &replace}})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1EventIdGamesGenerate409JSONResponse:
		assert.Equal(t, Conflict, r.Code)
		assert.Contains(t, r.Message, "pairs the same teams")
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	assert.False(t, began, "the duplicate-pairing check runs before Begin")
	assert.False(t, staged)
	assert.False(t, committed)
}

func TestReplaceMirroredRoundRobinPreservesOneOfTwoMeetings(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	generated, err := games.GenerateRoundRobin(eventID, teamIDs, true)
	require.NoError(t, err)
	for i := range generated {
		generated[i].GameNo = i + 1
	}

	completed := generated[0]
	completed.Status = games.GameStatusCompleted
	completed.ScoreA, completed.ScoreB = ptrInt(10), ptrInt(5)
	completed.Version = 2
	generated[0] = completed
	pair := games.UnorderedPairKey(*completed.SideA.TeamID, *completed.SideB.TeamID)
	secondMeeting := 0
	for _, g := range generated[1:] {
		if games.UnorderedPairKey(*g.SideA.TeamID, *g.SideB.TeamID) == pair {
			secondMeeting++
		}
	}
	require.Equal(t, 1, secondMeeting, "a mirrored schedule has a second meeting for the pair")

	var staged []games.Game
	mirror, replace := true, true
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			event := gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour)
			event.LastGameNo = len(generated)
			return event, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return generated, nil
		},
		StageQualifyingGamesFunc: func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, list []games.Game) error {
			staged = append([]games.Game(nil), list...)
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
		PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: ROUNDROBIN, Mirror: &mirror, Replace: &replace}})
	require.NoError(t, err)
	switch resp.(type) {
	case PostEventsV1EventIdGamesGenerate200JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}

	assert.Len(t, staged, len(generated))
	assert.Equal(t, 1, gameCountByNo(staged, completed.GameNo))
	remainingMeeting := 0
	for _, g := range staged {
		if g.GameNo == completed.GameNo {
			continue
		}
		if games.UnorderedPairKey(*g.SideA.TeamID, *g.SideB.TeamID) == pair {
			remainingMeeting++
		}
	}
	assert.Equal(t, 1, remainingMeeting, "the second mirrored meeting remains scheduled")
}

func TestReplaceSwissPreservesOutOfSchemeRecordedResultWithoutDuplicatingPriorRounds(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	names := finalTestNames(teamIDs)
	roundOne, err := games.GenerateSwissRound(context.Background(), eventID, teamIDs, names, nil, 1, nil)
	require.NoError(t, err)
	require.NotEmpty(t, roundOne)
	for i := range roundOne {
		roundOne[i].GameNo = i + 1
		roundOne[i].Status = games.GameStatusCompleted
		roundOne[i].ScoreA, roundOne[i].ScoreB = ptrInt(10), ptrInt(5)
		roundOne[i].Version = 2
	}

	manualA, manualB := *roundOne[0].SideA.TeamID, *roundOne[0].SideB.TeamID
	manual := games.Game{
		ID:      uuid.New(),
		EventID: eventID,
		GameNo:  len(roundOne) + 1,
		Phase:   games.GamePhaseQualifying,
		Round:   2,
		Seq:     99,
		Status:  games.GameStatusCompleted,
		SideA:   games.Side{TeamID: &manualA},
		SideB:   games.Side{TeamID: &manualB},
		ScoreA:  ptrInt(8),
		ScoreB:  ptrInt(7),
		Version: 2,
	}
	existing := append(append([]games.Game{}, roundOne...), manual)

	var staged []games.Game
	replace := true
	round := 2
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			event := gamesTestEvent(eventID, events.EventPhaseQualifying, -time.Hour)
			event.LastGameNo = manual.GameNo
			return event, nil
		},
		ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
			return confirmedParticipations(eventID, teamIDs), nil
		},
		ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
			return existing, nil
		},
		StageQualifyingGamesFunc: func(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, list []games.Game) error {
			staged = append([]games.Game(nil), list...)
			return nil
		},
		GetTeamFunc: testTeamNames(),
	}

	resp, err := gamesTestAPI(mock).PostEventsV1EventIdGamesGenerate(gamesCtx(),
		PostEventsV1EventIdGamesGenerateRequestObject{EventId: eventID, Body: &GenerateRequest{Format: SWISS, Round: &round, Replace: &replace}})
	require.NoError(t, err)
	switch resp.(type) {
	case PostEventsV1EventIdGamesGenerate200JSONResponse:
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}

	assert.Equal(t, 1, gameCountByNo(staged, manual.GameNo), "the out-of-scheme result is preserved exactly once")
	for _, prior := range roundOne {
		assert.Equal(t, 1, gameCountByNo(staged, prior.GameNo), "prior-round results are not duplicated")
	}

	standings := games.ComputeStandings(staged,
		games.StandingTeams(confirmedParticipations(eventID, teamIDs)),
		names, nil)
	gpByTeam := map[uuid.UUID]int{}
	for _, standing := range standings {
		gpByTeam[standing.TeamID] = standing.GP
	}
	assert.Equal(t, 2, gpByTeam[manualA], "standings count the preserved manual result")
	assert.Equal(t, 2, gpByTeam[manualB], "standings count the preserved manual result")
	for _, teamID := range teamIDs {
		if teamID == manualA || teamID == manualB {
			continue
		}
		assert.Equal(t, 1, gpByTeam[teamID], "other teams keep only their prior-round game")
	}
}
