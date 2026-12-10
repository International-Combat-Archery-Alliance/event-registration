package games

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testTeams() (uuid.UUID, uuid.UUID) {
	return uuid.New(), uuid.New()
}

func realSide(id uuid.UUID) Side {
	return Side{TeamID: &id}
}

func intPtr(i int) *int {
	return &i
}

func slotPtr(s GameSlot) *GameSlot {
	return &s
}

func validScheduledGame() Game {
	a, b := testTeams()
	return Game{
		ID:      uuid.New(),
		EventID: uuid.New(),
		GameNo:  1,
		Phase:   GamePhaseQualifying,
		Round:   1,
		Seq:     1,
		Status:  GameStatusScheduled,
		SideA:   realSide(a),
		SideB:   realSide(b),
		Version: 1,
	}
}

// validateDraft validates a pure generator's output. GameNo is minted when a
// game is persisted, so a draft is stamped with a provisional number first.
func validateDraft(t *testing.T, g Game) {
	t.Helper()
	g.GameNo = 1
	require.NoError(t, g.Validate())
}

func TestGameValidateStructure(t *testing.T) {
	t.Run("valid scheduled game passes", func(t *testing.T) {
		require.NoError(t, validScheduledGame().Validate())
	})

	t.Run("invalid phase rejected", func(t *testing.T) {
		g := validScheduledGame()
		g.Phase = GamePhase("BOGUS")
		err := g.Validate()
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_INVALID_GAME_PHASE, gameErr.Reason)
	})

	t.Run("invalid status rejected", func(t *testing.T) {
		g := validScheduledGame()
		g.Status = GameStatus("BOGUS")
		err := g.Validate()
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_INVALID_GAME_STATUS, gameErr.Reason)
	})

	t.Run("round and seq bounds enforced", func(t *testing.T) {
		for _, tc := range []struct {
			round, seq int
		}{{0, 1}, {1, 0}, {100, 1}, {1, 100}, {-1, 1}} {
			g := validScheduledGame()
			g.Round, g.Seq = tc.round, tc.seq
			err := g.Validate()
			require.Error(t, err, "round=%d seq=%d", tc.round, tc.seq)
			var gameErr *Error
			require.ErrorAs(t, err, &gameErr)
			assert.Equal(t, REASON_INVALID_GAME_RESULT, gameErr.Reason)
		}
	})

	t.Run("round and seq upper bound passes", func(t *testing.T) {
		g := validScheduledGame()
		g.Round, g.Seq = 99, 99
		require.NoError(t, g.Validate())
	})

	t.Run("game number bounds enforced", func(t *testing.T) {
		for _, gameNo := range []int{0, -1, 10000} {
			g := validScheduledGame()
			g.GameNo = gameNo
			err := g.Validate()
			require.Error(t, err, "gameNo=%d", gameNo)
			var gameErr *Error
			require.ErrorAs(t, err, &gameErr)
			assert.Equal(t, REASON_INVALID_GAME_RESULT, gameErr.Reason)
		}

		g := validScheduledGame()
		g.GameNo = 9999
		require.NoError(t, g.Validate())
	})

	t.Run("bye side must not carry a team", func(t *testing.T) {
		g := validScheduledGame()
		team := uuid.New()
		g.SideA = Side{TeamID: &team, IsBye: true}
		err := g.Validate()
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_INVALID_GAME_RESULT, gameErr.Reason)
	})

	t.Run("invalid forfeit side rejected", func(t *testing.T) {
		a, b := testTeams()
		g := validScheduledGame()
		g.Status = GameStatusForfeit
		g.SideA, g.SideB = realSide(a), realSide(b)
		bogus := GameSlot("C")
		g.ForfeitSide = &bogus
		err := g.Validate()
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_INVALID_GAME_RESULT, gameErr.Reason)
	})

	t.Run("playoff sides may be undetermined until feeders resolve", func(t *testing.T) {
		g := validScheduledGame()
		g.Phase = GamePhasePlayoff
		g.SideA, g.SideB = Side{}, Side{}
		require.NoError(t, g.Validate(), "TBD sides allowed on scheduled playoff games")
	})

	t.Run("qualifying game requires two real sides", func(t *testing.T) {
		g := validScheduledGame()
		g.SideA = Side{}
		err := g.Validate()
		require.Error(t, err, "a null side would occupy a slot and could never complete")
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_INVALID_GAME_RESULT, gameErr.Reason)
		assert.Contains(t, gameErr.Message, "qualifying game requires two real sides")

		g = validScheduledGame()
		g.SideB = Side{}
		require.Error(t, g.Validate())
	})

	t.Run("scheduled sides must be distinct teams", func(t *testing.T) {
		a := uuid.New()
		g := validScheduledGame()
		g.SideA, g.SideB = realSide(a), realSide(a)
		err := g.Validate()
		require.Error(t, err)
		var gameErr *Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, REASON_INVALID_GAME_RESULT, gameErr.Reason)
	})

	t.Run("scheduled game must not carry a bye side", func(t *testing.T) {
		g := validScheduledGame()
		g.SideB = Side{IsBye: true}
		require.Error(t, g.Validate(), "a bye row cannot become an unresolved game")

		g = validScheduledGame()
		g.SideA = Side{IsBye: true}
		require.Error(t, g.Validate())
	})

	t.Run("undetermined sides cannot contest a result", func(t *testing.T) {
		g := validScheduledGame()
		g.Phase = GamePhasePlayoff
		g.Status = GameStatusCompleted
		g.SideA, g.SideB = Side{}, Side{}
		g.ScoreA, g.ScoreB = intPtr(5), intPtr(3)
		require.Error(t, g.Validate(), "TBD sides cannot contest a result")
	})

	t.Run("negative scores rejected", func(t *testing.T) {
		a, b := testTeams()
		g := validScheduledGame()
		g.Status = GameStatusCompleted
		g.SideA, g.SideB = realSide(a), realSide(b)
		g.ScoreA, g.ScoreB = intPtr(-1), intPtr(5)
		require.Error(t, g.Validate())
	})
}

func TestGameValidateResults(t *testing.T) {
	t.Run("in-progress allows partial live scores", func(t *testing.T) {
		a, b := testTeams()
		g := validScheduledGame()
		g.Status = GameStatusInProgress
		g.SideA, g.SideB = realSide(a), realSide(b)
		require.NoError(t, g.Validate(), "0-0 start with no scores is legal")

		g.ScoreA = intPtr(3)
		require.NoError(t, g.Validate(), "one side may have scored while live")

		g.ScoreB = intPtr(2)
		require.NoError(t, g.Validate(), "both live scores are legal")

		g.ForfeitSide = slotPtr(GameSlotA)
		require.Error(t, g.Validate(), "a live game has no forfeit side")
	})

	t.Run("completed requires both scores and allows ties", func(t *testing.T) {
		a, b := testTeams()

		g := validScheduledGame()
		g.Status = GameStatusCompleted
		g.SideA, g.SideB = realSide(a), realSide(b)
		require.Error(t, g.Validate(), "missing scores")

		g.ScoreA, g.ScoreB = intPtr(10), intPtr(10)
		require.NoError(t, g.Validate(), "a tied completed game is a legal draw (D1)")

		g.ScoreA, g.ScoreB = intPtr(10), intPtr(8)
		require.NoError(t, g.Validate())
	})

	t.Run("completed requires two distinct real sides", func(t *testing.T) {
		a := uuid.New()

		g := validScheduledGame()
		g.Status = GameStatusCompleted
		g.SideA, g.SideB = realSide(a), realSide(a)
		g.ScoreA, g.ScoreB = intPtr(3), intPtr(1)
		require.Error(t, g.Validate(), "same team both sides")

		g.SideB = Side{IsBye: true}
		require.Error(t, g.Validate(), "bye side cannot contest a result")
	})

	t.Run("completed must not carry a forfeit side", func(t *testing.T) {
		a, b := testTeams()
		g := validScheduledGame()
		g.Status = GameStatusCompleted
		g.SideA, g.SideB = realSide(a), realSide(b)
		g.ScoreA, g.ScoreB = intPtr(5), intPtr(3)
		g.ForfeitSide = slotPtr(GameSlotA)
		require.Error(t, g.Validate())
	})

	t.Run("forfeit requires a forfeit side", func(t *testing.T) {
		a, b := testTeams()
		g := validScheduledGame()
		g.Status = GameStatusForfeit
		g.SideA, g.SideB = realSide(a), realSide(b)
		require.Error(t, g.Validate(), "missing forfeit side")

		g.ForfeitSide = slotPtr(GameSlotB)
		require.NoError(t, g.Validate(), "admin-recorded scores optional on forfeit")
	})

	t.Run("double forfeit records two losses", func(t *testing.T) {
		a, b := testTeams()
		g := validScheduledGame()
		g.Status = GameStatusDoubleForfeit
		g.SideA, g.SideB = realSide(a), realSide(b)
		require.NoError(t, g.Validate(), "scores absent")

		g.ScoreA, g.ScoreB = intPtr(0), intPtr(0)
		require.NoError(t, g.Validate(), "explicit 0-0 allowed")

		g.ScoreA = intPtr(3)
		require.Error(t, g.Validate(), "non-zero scores rejected")

		g.ScoreA, g.ScoreB = intPtr(0), nil
		require.Error(t, g.Validate(), "split absent/zero scores rejected")

		g.ScoreA = nil
		g.ForfeitSide = slotPtr(GameSlotA)
		require.Error(t, g.Validate(), "must not single out a side")
	})

	t.Run("scheduled cancelled and bye carry no result", func(t *testing.T) {
		g := validScheduledGame()
		g.ScoreA = intPtr(1)
		require.Error(t, g.Validate(), "scheduled with scores")

		g = validScheduledGame()
		g.Status = GameStatusCancelled
		require.NoError(t, g.Validate())
		g.ScoreA = intPtr(1)
		require.Error(t, g.Validate(), "cancelled with scores")

		g = validScheduledGame()
		g.Status = GameStatusBye
		g.SideB = Side{IsBye: true}
		require.NoError(t, g.Validate())
		g.ScoreA = intPtr(1)
		require.Error(t, g.Validate(), "bye with scores")
	})

	t.Run("bye goes to exactly one team", func(t *testing.T) {
		a := uuid.New()

		g := validScheduledGame()
		g.Status = GameStatusBye
		g.SideA, g.SideB = realSide(a), Side{IsBye: true}
		require.NoError(t, g.Validate())

		g.SideB = realSide(uuid.New())
		require.Error(t, g.Validate(), "two real sides is a game, not a bye")

		g.SideA, g.SideB = Side{IsBye: true}, Side{IsBye: true}
		require.Error(t, g.Validate(), "two byes grant nothing")

		g.SideA, g.SideB = realSide(a), Side{}
		require.Error(t, g.Validate(), "undetermined side cannot receive a bye")
	})
}

func TestGameStatusResolved(t *testing.T) {
	assert.False(t, GameStatusScheduled.Resolved())
	assert.False(t, GameStatusInProgress.Resolved())
	for _, s := range []GameStatus{
		GameStatusCompleted, GameStatusForfeit, GameStatusDoubleForfeit,
		GameStatusCancelled, GameStatusBye,
	} {
		assert.True(t, s.Resolved(), string(s))
	}
	assert.False(t, GameStatus("BOGUS").Resolved())
}

func TestGameStatusDeletable(t *testing.T) {
	for _, s := range []GameStatus{
		GameStatusScheduled, GameStatusBye, GameStatusCancelled,
	} {
		assert.True(t, s.Deletable(), string(s))
	}
	for _, s := range []GameStatus{
		GameStatusInProgress, GameStatusCompleted, GameStatusForfeit,
		GameStatusDoubleForfeit,
	} {
		assert.False(t, s.Deletable(), string(s))
	}
}

func TestMatchFormatValidation(t *testing.T) {
	game := validScheduledGame()

	t.Run("nil format is valid", func(t *testing.T) {
		game.MatchFormat = nil
		assert.NoError(t, game.Validate())
	})

	t.Run("accepts a score target and clock limit", func(t *testing.T) {
		notes := "Higher score wins when time expires"
		game.MatchFormat = &MatchFormat{
			TargetScore:      intPtr(7),
			TimeLimitSeconds: intPtr(1200),
			Notes:            &notes,
		}
		assert.NoError(t, game.Validate())
	})

	t.Run("rejects a non-positive target score", func(t *testing.T) {
		game.MatchFormat = &MatchFormat{TargetScore: intPtr(0)}
		assert.Error(t, game.Validate())
	})

	t.Run("rejects a non-positive time limit", func(t *testing.T) {
		game.MatchFormat = &MatchFormat{TimeLimitSeconds: intPtr(0)}
		assert.Error(t, game.Validate())
	})

	t.Run("rejects oversized notes", func(t *testing.T) {
		notes := string(make([]byte, matchFormatNotesMaxLength+1))
		game.MatchFormat = &MatchFormat{Notes: &notes}
		assert.Error(t, game.Validate())
	})
}

func TestValidatePlayoffSideOverride(t *testing.T) {
	a, b := testTeams()
	c := uuid.New()
	next := uuid.New()

	base := validScheduledGame()
	base.Phase = GamePhasePlayoff
	base.Round = 2
	base.Seq = 1
	base.SideA = Side{TeamID: &a, Seed: intPtr(1)}
	base.SideB = Side{TeamID: &b, Seed: intPtr(2)}
	base.NextGameID = &next
	base.NextGameSlot = slotPtr(GameSlotA)
	base.Version = 3

	changed := base
	changed.SideA = Side{TeamID: &c, Seed: intPtr(3)}
	changed.Version = 4
	require.NoError(t, ValidatePlayoffSideOverride(base, changed))

	cleared := changed
	cleared.SideA = Side{}
	require.NoError(t, ValidatePlayoffSideOverride(base, cleared))

	sameSide := changed
	sameSide.SideB = Side{TeamID: &c, Seed: intPtr(3)}
	require.ErrorContains(t, ValidatePlayoffSideOverride(base, sameSide), "distinct")

	byeChange := base
	byeChange.SideA.IsBye = true
	byeChange.SideA.TeamID = nil
	byeChange.Version = 4
	require.ErrorContains(t, ValidatePlayoffSideOverride(base, byeChange), "cannot be turned into byes")

	byeStored := base
	byeStored.SideA = Side{IsBye: true}
	byeChanged := byeStored
	byeChanged.SideA = Side{TeamID: &c}
	byeChanged.Version = 4
	require.ErrorContains(t, ValidatePlayoffSideOverride(byeStored, byeChanged), "bye sides cannot be overridden")

	moved := changed
	moved.Round = 3
	require.ErrorContains(t, ValidatePlayoffSideOverride(base, moved), "round and position")

	relinked := changed
	other := uuid.New()
	relinked.NextGameID = &other
	require.ErrorContains(t, ValidatePlayoffSideOverride(base, relinked), "feeder links")
}

func TestPendingQualifyingWriteValidate(t *testing.T) {
	valid := PendingQualifyingWrite{
		JobID:         uuid.New(),
		BaseRevision:  2,
		NewRevision:   4,
		NewLastGameNo: 10,
	}
	require.NoError(t, valid.Validate(3))

	noJob := valid
	noJob.JobID = uuid.Nil
	require.ErrorContains(t, noJob.Validate(3), "job id")

	notNewer := valid
	notNewer.NewRevision = notNewer.BaseRevision
	require.ErrorContains(t, notNewer.Validate(3), "newer revision")

	notNext := valid
	notNext.NewRevision = 5
	require.ErrorContains(t, notNext.Validate(3), "next event version")

	negativeHighWater := valid
	negativeHighWater.NewLastGameNo = -1
	require.ErrorContains(t, negativeHighWater.Validate(3), "cannot be negative")
}

func TestValidateQualifyingStage(t *testing.T) {
	eventID := uuid.New()
	game := validScheduledGame()
	game.EventID = eventID
	require.NoError(t, ValidateQualifyingStage(eventID, []Game{game}))

	otherEvent := game
	otherEvent.EventID = uuid.New()
	require.ErrorContains(t, ValidateQualifyingStage(eventID, []Game{otherEvent}), "different event")

	playoff := game
	playoff.Phase = GamePhasePlayoff
	require.ErrorContains(t, ValidateQualifyingStage(eventID, []Game{playoff}), "only QUALIFYING")

	malformed := game
	malformed.GameNo = 0
	require.Error(t, ValidateQualifyingStage(eventID, []Game{malformed}))
}
