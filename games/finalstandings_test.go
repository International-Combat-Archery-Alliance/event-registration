package games

import (
	"fmt"
	"testing"

	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func finalStandingsTestQualifying(eventID uuid.UUID, teams []uuid.UUID) []Game {
	out := make([]Game, 0, len(teams))
	for i := 0; i < len(teams)-1; i += 2 {
		a, b := teams[i], teams[i+1]
		scoreA, scoreB := 10, 5
		out = append(out, Game{
			ID:      uuid.New(),
			EventID: eventID,
			GameNo:  i/2 + 1,
			Phase:   GamePhaseQualifying,
			Round:   1,
			Seq:     i/2 + 1,
			Status:  GameStatusCompleted,
			SideA:   Side{TeamID: &a},
			SideB:   Side{TeamID: &b},
			ScoreA:  &scoreA,
			ScoreB:  &scoreB,
			Version: 1,
		})
	}
	return out
}

func finalStandingsTestParticipations(eventID uuid.UUID, ids []uuid.UUID, statuses []teams.ParticipationStatus) []StandingTeam {
	out := make([]StandingTeam, len(ids))
	for i, id := range ids {
		status := teams.ParticipationStatusConfirmed
		if i < len(statuses) && statuses[i] != "" {
			status = statuses[i]
		}
		out[i] = StandingTeam{TeamID: id, Status: status}
	}
	return out
}

func TestBuildFinalStandingsQualifyingOnly(t *testing.T) {
	eventID := uuid.New()
	teamsOrdered := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	names := map[string]string{}
	for i, id := range teamsOrdered {
		names[id.String()] = fmt.Sprintf("Team %d", i+1)
	}
	dnsTeam := uuid.New()
	names[dnsTeam.String()] = "DNS Team"

	all := finalStandingsTestQualifying(eventID, teamsOrdered)
	participants := finalStandingsTestParticipations(eventID,
		append(append([]uuid.UUID{}, teamsOrdered...), dnsTeam), nil)

	final, err := BuildFinalStandings(eventID, all, participants, names, nil, nil)
	require.NoError(t, err)
	require.Len(t, final.Entries, 5)

	assert.Equal(t, teamsOrdered[0], final.Entries[0].TeamID)
	assert.Equal(t, 1, *final.Entries[0].Placement)
	assert.Equal(t, 1, final.Entries[0].QualifyingRank)
	assert.Equal(t, 10, final.Entries[0].PF)
	assert.False(t, final.Entries[0].DNS)
	assert.Equal(t, "Team 1", final.Entries[0].TeamName)

	last := final.Entries[len(final.Entries)-1]
	assert.Equal(t, dnsTeam, last.TeamID)
	assert.Nil(t, last.Placement, "DNS entries carry no placement")
	assert.True(t, last.DNS)
	assert.Zero(t, last.QualifyingRank)
	assert.Equal(t, "DNS Team", last.TeamName)
}

func TestBuildFinalStandingsPlayoffPlacement(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	names := map[string]string{}
	for i, id := range teamIDs {
		names[id.String()] = fmt.Sprintf("Team %d", i+1)
	}
	qualifying := []Game{
		finalCompletedGame(eventID, 1, teamIDs[0], teamIDs[1], 10, 5),
		finalCompletedGame(eventID, 2, teamIDs[1], teamIDs[2], 10, 5),
		finalCompletedGame(eventID, 3, teamIDs[2], teamIDs[0], 10, 5),
	}

	bracket, err := GenerateSingleElimination(eventID, teamIDs)
	require.NoError(t, err)
	for i := range bracket {
		bracket[i].GameNo = len(qualifying) + i + 1
	}
	resolveFinalStandingsBracket(t, bracket)

	standings := ComputeStandings(qualifying, finalStandingsTestParticipations(eventID, teamIDs, nil), names, nil)
	snapshot := &BracketSnapshot{EventID: eventID, Version: 2}
	for _, standing := range standings {
		snapshot.Qualifying = append(snapshot.Qualifying, standing)
	}
	for i, teamID := range teamIDs {
		snapshot.Seeds = append(snapshot.Seeds, BracketSeed{TeamID: teamID, Seed: i + 1, QualifyingRank: i + 1})
	}

	all := append(qualifying, bracket...)
	final, err := BuildFinalStandings(eventID, all, finalStandingsTestParticipations(eventID, teamIDs, nil), names, nil, snapshot)
	require.NoError(t, err)
	require.Len(t, final.Entries, 3)
	assert.Equal(t, teamIDs[0], final.Entries[0].TeamID, "the higher seed wins every fixture")
	assert.Equal(t, 1, *final.Entries[0].Placement)
	assert.Equal(t, 2, *final.Entries[1].Placement)
	assert.Equal(t, 3, *final.Entries[2].Placement)
}

func TestBuildFinalStandingsRefusesMissingName(t *testing.T) {
	eventID := uuid.New()
	teamID := uuid.New()
	all := []Game{finalCompletedGame(eventID, 1, teamID, uuid.New(), 10, 5)}

	_, err := BuildFinalStandings(eventID, all,
		finalStandingsTestParticipations(eventID, []uuid.UUID{teamID}, nil),
		map[string]string{}, nil, nil)
	require.Error(t, err)
	var gameErr *Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, REASON_FINAL_STANDINGS, gameErr.Reason)
}

func TestBuildFinalStandingsUsesFrozenRanksAfterRename(t *testing.T) {
	eventID := uuid.New()
	teamOne, teamTwo, teamThree := uuid.New(), uuid.New(), uuid.New()
	teamIDs := []uuid.UUID{teamOne, teamTwo, teamThree}

	// Team one and team two tie on every competitive stat; NAME decides the
	// bracket-time order.
	qualifying := []Game{
		finalCompletedGame(eventID, 1, teamOne, teamThree, 10, 5),
		finalCompletedGame(eventID, 2, teamTwo, teamThree, 10, 5),
		finalCompletedGame(eventID, 3, teamOne, teamTwo, 10, 10),
	}
	bracket, err := GenerateSingleElimination(eventID, teamIDs)
	require.NoError(t, err)
	for i := range bracket {
		bracket[i].GameNo = len(qualifying) + i + 1
	}
	resolveFinalStandingsBracket(t, bracket)

	snapshot := &BracketSnapshot{EventID: eventID, Version: 2}
	for i, teamID := range teamIDs {
		snapshot.Qualifying = append(snapshot.Qualifying, TeamStanding{
			TeamRecord:     TeamRecord{TeamID: teamID},
			QualifyingRank: i + 1,
		})
		snapshot.Seeds = append(snapshot.Seeds, BracketSeed{TeamID: teamID, Seed: i + 1, QualifyingRank: i + 1})
	}

	// After the bracket commit, the names reverse the tie: a rerank would put
	// team two first. Finalization must keep the bracket-time ranks.
	names := map[string]string{
		teamOne.String():   "Zulu Original",
		teamTwo.String():   "Alpha Renamed",
		teamThree.String(): "Gamma Original",
	}
	all := append(qualifying, bracket...)
	final, err := BuildFinalStandings(eventID, all,
		finalStandingsTestParticipations(eventID, teamIDs, nil), names, nil, snapshot)
	require.NoError(t, err)
	require.Len(t, final.Entries, 3)

	byTeam := map[uuid.UUID]FinalTeamStanding{}
	for _, entry := range final.Entries {
		byTeam[entry.TeamID] = entry
	}
	assert.Equal(t, 1, byTeam[teamOne].QualifyingRank)
	require.NotNil(t, byTeam[teamOne].Placement)
	assert.Equal(t, 1, *byTeam[teamOne].Placement)
	assert.Equal(t, 2, byTeam[teamTwo].QualifyingRank)
	require.NotNil(t, byTeam[teamTwo].Placement)
	assert.Equal(t, 2, *byTeam[teamTwo].Placement)
	assert.Equal(t, 3, byTeam[teamThree].QualifyingRank)
	require.NotNil(t, byTeam[teamThree].Placement)
	assert.Equal(t, 3, *byTeam[teamThree].Placement)
}

func TestBuildFinalStandingsRejectsInconsistentFrozenRanks(t *testing.T) {
	eventID := uuid.New()
	teamOne, teamTwo, teamThree := uuid.New(), uuid.New(), uuid.New()
	names := map[string]string{
		teamOne.String():   "One",
		teamTwo.String():   "Two",
		teamThree.String(): "Three",
	}

	base := func(ranks [3]int) *BracketSnapshot {
		return &BracketSnapshot{EventID: eventID, Qualifying: []TeamStanding{
			{TeamRecord: TeamRecord{TeamID: teamOne}, QualifyingRank: ranks[0]},
			{TeamRecord: TeamRecord{TeamID: teamTwo}, QualifyingRank: ranks[1]},
			{TeamRecord: TeamRecord{TeamID: teamThree}, QualifyingRank: ranks[2]},
		}}
	}

	t.Run("placed team without a rank", func(t *testing.T) {
		_, err := BuildFinalStandings(eventID, nil,
			finalStandingsTestParticipations(eventID, []uuid.UUID{teamOne, teamTwo, teamThree}, nil),
			names, nil, base([3]int{0, 2, 3}))
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_FINAL_STANDINGS, gameErr.Reason)
	})

	t.Run("duplicate ranks", func(t *testing.T) {
		_, err := BuildFinalStandings(eventID, nil,
			finalStandingsTestParticipations(eventID, []uuid.UUID{teamOne, teamTwo, teamThree}, nil),
			names, nil, base([3]int{1, 1, 3}))
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_FINAL_STANDINGS, gameErr.Reason)
	})
}

func finalCompletedGame(eventID uuid.UUID, gameNo int, a, b uuid.UUID, scoreA, scoreB int) Game {
	return Game{
		ID:      uuid.New(),
		EventID: eventID,
		GameNo:  gameNo,
		Phase:   GamePhaseQualifying,
		Round:   1,
		Seq:     gameNo,
		Status:  GameStatusCompleted,
		SideA:   Side{TeamID: &a},
		SideB:   Side{TeamID: &b},
		ScoreA:  &scoreA,
		ScoreB:  &scoreB,
		Version: 1,
	}
}

func resolveFinalStandingsBracket(t *testing.T, bracket []Game) {
	t.Helper()

	byID := make(map[uuid.UUID]*Game, len(bracket))
	maxRound := 0
	for i := range bracket {
		byID[bracket[i].ID] = &bracket[i]
		if bracket[i].Round > maxRound {
			maxRound = bracket[i].Round
		}
	}

	for round := 1; round <= maxRound; round++ {
		for i := range bracket {
			g := &bracket[i]
			if g.Round != round {
				continue
			}
			if g.Status == GameStatusScheduled && g.SideA.Real() && g.SideB.Real() {
				g.Status = GameStatusCompleted
				scoreA, scoreB := 10, 5
				g.ScoreA, g.ScoreB = &scoreA, &scoreB
			}
			for _, change := range ResolveSlotChanges(bracket, *g) {
				target, ok := byID[change.TargetID]
				require.True(t, ok)
				var side Side
				if change.TeamID != nil {
					feederID := g.ID
					side = Side{TeamID: change.TeamID, Seed: change.Seed, AdvancedFrom: &feederID}
				}
				switch change.Slot {
				case GameSlotA:
					target.SideA = side
				case GameSlotB:
					target.SideB = side
				}
			}
		}
	}
	require.NoError(t, ValidateBracket(bracket))
	require.True(t, BracketResolved(bracket))
}
