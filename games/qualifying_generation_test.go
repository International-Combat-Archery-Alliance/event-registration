package games

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func rankedFixture(teamIDs []uuid.UUID) ([]TeamStanding, []RankedTeam) {
	standings := make([]TeamStanding, 0, len(teamIDs))
	ranked := make([]RankedTeam, 0, len(teamIDs))
	for i, teamID := range teamIDs {
		standings = append(standings, TeamStanding{
			TeamRecord:     TeamRecord{TeamID: teamID, TeamName: "Team"},
			QualifyingRank: i + 1,
		})
		ranked = append(ranked, RankedTeam{TeamID: teamID, QualifyingRank: i + 1})
	}
	return standings, ranked
}

func TestPlanBracketGeneration(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	standings, ranked := rankedFixture(teamIDs)

	snapshot, bracket, last, err := PlanBracketGeneration(eventID, 5, standings, ranked, 4, 20, nil)
	require.NoError(t, err)
	require.NoError(t, ValidateBracket(bracket))
	assert.Equal(t, eventID, snapshot.EventID)
	assert.Equal(t, 6, snapshot.Version)
	assert.Len(t, snapshot.Qualifying, 4)
	assert.Len(t, snapshot.Seeds, 4)
	assert.Equal(t, 1, snapshot.Seeds[0].Seed)
	assert.Equal(t, 20+len(bracket), last)
	for i, game := range bracket {
		assert.Equal(t, 21+i, game.GameNo)
	}
}

func TestPlanQualifyingGenerationRoundRobin(t *testing.T) {
	eventID := uuid.New()
	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	req := QualifyingGenerationRequest{Format: QualifyingRoundRobin}

	schedule, err := PlanQualifyingGeneration(context.Background(), eventID, req, nil, teamIDs, nil, 1, nil, nil)
	require.NoError(t, err)
	require.Len(t, schedule.Games, 6)
	require.NoError(t, ValidateQualifyingStage(eventID, schedule.Games))
	for i, game := range schedule.Games {
		assert.Equal(t, i+1, game.GameNo)
	}
}

func TestPlanPlayoffSideOverride(t *testing.T) {
	eventID := uuid.New()
	a, b, c, d, replacement := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	nextID := uuid.New()
	standings, _ := rankedFixture([]uuid.UUID{a, b, c, d, replacement})
	snapshot := BracketSnapshot{EventID: eventID, Version: 2, Qualifying: standings}

	stored := Game{
		ID:         uuid.New(),
		EventID:    eventID,
		GameNo:     3,
		Phase:      GamePhasePlayoff,
		Round:      2,
		Seq:        1,
		Status:     GameStatusScheduled,
		SideA:      Side{TeamID: &a},
		SideB:      Side{TeamID: &b},
		NextGameID: &nextID,
		Version:    1,
	}
	nextSlot := GameSlotA
	stored.NextGameSlot = &nextSlot
	updated := stored
	updated.Version = 2

	other := Game{
		ID:      uuid.New(),
		EventID: eventID,
		GameNo:  4,
		Phase:   GamePhasePlayoff,
		Round:   2,
		Seq:     2,
		Status:  GameStatusScheduled,
		SideA:   Side{TeamID: &c},
		SideB:   Side{TeamID: &d},
		Version: 1,
	}
	bracket := []Game{stored, other}

	t.Run("replacement is unranked and preserves feeder links", func(t *testing.T) {
		got, err := PlanPlayoffSideOverride(snapshot, bracket, stored, updated, PlayoffSideEdits{
			SideA: PlayoffSideEdit{TeamID: &replacement},
			SideB: PlayoffSideEdit{TeamID: &b},
		})
		require.NoError(t, err)
		assert.Equal(t, replacement, *got.SideA.TeamID)
		assert.Nil(t, got.SideA.Seed)
		assert.Equal(t, b, *got.SideB.TeamID)
		assert.Equal(t, stored.NextGameID, got.NextGameID)
	})

	t.Run("team active elsewhere is refused", func(t *testing.T) {
		_, err := PlanPlayoffSideOverride(snapshot, bracket, stored, updated, PlayoffSideEdits{
			SideA: PlayoffSideEdit{TeamID: &c},
			SideB: PlayoffSideEdit{TeamID: &b},
		})
		require.ErrorContains(t, err, "still active")
	})

	t.Run("played downstream game is refused", func(t *testing.T) {
		played := other
		played.ID = nextID
		played.Status = GameStatusCompleted
		played.ScoreA, played.ScoreB = intPtr(7), intPtr(3)
		_, err := PlanPlayoffSideOverride(snapshot, []Game{stored, played}, stored, updated, PlayoffSideEdits{
			SideA: PlayoffSideEdit{TeamID: &replacement},
			SideB: PlayoffSideEdit{TeamID: &b},
		})
		require.ErrorContains(t, err, "downstream game")
	})

	t.Run("nil clears the side", func(t *testing.T) {
		got, err := PlanPlayoffSideOverride(snapshot, bracket, stored, updated, PlayoffSideEdits{
			SideA: PlayoffSideEdit{},
			SideB: PlayoffSideEdit{TeamID: &b},
		})
		require.NoError(t, err)
		assert.Nil(t, got.SideA.TeamID)
	})
}
