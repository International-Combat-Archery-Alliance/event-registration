package games

import (
	"fmt"
	"math/bits"
	"sort"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// playoffSeeds builds N seeds in rank order and the reverse mapping used to
// label sides as ranks in fixture assertions.
func playoffSeeds(n int) ([]uuid.UUID, map[uuid.UUID]int) {
	seeds := make([]uuid.UUID, n)
	rank := make(map[uuid.UUID]int, n)
	for i := range seeds {
		seeds[i] = uuid.New()
		rank[seeds[i]] = i + 1
	}
	return seeds, rank
}

func sideLabel(side Side, rank map[uuid.UUID]int) string {
	switch {
	case side.IsBye:
		return "B"
	case side.TeamID == nil:
		return "TBD"
	default:
		return fmt.Sprintf("%d", rank[*side.TeamID])
	}
}

func gamesInRound(games []Game, round int) []Game {
	var out []Game
	for _, g := range games {
		if g.Round == round {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}

func gameAt(games []Game, round, seq int) (Game, bool) {
	for _, g := range games {
		if g.Round == round && g.Seq == seq {
			return g, true
		}
	}
	return Game{}, false
}

func bracketRounds(n int) int {
	return bits.Len(uint(n - 1))
}

func TestGenerateSingleEliminationRoundOneFixtures(t *testing.T) {
	cases := []struct {
		n        int
		want     []string
		byeSeeds []int
	}{
		{3, []string{"1vB", "2v3"}, []int{1}},
		{4, []string{"1v4", "2v3"}, nil},
		{5, []string{"1vB", "4v5", "3vB", "2vB"}, []int{1, 2, 3}},
		{6, []string{"1vB", "4v5", "3v6", "2vB"}, []int{1, 2}},
		{7, []string{"1vB", "4v5", "3v6", "2v7"}, []int{1}},
		{8, []string{"1v8", "4v5", "3v6", "2v7"}, nil},
		{9, []string{"1vB", "8v9", "5vB", "4vB", "3vB", "6vB", "7vB", "2vB"}, []int{1, 2, 3, 4, 5, 6, 7}},
		{10, []string{"1vB", "8v9", "5vB", "4vB", "3vB", "6vB", "7v10", "2vB"}, []int{1, 2, 3, 4, 5, 6}},
		{11, []string{"1vB", "8v9", "5vB", "4vB", "3vB", "6v11", "7v10", "2vB"}, []int{1, 2, 3, 4, 5}},
		{12, []string{"1vB", "8v9", "5v12", "4vB", "3vB", "6v11", "7v10", "2vB"}, []int{1, 2, 3, 4}},
		{13, []string{"1vB", "8v9", "5v12", "4v13", "3vB", "6v11", "7v10", "2vB"}, []int{1, 2, 3}},
		{14, []string{"1vB", "8v9", "5v12", "4v13", "3v14", "6v11", "7v10", "2vB"}, []int{1, 2}},
		{15, []string{"1vB", "8v9", "5v12", "4v13", "3v14", "6v11", "7v10", "2v15"}, []int{1}},
		{16, []string{"1v16", "8v9", "5v12", "4v13", "3v14", "6v11", "7v10", "2v15"}, nil},
	}

	for _, tc := range cases {
		t.Run(fmt.Sprintf("N=%d", tc.n), func(t *testing.T) {
			eventID := uuid.New()
			seeds, rank := playoffSeeds(tc.n)
			games, err := GenerateSingleElimination(eventID, seeds)
			require.NoError(t, err)

			rounds := bracketRounds(tc.n)
			size := 1 << rounds

			var got []string
			var byeSeeds []int
			for _, g := range games {
				assert.NotEqual(t, uuid.Nil, g.ID)
				assert.Equal(t, eventID, g.EventID)
				assert.Equal(t, GamePhasePlayoff, g.Phase)
				assert.Equal(t, 1, g.Version)
				assert.Equal(t, 0, g.GameNo)
				validateDraft(t, g)

				if g.Round != 1 {
					continue
				}
				got = append(got, sideLabel(g.SideA, rank)+"v"+sideLabel(g.SideB, rank))
				hasByeSide := g.SideA.IsBye || g.SideB.IsBye
				assert.Equal(t, hasByeSide, g.Status == GameStatusBye,
					"round-one game is BYE exactly when a side has no opponent")

				if g.Status == GameStatusBye {
					assert.NotEqual(t, g.SideA.IsBye, g.SideB.IsBye, "exactly one bye side")
					for _, side := range []Side{g.SideA, g.SideB} {
						if side.Real() {
							byeSeeds = append(byeSeeds, rank[*side.TeamID])
						}
					}
				}
			}
			sort.Ints(byeSeeds)

			assert.Equal(t, tc.want, got, "round-one pairing sequence")
			assert.Equal(t, tc.byeSeeds, byeSeeds, "seeds receiving a bye")
			assert.Equal(t, size-tc.n, len(byeSeeds), "bye count")
			assert.Len(t, games, size-1+boolToInt(tc.n >= 4), "championship games plus optional third place")

			for round := 1; round <= rounds; round++ {
				roundGames := gamesInRound(games, round)
				assert.Len(t, roundGames, size>>round, "round %d size", round)
				for i, g := range roundGames {
					assert.Equal(t, i+1, g.Seq, "round %d seq order", round)
				}
			}
			if tc.n >= 4 {
				assert.Len(t, gamesInRound(games, rounds+1), 1, "third-place round")
			} else {
				assert.Empty(t, gamesInRound(games, rounds+1), "no third-place game for a three-seed field")
			}

			require.NoError(t, ValidateBracket(games))
		})
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestGenerateSingleEliminationByes(t *testing.T) {
	cases := []struct {
		n    int
		want []int
	}{
		{5, []int{1, 2, 3}},
		{6, []int{1, 2}},
		{9, []int{1, 2, 3, 4, 5, 6, 7}},
		{12, []int{1, 2, 3, 4}},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("N=%d", tc.n), func(t *testing.T) {
			seeds, rank := playoffSeeds(tc.n)
			games, err := GenerateSingleElimination(uuid.New(), seeds)
			require.NoError(t, err)

			var got []int
			for _, g := range gamesInRound(games, 1) {
				if g.Status != GameStatusBye {
					continue
				}
				real, ok := Winner(g)
				require.True(t, ok)
				got = append(got, rank[real])
			}
			sort.Ints(got)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, (1<<bracketRounds(tc.n))-tc.n, len(got))
		})
	}
}

func TestGenerateSingleEliminationPrefill(t *testing.T) {
	t.Run("N=6 semifinal one is seed one against TBD", func(t *testing.T) {
		seeds, rank := playoffSeeds(6)
		games, err := GenerateSingleElimination(uuid.New(), seeds)
		require.NoError(t, err)

		semi, ok := gameAt(games, 2, 1)
		require.True(t, ok)
		assert.Equal(t, 1, rank[*semi.SideA.TeamID])
		assert.Nil(t, semi.SideB.TeamID)
		assert.False(t, semi.SideB.IsBye)
	})

	t.Run("N=5 semifinal two is fully prefilled 3v2", func(t *testing.T) {
		seeds, rank := playoffSeeds(5)
		games, err := GenerateSingleElimination(uuid.New(), seeds)
		require.NoError(t, err)

		semi, ok := gameAt(games, 2, 2)
		require.True(t, ok)
		assert.Equal(t, 3, rank[*semi.SideA.TeamID])
		assert.Equal(t, 2, rank[*semi.SideB.TeamID])
	})

	t.Run("N=3 final has seed one prefilled and a TBD side", func(t *testing.T) {
		seeds, rank := playoffSeeds(3)
		games, err := GenerateSingleElimination(uuid.New(), seeds)
		require.NoError(t, err)

		final, ok := gameAt(games, 2, 1)
		require.True(t, ok)
		assert.Equal(t, 1, rank[*final.SideA.TeamID])
		assert.Nil(t, final.SideB.TeamID)
		assert.False(t, final.SideB.IsBye)
	})
}

func TestGenerateSingleEliminationLinks(t *testing.T) {
	seeds, _ := playoffSeeds(8)
	games, err := GenerateSingleElimination(uuid.New(), seeds)
	require.NoError(t, err)

	roundOne := func(seq int) Game {
		g, ok := gameAt(games, 1, seq)
		require.True(t, ok)
		return g
	}
	required := func(round, seq int) Game {
		g, ok := gameAt(games, round, seq)
		require.True(t, ok)
		return g
	}

	g11, g12, g13, g14 := roundOne(1), roundOne(2), roundOne(3), roundOne(4)
	semi1, semi2 := required(2, 1), required(2, 2)
	final := required(3, 1)

	t.Run("round one feeds the semifinals by bracket position", func(t *testing.T) {
		assert.Equal(t, semi1.ID, *g11.NextGameID)
		assert.Equal(t, GameSlotA, *g11.NextGameSlot)
		assert.Equal(t, semi1.ID, *g12.NextGameID)
		assert.Equal(t, GameSlotB, *g12.NextGameSlot)
		assert.Equal(t, semi2.ID, *g13.NextGameID)
		assert.Equal(t, GameSlotA, *g13.NextGameSlot)
		assert.Equal(t, semi2.ID, *g14.NextGameID)
		assert.Equal(t, GameSlotB, *g14.NextGameSlot)
	})

	t.Run("semifinals feed the final", func(t *testing.T) {
		assert.Equal(t, final.ID, *semi1.NextGameID)
		assert.Equal(t, GameSlotA, *semi1.NextGameSlot)
		assert.Equal(t, final.ID, *semi2.NextGameID)
		assert.Equal(t, GameSlotB, *semi2.NextGameSlot)
		assert.Equal(t, g11.ID, *semi1.PrevAID)
		assert.Equal(t, g12.ID, *semi1.PrevBID)
		assert.Equal(t, g13.ID, *semi2.PrevAID)
		assert.Equal(t, g14.ID, *semi2.PrevBID)
	})

	t.Run("final has prev links and no onward edge", func(t *testing.T) {
		assert.Equal(t, semi1.ID, *final.PrevAID)
		assert.Equal(t, semi2.ID, *final.PrevBID)
		assert.Nil(t, final.NextGameID)
		assert.Nil(t, final.NextGameSlot)
		assert.Nil(t, final.LoserNextGameID)
		assert.Nil(t, final.LoserNextGameSlot)
	})

	t.Run("every championship game but the final advances a winner", func(t *testing.T) {
		for _, g := range games {
			switch g.Round {
			case 3:
				assert.Nil(t, g.NextGameID, "final has no winner edge")
			case 4:
				assert.Nil(t, g.NextGameID, "third-place game has no winner edge")
			default:
				assert.NotNil(t, g.NextGameID, "round %d seq %d", g.Round, g.Seq)
				assert.NotNil(t, g.NextGameSlot)
			}
		}
	})
}

func TestGenerateSingleEliminationThirdPlaceGame(t *testing.T) {
	for _, n := range []int{3, 4, 5, 8, 9, 16} {
		t.Run(fmt.Sprintf("N=%d", n), func(t *testing.T) {
			seeds, _ := playoffSeeds(n)
			games, err := GenerateSingleElimination(uuid.New(), seeds)
			require.NoError(t, err)
			rounds := bracketRounds(n)

			thirds := 0
			for _, g := range games {
				if thirdPlaceGame(g) {
					thirds++
				}
			}

			if n == 3 {
				assert.Zero(t, thirds)
				assert.Empty(t, gamesInRound(games, rounds+1))
				return
			}

			require.Equal(t, 1, thirds)
			third := gamesInRound(games, rounds+1)
			require.Len(t, third, 1)
			thirdGame := third[0]
			assert.Equal(t, 1, thirdGame.Seq)
			assert.Equal(t, GameStatusScheduled, thirdGame.Status)
			assert.Nil(t, thirdGame.SideA.TeamID)
			assert.Nil(t, thirdGame.SideB.TeamID)
			assert.False(t, thirdGame.SideA.IsBye)
			assert.False(t, thirdGame.SideB.IsBye)

			semi1, ok := gameAt(games, rounds-1, 1)
			require.True(t, ok)
			semi2, ok := gameAt(games, rounds-1, 2)
			require.True(t, ok)

			assert.Equal(t, semi1.ID, *thirdGame.PrevAID)
			assert.Equal(t, GameFeedLoser, thirdGame.PrevAOutcome)
			assert.Equal(t, semi2.ID, *thirdGame.PrevBID)
			assert.Equal(t, GameFeedLoser, thirdGame.PrevBOutcome)

			assert.Equal(t, thirdGame.ID, *semi1.LoserNextGameID)
			assert.Equal(t, GameSlotA, *semi1.LoserNextGameSlot)
			assert.Equal(t, thirdGame.ID, *semi2.LoserNextGameID)
			assert.Equal(t, GameSlotB, *semi2.LoserNextGameSlot)

			// Semifinal winners still go to the final.
			final, ok := gameAt(games, rounds, 1)
			require.True(t, ok)
			assert.Equal(t, final.ID, *semi1.NextGameID)
			assert.Equal(t, final.ID, *semi2.NextGameID)

			assert.Nil(t, thirdGame.NextGameID)
			assert.Nil(t, thirdGame.NextGameSlot)
			assert.Nil(t, thirdGame.LoserNextGameID)
			assert.Nil(t, thirdGame.LoserNextGameSlot)
			assert.Nil(t, final.LoserNextGameID, "the final has no loser edge")
			assert.Nil(t, final.LoserNextGameSlot)
		})
	}
}

func TestGameFeedOutcome(t *testing.T) {
	assert.True(t, GameFeedWinner.Valid())
	assert.True(t, GameFeedLoser.Valid())
	assert.False(t, GameFeedOutcome("").Valid())
	assert.False(t, GameFeedOutcome("BOGUS").Valid())

	assert.Equal(t, GameFeedWinner, GameFeedOutcome("").OrWinner())
	assert.Equal(t, GameFeedWinner, GameFeedWinner.OrWinner())
	assert.Equal(t, GameFeedLoser, GameFeedLoser.OrWinner())
}

func TestWinnerLoser(t *testing.T) {
	type outcomeCase struct {
		name       string
		status     GameStatus
		scoreA     *int
		scoreB     *int
		forfeit    *GameSlot
		byeSide    *GameSlot
		wantWinner *GameSlot
		wantLoser  *GameSlot
	}

	cases := []outcomeCase{
		{name: "completed higher A wins", status: GameStatusCompleted, scoreA: intPtr(10), scoreB: intPtr(8), wantWinner: slotPtr(GameSlotA), wantLoser: slotPtr(GameSlotB)},
		{name: "completed higher B wins", status: GameStatusCompleted, scoreA: intPtr(8), scoreB: intPtr(10), wantWinner: slotPtr(GameSlotB), wantLoser: slotPtr(GameSlotA)},
		{name: "playoff draw has no winner", status: GameStatusCompleted, scoreA: intPtr(9), scoreB: intPtr(9)},
		{name: "forfeit A means B wins", status: GameStatusForfeit, forfeit: slotPtr(GameSlotA), wantWinner: slotPtr(GameSlotB), wantLoser: slotPtr(GameSlotA)},
		{name: "forfeit B means A wins", status: GameStatusForfeit, forfeit: slotPtr(GameSlotB), wantWinner: slotPtr(GameSlotA), wantLoser: slotPtr(GameSlotB)},
		{name: "bye on side B advances A", status: GameStatusBye, byeSide: slotPtr(GameSlotB), wantWinner: slotPtr(GameSlotA)},
		{name: "bye on side A advances B", status: GameStatusBye, byeSide: slotPtr(GameSlotA), wantWinner: slotPtr(GameSlotB)},
		{name: "double forfeit has no winner", status: GameStatusDoubleForfeit},
		{name: "cancelled has no winner", status: GameStatusCancelled},
		{name: "scheduled has no winner", status: GameStatusScheduled},
		{name: "in progress never advances", status: GameStatusInProgress, scoreA: intPtr(5), scoreB: intPtr(2)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, b := testTeams()
			g := Game{
				ID:          uuid.New(),
				EventID:     uuid.New(),
				GameNo:      1,
				Phase:       GamePhasePlayoff,
				Round:       1,
				Seq:         1,
				Status:      tc.status,
				SideA:       realSide(a),
				SideB:       realSide(b),
				ScoreA:      tc.scoreA,
				ScoreB:      tc.scoreB,
				ForfeitSide: tc.forfeit,
				Version:     1,
			}
			if tc.byeSide != nil {
				if *tc.byeSide == GameSlotA {
					g.SideA = Side{IsBye: true}
				} else {
					g.SideB = Side{IsBye: true}
				}
			}

			teamAt := func(slot GameSlot) uuid.UUID {
				if slot == GameSlotA {
					return a
				}
				return b
			}

			winner, winnerOK := Winner(g)
			if tc.wantWinner == nil {
				assert.False(t, winnerOK, "no winner")
			} else {
				require.True(t, winnerOK)
				assert.Equal(t, teamAt(*tc.wantWinner), winner)
			}

			loser, loserOK := Loser(g)
			if tc.wantLoser == nil {
				assert.False(t, loserOK, "no loser")
			} else {
				require.True(t, loserOK)
				assert.Equal(t, teamAt(*tc.wantLoser), loser)
			}
		})
	}
}

func TestPlanResultWrite(t *testing.T) {
	next, loserNext := uuid.New(), uuid.New()
	slotA, slotB := GameSlotA, GameSlotB

	targets := func() []Game {
		return []Game{
			{ID: next, Phase: GamePhasePlayoff, Round: 2, Seq: 1, Status: GameStatusScheduled, Version: 5},
			{ID: loserNext, Phase: GamePhasePlayoff, Round: 3, Seq: 1, Status: GameStatusScheduled, Version: 7},
		}
	}

	withEdges := func(status GameStatus) Game {
		a, b := testTeams()
		return Game{
			ID:                uuid.New(),
			EventID:           uuid.New(),
			GameNo:            1,
			Phase:             GamePhasePlayoff,
			Round:             1,
			Seq:               1,
			Status:            status,
			SideA:             realSide(a),
			SideB:             realSide(b),
			ScoreA:            intPtr(11),
			ScoreB:            intPtr(7),
			NextGameID:        &next,
			NextGameSlot:      &slotA,
			LoserNextGameID:   &loserNext,
			LoserNextGameSlot: &slotB,
			Version:           1,
		}
	}

	t.Run("completed advances winner then loser", func(t *testing.T) {
		g := withEdges(GameStatusCompleted)
		advances, champion, err := PlanResultWrite(targets(), g)
		require.NoError(t, err)
		require.Len(t, advances, 2)
		assert.Equal(t, next, advances[0].TargetID)
		assert.Equal(t, GameSlotA, advances[0].Slot)
		assert.Equal(t, *g.SideA.TeamID, advances[0].TeamID)
		assert.Equal(t, 5, advances[0].TargetVersion)
		assert.Equal(t, loserNext, advances[1].TargetID)
		assert.Equal(t, GameSlotB, advances[1].Slot)
		assert.Equal(t, *g.SideB.TeamID, advances[1].TeamID)
		assert.Equal(t, 7, advances[1].TargetVersion)
		assert.Nil(t, champion.Set)
		assert.False(t, champion.Clear)
	})

	t.Run("forfeit advances winner then loser", func(t *testing.T) {
		g := withEdges(GameStatusForfeit)
		g.ForfeitSide = slotPtr(GameSlotB)
		advances, _, err := PlanResultWrite(targets(), g)
		require.NoError(t, err)
		require.Len(t, advances, 2)
		assert.Equal(t, *g.SideA.TeamID, advances[0].TeamID)
		assert.Equal(t, next, advances[0].TargetID)
		assert.Equal(t, *g.SideB.TeamID, advances[1].TeamID)
		assert.Equal(t, loserNext, advances[1].TargetID)
	})

	t.Run("loser fills only when its edge is set", func(t *testing.T) {
		g := withEdges(GameStatusCompleted)
		g.LoserNextGameID = nil
		g.LoserNextGameSlot = nil
		advances, _, err := PlanResultWrite(targets(), g)
		require.NoError(t, err)
		require.Len(t, advances, 1)
		assert.Equal(t, next, advances[0].TargetID)
	})

	for _, status := range []GameStatus{
		GameStatusScheduled, GameStatusInProgress, GameStatusDoubleForfeit,
		GameStatusCancelled, GameStatusBye,
	} {
		t.Run(string(status)+" never advances", func(t *testing.T) {
			advances, _, err := PlanResultWrite(targets(), withEdges(status))
			require.NoError(t, err)
			assert.Empty(t, advances)
		})
	}

	t.Run("in progress explicitly never advances despite live scores", func(t *testing.T) {
		g := withEdges(GameStatusInProgress)
		advances, _, err := PlanResultWrite(targets(), g)
		require.NoError(t, err)
		assert.Empty(t, advances)
		_, ok := Winner(g)
		assert.False(t, ok)
		_, ok = Loser(g)
		assert.False(t, ok)
	})

	t.Run("completed final sets the champion", func(t *testing.T) {
		a, b := testTeams()
		final := Game{
			ID:      uuid.New(),
			Phase:   GamePhasePlayoff,
			Round:   2,
			Seq:     1,
			Status:  GameStatusCompleted,
			SideA:   realSide(a),
			SideB:   realSide(b),
			ScoreA:  intPtr(10),
			ScoreB:  intPtr(4),
			Version: 1,
		}
		advances, champion, err := PlanResultWrite([]Game{final}, final)
		require.NoError(t, err)
		assert.Empty(t, advances)
		require.NotNil(t, champion.Set)
		assert.Equal(t, a, *champion.Set)
		assert.False(t, champion.Clear)
	})

	t.Run("retracted final clears the champion", func(t *testing.T) {
		a, b := testTeams()
		final := Game{
			ID:      uuid.New(),
			Phase:   GamePhasePlayoff,
			Round:   2,
			Seq:     1,
			Status:  GameStatusScheduled,
			SideA:   realSide(a),
			SideB:   realSide(b),
			Version: 1,
		}
		_, champion, err := PlanResultWrite([]Game{final}, final)
		require.NoError(t, err)
		assert.Nil(t, champion.Set)
		assert.True(t, champion.Clear)
	})
}

func TestTrimPlayoffSeeds(t *testing.T) {
	ranked := func(n int) []RankedTeam {
		out := make([]RankedTeam, n)
		for i := range out {
			out[i] = RankedTeam{TeamID: uuid.New(), QualifyingRank: i + 1}
		}
		return out
	}

	t.Run("field truncates to its size", func(t *testing.T) {
		teams := ranked(8)
		seeds, err := TrimPlayoffSeeds(teams, 4)
		require.NoError(t, err)
		require.Len(t, seeds, 4)
		for i := range seeds {
			assert.Equal(t, teams[i].TeamID, seeds[i])
		}
	})

	t.Run("field size outside the supported range is invalid", func(t *testing.T) {
		_, err := TrimPlayoffSeeds(ranked(8), MinPlayoffTeams-1)
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_INVALID_SCHEDULE, gameErr.Reason)
	})

	t.Run("too few qualified teams is unavailable", func(t *testing.T) {
		_, err := TrimPlayoffSeeds(ranked(MinPlayoffTeams-1), MinPlayoffTeams)
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_PLAYOFF_FIELD_UNAVAILABLE, gameErr.Reason)
		assert.Contains(t, gameErr.Message, "only 2 are qualified")
	})

	t.Run("requested field larger than the qualified field is unavailable", func(t *testing.T) {
		_, err := TrimPlayoffSeeds(ranked(4), 8)
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_PLAYOFF_FIELD_UNAVAILABLE, gameErr.Reason)
		assert.Contains(t, gameErr.Message, "only 4 are qualified")
	})

	t.Run("field above the maximum is invalid", func(t *testing.T) {
		_, err := TrimPlayoffSeeds(ranked(MaxPlayoffTeams+1), MaxPlayoffTeams+1)
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_INVALID_SCHEDULE, gameErr.Reason)
	})
}

func TestChampion(t *testing.T) {
	seeds, _ := playoffSeeds(8)
	games, err := GenerateSingleElimination(uuid.New(), seeds)
	require.NoError(t, err)
	rounds := bracketRounds(8)

	final, ok := gameAt(games, rounds, 1)
	require.True(t, ok)
	third, ok := gameAt(games, rounds+1, 1)
	require.True(t, ok)

	t.Run("unresolved final has no champion", func(t *testing.T) {
		_, ok := Champion(games)
		assert.False(t, ok)
	})

	t.Run("resolved final yields its winner, not the third-place winner", func(t *testing.T) {
		champion, challenger, thirdWinner, fourth := uuid.New(), uuid.New(), uuid.New(), uuid.New()
		mutated := append([]Game{}, games...)
		for i := range mutated {
			switch mutated[i].ID {
			case final.ID:
				mutated[i].Status = GameStatusCompleted
				mutated[i].SideA = realSide(champion)
				mutated[i].SideB = realSide(challenger)
				mutated[i].ScoreA, mutated[i].ScoreB = intPtr(10), intPtr(4)
			case third.ID:
				mutated[i].Status = GameStatusCompleted
				mutated[i].SideA = realSide(thirdWinner)
				mutated[i].SideB = realSide(fourth)
				mutated[i].ScoreA, mutated[i].ScoreB = intPtr(9), intPtr(2)
			}
		}

		got, ok := Champion(mutated)
		require.True(t, ok)
		assert.Equal(t, champion, got)
	})
}

func TestIsFinal(t *testing.T) {
	seeds, _ := playoffSeeds(8)
	bracket, err := GenerateSingleElimination(uuid.New(), seeds)
	require.NoError(t, err)
	rounds := bracketRounds(8)
	final, ok := gameAt(bracket, rounds, 1)
	require.True(t, ok)
	third, ok := gameAt(bracket, rounds+1, 1)
	require.True(t, ok)

	for _, g := range bracket {
		switch g.ID {
		case final.ID:
			assert.True(t, IsFinal(g), "the championship game is the final")
		case third.ID:
			assert.False(t, IsFinal(g), "the third-place game is not the final")
		default:
			assert.False(t, IsFinal(g), "round %d seq %d is not the final", g.Round, g.Seq)
		}
	}

	t.Run("a qualifying game is never the final", func(t *testing.T) {
		assert.False(t, IsFinal(validScheduledGame()))
	})
}

func TestGameValidateFeedMetadata(t *testing.T) {
	playoff := func() Game {
		g := validScheduledGame()
		g.Phase = GamePhasePlayoff
		g.SideA, g.SideB = Side{}, Side{}
		return g
	}

	t.Run("valid loser path and outcome metadata pass", func(t *testing.T) {
		g := playoff()
		next, loserNext := uuid.New(), uuid.New()
		nextSlot, loserSlot := GameSlotA, GameSlotB
		g.NextGameID, g.NextGameSlot = &next, &nextSlot
		g.LoserNextGameID, g.LoserNextGameSlot = &loserNext, &loserSlot
		g.PrevAID = &next
		g.PrevAOutcome = GameFeedLoser
		require.NoError(t, g.Validate())
	})

	t.Run("loser edge without winner edge refused", func(t *testing.T) {
		g := playoff()
		loserNext, loserSlot := uuid.New(), GameSlotB
		g.LoserNextGameID, g.LoserNextGameSlot = &loserNext, &loserSlot
		require.Error(t, g.Validate())
	})

	t.Run("outcome without feeder refused", func(t *testing.T) {
		g := playoff()
		g.PrevAOutcome = GameFeedWinner
		require.Error(t, g.Validate())

		g = playoff()
		g.PrevBOutcome = GameFeedLoser
		require.Error(t, g.Validate())
	})

	t.Run("loser metadata on a qualifying game refused", func(t *testing.T) {
		a, b := testTeams()
		g := validScheduledGame()
		g.SideA, g.SideB = realSide(a), realSide(b)
		next, loserNext := uuid.New(), uuid.New()
		nextSlot, loserSlot := GameSlotA, GameSlotB
		g.NextGameID, g.NextGameSlot = &next, &nextSlot
		g.LoserNextGameID, g.LoserNextGameSlot = &loserNext, &loserSlot
		require.Error(t, g.Validate(), "a QUALIFYING game cannot carry a loser path")

		g = validScheduledGame()
		g.SideA, g.SideB = realSide(a), realSide(b)
		g.PrevAID = &next
		g.PrevAOutcome = GameFeedLoser
		require.Error(t, g.Validate(), "a QUALIFYING game cannot carry outcome metadata")
	})

	t.Run("invalid outcome and loser slot refused", func(t *testing.T) {
		g := playoff()
		g.PrevAID = ptrUUID(uuid.New())
		g.PrevAOutcome = GameFeedOutcome("BOGUS")
		require.Error(t, g.Validate())

		g = playoff()
		next, loserNext := uuid.New(), uuid.New()
		nextSlot := GameSlotA
		bogus := GameSlot("C")
		g.NextGameID, g.NextGameSlot = &next, &nextSlot
		g.LoserNextGameID, g.LoserNextGameSlot = &loserNext, &bogus
		require.Error(t, g.Validate())
	})
}

func ptrUUID(id uuid.UUID) *uuid.UUID {
	return &id
}

func TestGenerateSingleEliminationInputErrors(t *testing.T) {
	eventID := uuid.New()

	for _, tc := range []struct {
		name  string
		seeds []uuid.UUID
	}{
		{"empty", nil},
		{"one seed", field(1)},
		{"two seeds", field(2)},
		{"oversized field", field(17)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := GenerateSingleElimination(eventID, tc.seeds)
			require.Error(t, err)
			var gameErr *Error
			require.ErrorAs(t, err, &gameErr)
			assert.Equal(t, REASON_INVALID_SCHEDULE, gameErr.Reason)
		})
	}

	t.Run("duplicate seeds rejected", func(t *testing.T) {
		dup := uuid.New()
		_, err := GenerateSingleElimination(eventID, []uuid.UUID{dup, uuid.New(), dup})
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_INVALID_SCHEDULE, gameErr.Reason)
	})
}

func TestGenerateSingleEliminationDeterministic(t *testing.T) {
	seeds, rank := playoffSeeds(9)
	eventID := uuid.New()

	first, err := GenerateSingleElimination(eventID, seeds)
	require.NoError(t, err)
	second, err := GenerateSingleElimination(eventID, seeds)
	require.NoError(t, err)

	require.Equal(t, bracketShape(first, rank), bracketShape(second, rank),
		"same seeds must produce the same bracket structure even though IDs differ")

	firstIDs := map[uuid.UUID]struct{}{}
	for _, g := range first {
		firstIDs[g.ID] = struct{}{}
	}
	for _, g := range second {
		_, reused := firstIDs[g.ID]
		assert.False(t, reused, "each generation mints fresh game IDs")
	}
}

// setGameResult marks an existing game COMPLETED. A uuid.Nil side leaves the
// generated side in place (round one already carries its seeds).
func setGameResult(t *testing.T, games []Game, round, seq int, a, b uuid.UUID, scoreA, scoreB int) {
	t.Helper()
	for i := range games {
		if games[i].Round != round || games[i].Seq != seq {
			continue
		}
		games[i].Status = GameStatusCompleted
		if a != uuid.Nil {
			games[i].SideA = realSide(a)
		}
		if b != uuid.Nil {
			games[i].SideB = realSide(b)
		}
		games[i].ScoreA, games[i].ScoreB = intPtr(scoreA), intPtr(scoreB)
		return
	}
	t.Fatalf("game round=%d seq=%d not found", round, seq)
}

// resolveEightBracket produces a fully resolved N=8 bracket: the top four
// seeds win round one, seed 1 beats seed 4 and seed 2 beats seed 3 in the
// semifinals, seed 1 beats seed 2 in the final, and seed 4 beats seed 3 for
// third.
func resolveEightBracket(t *testing.T) ([]Game, []uuid.UUID) {
	t.Helper()
	seeds, _ := playoffSeeds(8)
	games, err := GenerateSingleElimination(uuid.New(), seeds)
	require.NoError(t, err)
	s := seeds

	setGameResult(t, games, 1, 1, uuid.Nil, uuid.Nil, 10, 2)
	setGameResult(t, games, 1, 2, uuid.Nil, uuid.Nil, 10, 2)
	setGameResult(t, games, 1, 3, uuid.Nil, uuid.Nil, 10, 2)
	setGameResult(t, games, 1, 4, uuid.Nil, uuid.Nil, 10, 2)
	setGameResult(t, games, 2, 1, s[0], s[3], 10, 4)
	setGameResult(t, games, 2, 2, s[2], s[1], 4, 10)
	setGameResult(t, games, 3, 1, s[0], s[1], 10, 6)
	setGameResult(t, games, 4, 1, s[3], s[2], 10, 7)
	return games, seeds
}

func placementMap(placements []TeamPlacement) map[uuid.UUID]int {
	out := make(map[uuid.UUID]int, len(placements))
	for _, p := range placements {
		out[p.TeamID] = p.Placement
	}
	return out
}

func placementTeamIDs(placements []TeamPlacement) []uuid.UUID {
	out := make([]uuid.UUID, len(placements))
	for i, p := range placements {
		out[i] = p.TeamID
	}
	return out
}

func TestComputePlacementN8(t *testing.T) {
	games, seeds := resolveEightBracket(t)
	s := seeds
	// Deliberately scramble qualifying rank relative to bracket position.
	ranks := map[uuid.UUID]int{
		s[0]: 5, s[1]: 3, s[2]: 8, s[3]: 1,
		s[4]: 7, s[5]: 2, s[6]: 6, s[7]: 4,
	}
	qualifying := make([]RankedTeam, 0, len(s))
	for _, id := range s {
		qualifying = append(qualifying, RankedTeam{TeamID: id, QualifyingRank: ranks[id]})
	}

	got, err := ComputePlacement(games, qualifying)
	require.NoError(t, err)
	require.Len(t, got, 8)
	for i, p := range got {
		assert.Equal(t, i+1, p.Placement, "placements are dense and ordered")
	}

	placements := placementMap(got)
	assert.Equal(t, 1, placements[s[0]], "champion is first")
	assert.Equal(t, 2, placements[s[1]], "runner-up is second")
	assert.Equal(t, 3, placements[s[3]], "third-place winner is third")
	assert.Equal(t, 4, placements[s[2]], "third-place loser is fourth")

	// Round-one losers order by qualifying rank, not bracket position.
	assert.Equal(t, []uuid.UUID{s[5], s[7], s[6], s[4]}, placementTeamIDs(got)[4:],
		"5th-8th are round-one losers by ascending qualifying rank")

	byRank := append([]uuid.UUID{}, s...)
	sort.Slice(byRank, func(i, j int) bool { return ranks[byRank[i]] < ranks[byRank[j]] })
	assert.NotEqual(t, byRank, placementTeamIDs(got),
		"bracket-adjusted placement is not the qualifying order")
}

func TestComputePlacementN3(t *testing.T) {
	seeds, _ := playoffSeeds(3)
	games, err := GenerateSingleElimination(uuid.New(), seeds)
	require.NoError(t, err)

	// Seed 2 beats seed 3 in the one real semifinal, then beats seed 1 in the
	// final. Seed 3 is the losing semifinalist and therefore third.
	setGameResult(t, games, 1, 2, uuid.Nil, uuid.Nil, 10, 5)
	setGameResult(t, games, 2, 1, seeds[0], seeds[1], 6, 10)

	qualifying := []RankedTeam{
		{TeamID: seeds[0], QualifyingRank: 2},
		{TeamID: seeds[1], QualifyingRank: 1},
		{TeamID: seeds[2], QualifyingRank: 3},
	}
	got, err := ComputePlacement(games, qualifying)
	require.NoError(t, err)

	assert.Equal(t, map[uuid.UUID]int{
		seeds[1]: 1,
		seeds[0]: 2,
		seeds[2]: 3,
	}, placementMap(got), "no third-place game: losing semifinalist is third")
}

func TestComputePlacementBracketSubset(t *testing.T) {
	seeds, _ := playoffSeeds(6)
	games, err := GenerateSingleElimination(uuid.New(), seeds)
	require.NoError(t, err)
	s := seeds

	// Top six seeds make the bracket; two more qualified teams missed it.
	extras := []uuid.UUID{uuid.New(), uuid.New()}
	setGameResult(t, games, 1, 2, uuid.Nil, uuid.Nil, 10, 3) // seed 4 beats seed 5
	setGameResult(t, games, 1, 3, uuid.Nil, uuid.Nil, 10, 3) // seed 3 beats seed 6
	setGameResult(t, games, 2, 1, s[0], s[3], 10, 5)         // seed 1 beats seed 4
	setGameResult(t, games, 2, 2, s[2], s[1], 5, 10)         // seed 2 beats seed 3
	setGameResult(t, games, 3, 1, s[0], s[1], 10, 8)         // seed 1 champion
	setGameResult(t, games, 4, 1, s[3], s[2], 10, 9)         // seed 4 third

	qualifying := []RankedTeam{
		{TeamID: s[0], QualifyingRank: 1},
		{TeamID: s[1], QualifyingRank: 2},
		{TeamID: s[2], QualifyingRank: 3},
		{TeamID: s[3], QualifyingRank: 4},
		{TeamID: s[4], QualifyingRank: 6}, // round-one loser
		{TeamID: s[5], QualifyingRank: 5}, // round-one loser
		{TeamID: extras[0], QualifyingRank: 7},
		{TeamID: extras[1], QualifyingRank: 8},
	}
	got, err := ComputePlacement(games, qualifying)
	require.NoError(t, err)

	assert.Equal(t, map[uuid.UUID]int{
		s[0]:      1,
		s[1]:      2,
		s[3]:      3,
		s[2]:      4,
		s[5]:      5,
		s[4]:      6,
		extras[0]: 7,
		extras[1]: 8,
	}, placementMap(got), "non-bracket teams follow round-one losers by rank")
}

func TestComputePlacementDoubleForfeit(t *testing.T) {
	seeds, _ := playoffSeeds(4)
	games, err := GenerateSingleElimination(uuid.New(), seeds)
	require.NoError(t, err)
	s := seeds

	// Seed 1 and seed 4 double forfeit their quarterfinal: both are eliminated.
	for i := range games {
		if games[i].Round == 1 && games[i].Seq == 1 {
			games[i].Status = GameStatusDoubleForfeit
			games[i].ScoreA, games[i].ScoreB = nil, nil
		}
	}
	setGameResult(t, games, 1, 2, uuid.Nil, uuid.Nil, 10, 0) // seed 2 beats seed 3

	finalist := uuid.New()
	thirdOther := uuid.New()
	setGameResult(t, games, 2, 1, s[1], finalist, 10, 3)   // seed 2 wins the final
	setGameResult(t, games, 3, 1, s[2], thirdOther, 10, 4) // seed 3 wins third

	qualifying := []RankedTeam{
		{TeamID: s[0], QualifyingRank: 1},
		{TeamID: s[1], QualifyingRank: 2},
		{TeamID: s[2], QualifyingRank: 3},
		{TeamID: s[3], QualifyingRank: 4},
		{TeamID: finalist, QualifyingRank: 5},
		{TeamID: thirdOther, QualifyingRank: 6},
	}
	got, err := ComputePlacement(games, qualifying)
	require.NoError(t, err)

	assert.Equal(t, map[uuid.UUID]int{
		s[1]:       1,
		finalist:   2,
		s[2]:       3,
		thirdOther: 4,
		s[0]:       5,
		s[3]:       6,
	}, placementMap(got), "double forfeit puts both teams in the never-won group")
}

func TestComputePlacementUnrankedAndTies(t *testing.T) {
	games, seeds := resolveEightBracket(t)
	s := seeds
	qualifying := []RankedTeam{
		{TeamID: s[0], QualifyingRank: 1},
		{TeamID: s[1], QualifyingRank: 3},
		{TeamID: s[2], QualifyingRank: 4},
		{TeamID: s[3], QualifyingRank: 5},
		{TeamID: s[4], QualifyingRank: 0}, // round-one loser, unranked
		{TeamID: s[5], QualifyingRank: 2}, // round-one loser
		{TeamID: s[6], QualifyingRank: 2}, // round-one loser, tied
		{TeamID: s[7], QualifyingRank: 0}, // round-one loser, unranked
	}
	got, err := ComputePlacement(games, qualifying)
	require.NoError(t, err)

	rankedTie := []uuid.UUID{s[5], s[6]}
	sort.Slice(rankedTie, func(i, j int) bool { return rankedTie[i].String() < rankedTie[j].String() })
	unrankedTie := []uuid.UUID{s[4], s[7]}
	sort.Slice(unrankedTie, func(i, j int) bool { return unrankedTie[i].String() < unrankedTie[j].String() })

	want := []uuid.UUID{s[0], s[1], s[3], s[2], rankedTie[0], rankedTie[1], unrankedTie[0], unrankedTie[1]}
	assert.Equal(t, want, placementTeamIDs(got),
		"tied ranks break by team ID; unranked teams sort last")
}

func sequentialQualifying(seeds []uuid.UUID) []RankedTeam {
	out := make([]RankedTeam, len(seeds))
	for i, id := range seeds {
		out[i] = RankedTeam{TeamID: id, QualifyingRank: i + 1}
	}
	return out
}

func TestComputePlacementErrors(t *testing.T) {
	t.Run("unresolved bracket refused", func(t *testing.T) {
		seeds, _ := playoffSeeds(8)
		games, err := GenerateSingleElimination(uuid.New(), seeds)
		require.NoError(t, err)
		_, err = ComputePlacement(games, sequentialQualifying(seeds))
		require.Error(t, err)
	})

	t.Run("in-progress game refused", func(t *testing.T) {
		games, seeds := resolveEightBracket(t)
		for i := range games {
			if games[i].Round == 1 && games[i].Seq == 1 {
				games[i].Status = GameStatusInProgress
				games[i].ScoreA, games[i].ScoreB = nil, nil
			}
		}
		_, err := ComputePlacement(games, sequentialQualifying(seeds))
		require.Error(t, err)
	})

	t.Run("bracket team missing from qualifying list refused", func(t *testing.T) {
		games, seeds := resolveEightBracket(t)
		qualifying := sequentialQualifying(seeds)
		_, err := ComputePlacement(games, qualifying[:len(qualifying)-1])
		require.Error(t, err)
	})
}

func TestResolveSlotChanges(t *testing.T) {
	slotA, slotB := GameSlotA, GameSlotB
	a, b := testTeams()

	makeFeeder := func(id, next, loserNext uuid.UUID) Game {
		return Game{
			ID:                id,
			Phase:             GamePhasePlayoff,
			Round:             1,
			Seq:               1,
			Status:            GameStatusCompleted,
			SideA:             realSide(a),
			SideB:             realSide(b),
			ScoreA:            intPtr(10),
			ScoreB:            intPtr(5),
			NextGameID:        &next,
			NextGameSlot:      &slotA,
			LoserNextGameID:   &loserNext,
			LoserNextGameSlot: &slotB,
		}
	}
	target := func(id uuid.UUID, aSide, bSide Side) Game {
		return Game{ID: id, Phase: GamePhasePlayoff, Round: 2, Seq: 1, Status: GameStatusScheduled, SideA: aSide, SideB: bSide}
	}

	t.Run("fills empty winner and loser slots", func(t *testing.T) {
		feederID, nextID, loserID := uuid.New(), uuid.New(), uuid.New()
		bracket := []Game{
			target(nextID, Side{}, Side{}),
			target(loserID, Side{}, Side{}),
		}
		changes := ResolveSlotChanges(bracket, makeFeeder(feederID, nextID, loserID))
		require.Len(t, changes, 2)
		assert.Equal(t, nextID, changes[0].TargetID)
		assert.Equal(t, GameSlotA, changes[0].Slot)
		require.NotNil(t, changes[0].TeamID)
		assert.Equal(t, a, *changes[0].TeamID)
		assert.Equal(t, loserID, changes[1].TargetID)
		assert.Equal(t, GameSlotB, changes[1].Slot)
		require.NotNil(t, changes[1].TeamID)
		assert.Equal(t, b, *changes[1].TeamID)
	})

	t.Run("correcting a result overwrites this game's own fill", func(t *testing.T) {
		feederID, nextID, loserID := uuid.New(), uuid.New(), uuid.New()
		previousWinner := uuid.New()
		bracket := []Game{
			target(nextID, Side{TeamID: &previousWinner, AdvancedFrom: &feederID}, Side{}),
			target(loserID, Side{}, Side{}),
		}
		changes := ResolveSlotChanges(bracket, makeFeeder(feederID, nextID, loserID))
		require.Len(t, changes, 2)
		require.NotNil(t, changes[0].TeamID)
		assert.Equal(t, a, *changes[0].TeamID, "the corrected winner replaces the old auto-fill")
	})

	t.Run("admin-filled slots are never overwritten", func(t *testing.T) {
		feederID, nextID, loserID := uuid.New(), uuid.New(), uuid.New()
		adminTeam := uuid.New()
		otherFeeder := uuid.New()
		bracket := []Game{
			target(nextID, Side{TeamID: &adminTeam}, Side{}),                              // nil provenance
			target(loserID, Side{}, Side{TeamID: &adminTeam, AdvancedFrom: &otherFeeder}), // different feeder
		}
		changes := ResolveSlotChanges(bracket, makeFeeder(feederID, nextID, loserID))
		assert.Empty(t, changes, "neither slot belongs to this feeder")
	})

	t.Run("retraction clears only this game's own fills", func(t *testing.T) {
		feederID, nextID, loserID := uuid.New(), uuid.New(), uuid.New()
		otherFeeder := uuid.New()
		ownTeam, otherTeam := uuid.New(), uuid.New()
		updated := makeFeeder(feederID, nextID, loserID)
		updated.Status = GameStatusScheduled
		bracket := []Game{
			target(nextID, Side{TeamID: &ownTeam, AdvancedFrom: &feederID}, Side{}),
			target(loserID, Side{TeamID: &otherTeam, AdvancedFrom: &otherFeeder}, Side{}),
		}
		changes := ResolveSlotChanges(bracket, updated)
		require.Len(t, changes, 1)
		assert.Equal(t, nextID, changes[0].TargetID)
		assert.Nil(t, changes[0].TeamID)
	})

	t.Run("double forfeit clears both paths", func(t *testing.T) {
		feederID, nextID, loserID := uuid.New(), uuid.New(), uuid.New()
		team := uuid.New()
		updated := makeFeeder(feederID, nextID, loserID)
		updated.Status = GameStatusDoubleForfeit
		bracket := []Game{
			target(nextID, Side{TeamID: &team, AdvancedFrom: &feederID}, Side{}),
			target(loserID, Side{TeamID: &team, AdvancedFrom: &feederID}, Side{}),
		}
		changes := ResolveSlotChanges(bracket, updated)
		require.Len(t, changes, 2)
		assert.Nil(t, changes[0].TeamID)
		assert.Nil(t, changes[1].TeamID)
	})

	t.Run("in progress produces no changes when it filled nothing", func(t *testing.T) {
		feederID, nextID, loserID := uuid.New(), uuid.New(), uuid.New()
		updated := makeFeeder(feederID, nextID, loserID)
		updated.Status = GameStatusInProgress
		bracket := []Game{
			target(nextID, Side{}, Side{}),
			target(loserID, Side{}, Side{}),
		}
		assert.Empty(t, ResolveSlotChanges(bracket, updated))
	})

	t.Run("bye rows produce no changes", func(t *testing.T) {
		feederID, nextID, loserID := uuid.New(), uuid.New(), uuid.New()
		updated := makeFeeder(feederID, nextID, loserID)
		updated.Status = GameStatusBye
		bracket := []Game{
			target(nextID, Side{TeamID: &a, AdvancedFrom: &feederID}, Side{}),
			target(loserID, Side{}, Side{}),
		}
		assert.Empty(t, ResolveSlotChanges(bracket, updated))
	})
}

func TestBracketResolved(t *testing.T) {
	resolved := []Game{
		{Status: GameStatusCompleted},
		{Status: GameStatusForfeit},
		{Status: GameStatusDoubleForfeit},
		{Status: GameStatusBye},
	}
	assert.True(t, BracketResolved(resolved))

	for _, unresolved := range []GameStatus{
		GameStatusScheduled, GameStatusInProgress, GameStatusCancelled,
	} {
		bracket := append(append([]Game{}, resolved...), Game{Status: unresolved})
		assert.False(t, BracketResolved(bracket), "%s must not count as resolved", unresolved)
	}
}

func TestComputePlacementDoubleForfeitFinal(t *testing.T) {
	games, seeds := resolveEightBracket(t)
	s := seeds
	for i := range games {
		if IsFinal(games[i]) {
			games[i].Status = GameStatusDoubleForfeit
			games[i].ScoreA, games[i].ScoreB = nil, nil
		}
	}

	// Finalists are seed 1 and seed 2; rank says seed 2 is better.
	qualifying := make([]RankedTeam, 0, len(s))
	ranks := map[uuid.UUID]int{s[0]: 2, s[1]: 1, s[2]: 3, s[3]: 4, s[4]: 5, s[5]: 6, s[6]: 7, s[7]: 8}
	for _, id := range s {
		qualifying = append(qualifying, RankedTeam{TeamID: id, QualifyingRank: ranks[id]})
	}

	got, err := ComputePlacement(games, qualifying)
	require.NoError(t, err)
	placements := placementMap(got)
	assert.Equal(t, 1, placements[s[1]], "better-ranked finalist is first")
	assert.Equal(t, 2, placements[s[0]], "other finalist is second")
	_, champion := Champion(games)
	assert.False(t, champion, "a double-forfeited final has no champion")
}

func TestComputePlacementDoubleForfeitThirdPlace(t *testing.T) {
	games, seeds := resolveEightBracket(t)
	s := seeds
	for i := range games {
		if thirdPlaceGame(games[i]) {
			games[i].Status = GameStatusDoubleForfeit
			games[i].ScoreA, games[i].ScoreB = nil, nil
		}
	}

	// Third-place participants are seed 4 and seed 3; rank says seed 3 is better.
	ranks := map[uuid.UUID]int{s[0]: 1, s[1]: 2, s[2]: 3, s[3]: 4, s[4]: 5, s[5]: 6, s[6]: 7, s[7]: 8}
	qualifying := make([]RankedTeam, 0, len(s))
	for _, id := range s {
		qualifying = append(qualifying, RankedTeam{TeamID: id, QualifyingRank: ranks[id]})
	}

	got, err := ComputePlacement(games, qualifying)
	require.NoError(t, err)
	placements := placementMap(got)
	assert.Equal(t, 3, placements[s[2]], "better-ranked participant is third")
	assert.Equal(t, 4, placements[s[3]], "other participant is fourth")
}

func TestComputePlacementN3DoubleForfeitSemifinal(t *testing.T) {
	seeds, _ := playoffSeeds(3)
	games, err := GenerateSingleElimination(uuid.New(), seeds)
	require.NoError(t, err)

	// The one real semifinal (seed 2 v seed 3) is a double forfeit.
	for i := range games {
		if games[i].Round == 1 && games[i].Seq == 2 {
			games[i].Status = GameStatusDoubleForfeit
			games[i].ScoreA, games[i].ScoreB = nil, nil
		}
	}

	// The final is resolved by an admin override that includes a fourth
	// qualified team, so the other semifinalist can fall through.
	extra := uuid.New()
	for i := range games {
		if games[i].Round == 2 && games[i].Seq == 1 {
			games[i].Status = GameStatusCompleted
			games[i].SideA = realSide(seeds[0])
			games[i].SideB = realSide(extra)
			games[i].ScoreA, games[i].ScoreB = intPtr(10), intPtr(4)
		}
	}

	qualifying := []RankedTeam{
		{TeamID: seeds[0], QualifyingRank: 2},
		{TeamID: seeds[1], QualifyingRank: 3},
		{TeamID: seeds[2], QualifyingRank: 1},
		{TeamID: extra, QualifyingRank: 4},
	}
	got, err := ComputePlacement(games, qualifying)
	require.NoError(t, err)
	assert.Equal(t, map[uuid.UUID]int{
		seeds[0]: 1,
		extra:    2,
		seeds[2]: 3,
		seeds[1]: 4,
	}, placementMap(got), "the better-ranked semifinalist is third; the other is never-won")
}

func TestValidateBracketHardening(t *testing.T) {
	generated := func(t *testing.T, n int) []Game {
		t.Helper()
		seeds, _ := playoffSeeds(n)
		bracket, err := GenerateSingleElimination(uuid.New(), seeds)
		require.NoError(t, err)
		return bracket
	}

	t.Run("self-feeding game rejected", func(t *testing.T) {
		bracket := generated(t, 4)
		final, ok := gameAt(bracket, 2, 1)
		require.True(t, ok)
		for i := range bracket {
			if bracket[i].ID == final.ID {
				bracket[i].PrevAID = &bracket[i].ID
				bracket[i].PrevAOutcome = GameFeedWinner
			}
		}
		require.Error(t, ValidateBracket(bracket))
	})

	t.Run("disconnected games rejected", func(t *testing.T) {
		bracket := generated(t, 4)
		cycleA := testGameWithID(uuid.New(), 1, 90)
		cycleB := testGameWithID(uuid.New(), 2, 90)
		slot := GameSlotA
		cycleA.NextGameID, cycleA.NextGameSlot = &cycleB.ID, &slot
		cycleB.PrevAID, cycleB.PrevAOutcome = &cycleA.ID, GameFeedWinner
		bracket = append(bracket, cycleA, cycleB)
		require.Error(t, ValidateBracket(bracket))
	})

	t.Run("wrong feeder round rejected", func(t *testing.T) {
		bracket := generated(t, 8)
		final, ok := gameAt(bracket, 3, 1)
		require.True(t, ok)
		roundOne, ok := gameAt(bracket, 1, 1)
		require.True(t, ok)
		slot := GameSlotA
		for i := range bracket {
			if bracket[i].ID == roundOne.ID {
				bracket[i].NextGameID, bracket[i].NextGameSlot = &final.ID, &slot
			}
			if bracket[i].ID == final.ID {
				bracket[i].PrevAID = &roundOne.ID
				bracket[i].PrevAOutcome = GameFeedWinner
			}
		}
		require.Error(t, ValidateBracket(bracket))
	})

	t.Run("third-place round mismatch rejected", func(t *testing.T) {
		bracket := generated(t, 8)
		for i := range bracket {
			if thirdPlaceGame(bracket[i]) {
				bracket[i].Round++
			}
		}
		require.Error(t, ValidateBracket(bracket))
	})

	t.Run("generated fixtures still pass", func(t *testing.T) {
		for n := 3; n <= 16; n++ {
			require.NoError(t, ValidateBracket(generated(t, n)), "N=%d", n)
		}
	})
}

func testGameWithID(id uuid.UUID, round, seq int) Game {
	return Game{
		ID:      id,
		EventID: uuid.New(),
		GameNo:  1,
		Phase:   GamePhasePlayoff,
		Round:   round,
		Seq:     seq,
		Status:  GameStatusScheduled,
		SideA:   Side{},
		SideB:   Side{},
		Version: 1,
	}
}

// bracketShape renders a bracket using (round, seq) positions instead of game
// IDs so two independently generated brackets can be compared structurally.
func bracketShape(games []Game, rank map[uuid.UUID]int) []string {
	pos := make(map[uuid.UUID]string, len(games))
	for _, g := range games {
		pos[g.ID] = fmt.Sprintf("r%d/s%d", g.Round, g.Seq)
	}
	next := func(id *uuid.UUID, slot *GameSlot, outcome GameFeedOutcome) string {
		if id == nil {
			return "-"
		}
		return fmt.Sprintf("%s:%s:%s", pos[*id], string(*slot), outcome.OrWinner())
	}
	prev := func(id *uuid.UUID, outcome GameFeedOutcome) string {
		if id == nil {
			return "-"
		}
		return fmt.Sprintf("%s:%s", pos[*id], outcome.OrWinner())
	}

	lines := make([]string, 0, len(games))
	for _, g := range games {
		lines = append(lines, fmt.Sprintf(
			"r%d/s%d %s A=%s B=%s next=%s loserNext=%s prevA=%s prevB=%s",
			g.Round, g.Seq, g.Status,
			sideLabel(g.SideA, rank), sideLabel(g.SideB, rank),
			next(g.NextGameID, g.NextGameSlot, GameFeedWinner),
			next(g.LoserNextGameID, g.LoserNextGameSlot, GameFeedLoser),
			prev(g.PrevAID, g.PrevAOutcome),
			prev(g.PrevBID, g.PrevBOutcome),
		))
	}
	return lines
}

func TestQualifyingDrawFallsBackToB(t *testing.T) {
	a, b := testTeams()
	g := Game{
		Phase:   GamePhaseQualifying,
		Status:  GameStatusCompleted,
		SideA:   realSide(a),
		SideB:   realSide(b),
		ScoreA:  intPtr(9),
		ScoreB:  intPtr(9),
		Version: 1,
	}
	winner, ok := Winner(g)
	require.True(t, ok)
	assert.Equal(t, b, winner)
	loser, ok := Loser(g)
	require.True(t, ok)
	assert.Equal(t, a, loser)
}

func TestValidatePlayoffResultChange(t *testing.T) {
	eventID := uuid.New()
	seeds, _ := playoffSeeds(4)
	bracket, err := GenerateSingleElimination(eventID, seeds)
	require.NoError(t, err)
	semi := bracket[0]
	final := bracket[2]
	third := bracket[3]

	recorded := semi
	recorded.Status = GameStatusCompleted
	recorded.ScoreA, recorded.ScoreB = intPtr(10), intPtr(5)

	t.Run("a recorded result cannot be replaced in place", func(t *testing.T) {
		updated := recorded
		updated.ScoreA = intPtr(11)
		err := ValidatePlayoffResultChange(bracket, recorded, updated)
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_RESULT_LOCKED, gameErr.Reason)
	})

	t.Run("even the same result requires an explicit retraction", func(t *testing.T) {
		err := ValidatePlayoffResultChange(bracket, recorded, recorded)
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_RESULT_LOCKED, gameErr.Reason)
	})

	t.Run("a retraction is allowed while consumers are scheduled", func(t *testing.T) {
		updated := recorded
		updated.Status = GameStatusCancelled
		updated.ScoreA, updated.ScoreB = nil, nil
		assert.NoError(t, ValidatePlayoffResultChange(bracket, recorded, updated))
	})

	t.Run("a retraction is refused while an immediate consumer has a result", func(t *testing.T) {
		withResult := append([]Game(nil), bracket...)
		for i := range withResult {
			if withResult[i].ID == final.ID {
				withResult[i].Status = GameStatusCompleted
				withResult[i].ScoreA, withResult[i].ScoreB = intPtr(9), intPtr(8)
			}
		}
		updated := recorded
		updated.Status = GameStatusCancelled
		updated.ScoreA, updated.ScoreB = nil, nil
		err := ValidatePlayoffResultChange(withResult, recorded, updated)
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_RESULT_LOCKED, gameErr.Reason)
		assert.Contains(t, gameErr.Message, "retract it first")
	})

	t.Run("a third-place consumer also blocks retraction", func(t *testing.T) {
		withResult := append([]Game(nil), bracket...)
		for i := range withResult {
			if withResult[i].ID == third.ID {
				withResult[i].Status = GameStatusInProgress
			}
		}
		updated := recorded
		updated.Status = GameStatusCancelled
		updated.ScoreA, updated.ScoreB = nil, nil
		err := ValidatePlayoffResultChange(withResult, recorded, updated)
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_RESULT_LOCKED, gameErr.Reason)
	})

	t.Run("BYE rows are immutable", func(t *testing.T) {
		byeSeeds, _ := playoffSeeds(3)
		byeBracket, err := GenerateSingleElimination(eventID, byeSeeds)
		require.NoError(t, err)
		bye := byeBracket[0]
		require.Equal(t, GameStatusBye, bye.Status)
		updated := bye
		updated.Status = GameStatusCancelled
		err = ValidatePlayoffResultChange(byeBracket, bye, updated)
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_RESULT_LOCKED, gameErr.Reason)
	})
}

func TestPlanResultWriteRefusesPlayedTarget(t *testing.T) {
	eventID := uuid.New()
	seeds, _ := playoffSeeds(4)
	bracket, err := GenerateSingleElimination(eventID, seeds)
	require.NoError(t, err)
	semi := bracket[0]
	semi.Status = GameStatusCompleted
	semi.ScoreA, semi.ScoreB = intPtr(10), intPtr(5)
	final := bracket[2]
	final.Status = GameStatusCompleted
	final.ScoreA, final.ScoreB = intPtr(9), intPtr(8)
	for i := range bracket {
		if bracket[i].ID == final.ID {
			bracket[i] = final
		}
	}

	_, _, err = PlanResultWrite(bracket, semi)
	require.Error(t, err)
	var gameErr *Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, REASON_RESULT_LOCKED, gameErr.Reason)
}

func bracketGameByID(t *testing.T, bracket []Game, id uuid.UUID) (Game, int) {
	t.Helper()
	for i := range bracket {
		if bracket[i].ID == id {
			return bracket[i], i
		}
	}
	t.Fatalf("game %s not found", id)
	return Game{}, -1
}

func applyAdvances(t *testing.T, bracket []Game, advances []ResultAdvancement) {
	t.Helper()
	for _, advance := range advances {
		_, index := bracketGameByID(t, bracket, advance.TargetID)
		bracket[index] = advance.Target
	}
}

func TestReverseOrderCorrectionWorkflow(t *testing.T) {
	eventID := uuid.New()
	seeds, _ := playoffSeeds(4)
	bracket, err := GenerateSingleElimination(eventID, seeds)
	require.NoError(t, err)

	semi := bracket[0]
	semi2 := bracket[1]
	final := bracket[2]
	third := bracket[3]

	record := func(game Game, scoreA, scoreB int) Game {
		game, index := bracketGameByID(t, bracket, game.ID)
		game.Status = GameStatusCompleted
		game.ScoreA, game.ScoreB = intPtr(scoreA), intPtr(scoreB)
		bracket[index] = game
		return game
	}
	retract := func(game Game) Game {
		game, index := bracketGameByID(t, bracket, game.ID)
		game.Status = GameStatusCancelled
		game.ScoreA, game.ScoreB = nil, nil
		bracket[index] = game
		return game
	}

	// Record the upstream semifinal followed by both downstream games.
	semiRecorded := record(semi, 10, 5)
	advances, champion, err := PlanResultWrite(bracket, semiRecorded)
	require.NoError(t, err)
	require.Empty(t, champion.Set)
	applyAdvances(t, bracket, advances)

	semi2Recorded := record(semi2, 9, 3)
	advances, _, err = PlanResultWrite(bracket, semi2Recorded)
	require.NoError(t, err)
	applyAdvances(t, bracket, advances)

	final, _ = bracketGameByID(t, bracket, final.ID)
	require.True(t, final.SideA.Real() || final.SideB.Real())
	finalRecorded := record(final, 11, 7)
	_, champion, err = PlanResultWrite(bracket, finalRecorded)
	require.NoError(t, err)
	require.NotNil(t, champion.Set)

	third, _ = bracketGameByID(t, bracket, third.ID)
	require.True(t, third.SideA.Real() || third.SideB.Real())
	thirdRecorded := record(third, 8, 6)
	_, _, err = PlanResultWrite(bracket, thirdRecorded)
	require.NoError(t, err)
	require.True(t, BracketResolved(bracket))

	// Correct the results in reverse order: downstream first, upstream last.
	thirdRetracted := retract(thirdRecorded)
	require.NoError(t, ValidatePlayoffResultChange(bracket, thirdRecorded, thirdRetracted))
	finalRetracted := retract(finalRecorded)
	require.NoError(t, ValidatePlayoffResultChange(bracket, finalRecorded, finalRetracted))
	_, champion, err = PlanResultWrite(bracket, finalRetracted)
	require.NoError(t, err)
	require.True(t, champion.Clear)

	semiRetracted := retract(semiRecorded)
	require.NoError(t, ValidatePlayoffResultChange(bracket, semiRecorded, semiRetracted))
	advances, _, err = PlanResultWrite(bracket, semiRetracted)
	require.NoError(t, err)
	applyAdvances(t, bracket, advances)
	require.False(t, BracketResolved(bracket), "cancelled playoff rows keep the bracket unresolved")

	final, _ = bracketGameByID(t, bracket, finalRecorded.ID)
	assert.Nil(t, final.SideA.TeamID, "the upstream retraction clears its winner-path slot")
	assert.True(t, final.SideB.Real(), "the other semifinal's slot is untouched")
	third, _ = bracketGameByID(t, bracket, thirdRecorded.ID)
	assert.Nil(t, third.SideA.TeamID, "the upstream retraction clears its loser-path slot")
	assert.True(t, third.SideB.Real(), "the other semifinal's slot is untouched")

	// Re-enter upstream first, then both downstream results. The cancelled
	// consumers accept their new participants and become resolved as results
	// are re-entered.
	semiReentered := record(semiRetracted, 12, 4)
	require.NoError(t, ValidatePlayoffResultChange(bracket, semiRetracted, semiReentered))
	advances, _, err = PlanResultWrite(bracket, semiReentered)
	require.NoError(t, err)
	applyAdvances(t, bracket, advances)

	final, _ = bracketGameByID(t, bracket, finalRecorded.ID)
	require.True(t, final.SideA.Real() || final.SideB.Real(), "a cancelled consumer may be refilled")
	finalReentered := record(final, 13, 9)
	require.NoError(t, ValidatePlayoffResultChange(bracket, final, finalReentered))
	_, champion, err = PlanResultWrite(bracket, finalReentered)
	require.NoError(t, err)
	require.NotNil(t, champion.Set)

	third, _ = bracketGameByID(t, bracket, thirdRecorded.ID)
	thirdReentered := record(third, 10, 4)
	require.NoError(t, ValidatePlayoffResultChange(bracket, third, thirdReentered))
	_, _, err = PlanResultWrite(bracket, thirdReentered)
	require.NoError(t, err)
	require.True(t, BracketResolved(bracket))
}
