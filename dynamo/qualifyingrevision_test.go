package dynamo

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func activeGame(t *testing.T, ctx context.Context, eventID uuid.UUID, gameNo int) games.Game {
	t.Helper()
	game, err := db.GetGameByNumber(ctx, eventID, gameNo)
	require.NoError(t, err)
	return game
}

func activeGames(t *testing.T, ctx context.Context, eventID uuid.UUID) []games.Game {
	t.Helper()
	list, err := db.ListGamesForEvent(ctx, eventID)
	require.NoError(t, err)
	return list
}

func gameNumbers(list []games.Game) []int {
	out := make([]int, 0, len(list))
	for _, game := range list {
		out = append(out, game.GameNo)
	}
	return out
}

func countRevisionRows(t *testing.T, ctx context.Context, eventID uuid.UUID, revision int) int {
	t.Helper()
	rows, err := db.queryGamePartition(ctx, gamePK(eventID, games.GamePhaseQualifying, revision), true)
	require.NoError(t, err)
	return len(rows)
}

func TestQualifyingRevisionBeginStageCommit(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	oldRows := []games.Game{
		testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
		testGame(eventID, 2, games.GamePhaseQualifying, 1, 2),
	}
	committed := createActiveGames(t, ctx, eventID, oldRows)
	require.Equal(t, 2, committed.LastGameNo)
	require.NotZero(t, committed.ActiveQualifyingRevision)

	newRows := make([]games.Game, 0, 120)
	for i := 0; i < 120; i++ {
		newRows = append(newRows, testGame(eventID, 3+i, games.GamePhaseQualifying, i/10+1, i%10+1))
	}
	pending := games.PendingQualifyingWrite{
		JobID:         uuid.New(),
		BaseRevision:  committed.ActiveQualifyingRevision,
		NewRevision:   committed.Version + 1,
		NewLastGameNo: 122,
	}

	require.NoError(t, db.BeginQualifyingWrite(ctx, eventID, committed.Version, pending))

	afterBegin, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, committed.Version+1, afterBegin.Version, "begin increments the event version")
	assert.Equal(t, committed.LastGameNo, afterBegin.LastGameNo, "begin leaves the high-water mark alone")
	assert.Equal(t, committed.ActiveQualifyingRevision, afterBegin.ActiveQualifyingRevision, "the old schedule stays active")
	require.NotNil(t, afterBegin.PendingQualifyingWrite)
	assert.Equal(t, pending, *afterBegin.PendingQualifyingWrite)

	// Staging spans two transactions (99 + 21 rows) and must not bump the
	// event version, high-water mark, or active revision.
	require.NoError(t, db.StageQualifyingGames(ctx, eventID, pending, newRows))

	afterStage, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, afterBegin.Version, afterStage.Version, "staging chunks do not bump the event version")
	assert.Equal(t, committed.LastGameNo, afterStage.LastGameNo, "staging does not advance the high-water mark")
	assert.Equal(t, committed.ActiveQualifyingRevision, afterStage.ActiveQualifyingRevision)

	// Staged rows are invisible to every ordinary/strong read path until the
	// commit. The old schedule is complete at every point.
	assert.ElementsMatch(t, []int{1, 2}, gameNumbers(activeGames(t, ctx, eventID)))
	consistent, err := db.ListGamesForEventConsistent(ctx, eventID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int{1, 2}, gameNumbers(consistent))
	_, err = db.GetGameByNumber(ctx, eventID, 3)
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_GAME_DOES_NOT_EXIST, gameErr.Reason)
	assert.Equal(t, 120, countRevisionRows(t, ctx, eventID, pending.NewRevision),
		"the staged rows exist, just not in the active access path")

	// An active-game write cannot reach a staged row either: its revision is
	// not the event's active revision.
	stagedWrite := newRows[0]
	stagedWrite.Revision = pending.NewRevision
	stagedWrite.Status = games.GameStatusCancelled
	stagedWrite.Version++
	err = db.UpdateGameChecked(ctx, eventID, stagedWrite)
	require.Error(t, err)
	assert.Equal(t, games.GameStatusScheduled, activeGame(t, ctx, eventID, 1).Status)

	require.NoError(t, db.CommitQualifyingWrite(ctx, eventID, pending))

	afterCommit, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, afterBegin.Version+1, afterCommit.Version, "commit increments the event version")
	assert.Equal(t, 122, afterCommit.LastGameNo)
	assert.Equal(t, pending.NewRevision, afterCommit.ActiveQualifyingRevision)
	assert.Nil(t, afterCommit.PendingQualifyingWrite)

	active := activeGames(t, ctx, eventID)
	require.Len(t, active, 120, "exactly the new revision is active")
	for _, game := range active {
		assert.GreaterOrEqual(t, game.GameNo, 3)
		assert.Equal(t, pending.NewRevision, game.Revision)
	}
	_, err = db.GetGameByNumber(ctx, eventID, 1)
	require.Error(t, err)
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_GAME_DOES_NOT_EXIST, gameErr.Reason)
	assert.Equal(t, 2, countRevisionRows(t, ctx, eventID, committed.ActiveQualifyingRevision),
		"old rows may remain for best-effort GC, but they are unreachable")
}

func TestQualifyingGenerationFailureInjection(t *testing.T) {
	ctx := context.Background()

	t.Run("before any stage", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		committed := createActiveGames(t, ctx, eventID, []games.Game{
			testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
			testGame(eventID, 2, games.GamePhaseQualifying, 1, 2),
		})
		stale := games.PendingQualifyingWrite{
			JobID:         uuid.New(),
			BaseRevision:  committed.ActiveQualifyingRevision,
			NewRevision:   committed.Version + 1,
			NewLastGameNo: 10,
		}
		err := db.BeginQualifyingWrite(ctx, eventID, committed.Version+1, stale)
		require.Error(t, err)

		unauthorized := games.PendingQualifyingWrite{
			JobID:         uuid.New(),
			BaseRevision:  committed.ActiveQualifyingRevision,
			NewRevision:   committed.Version + 1,
			NewLastGameNo: 10,
		}
		err = db.StageQualifyingGames(ctx, eventID, unauthorized,
			[]games.Game{testGame(eventID, 3, games.GamePhaseQualifying, 2, 1)})
		require.Error(t, err)

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Nil(t, event.PendingQualifyingWrite)
		assert.Equal(t, committed.ActiveQualifyingRevision, event.ActiveQualifyingRevision)
		assert.Equal(t, 2, event.LastGameNo)
		assert.ElementsMatch(t, []int{1, 2}, gameNumbers(activeGames(t, ctx, eventID)))
		assert.Equal(t, 0, countRevisionRows(t, ctx, eventID, unauthorized.NewRevision))
	})

	t.Run("between chunks, superseded by an accepted result", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		createActiveGames(t, ctx, eventID, []games.Game{
			testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
			testGame(eventID, 2, games.GamePhaseQualifying, 1, 2),
		})
		event, pending := beginPending(t, ctx, eventID, 10)

		rows := []games.Game{
			testGame(eventID, 3, games.GamePhaseQualifying, 2, 1),
			testGame(eventID, 4, games.GamePhaseQualifying, 2, 2),
			testGame(eventID, 5, games.GamePhaseQualifying, 2, 3),
			testGame(eventID, 6, games.GamePhaseQualifying, 2, 4),
			testGame(eventID, 7, games.GamePhaseQualifying, 2, 5),
		}
		var stagedFirstChunk int
		err := db.stageQualifyingGames(ctx, eventID, pending, rows, 2, func(chunk int) error {
			if chunk == 0 {
				return nil
			}
			stagedFirstChunk = countRevisionRows(t, ctx, eventID, pending.NewRevision)
			// After chunk 0 committed, an accepted result on the active
			// revision supersedes the generation.
			active := activeGame(t, ctx, eventID, 1)
			active.Status = games.GameStatusCompleted
			active.ScoreA, active.ScoreB = ptrInt(10), ptrInt(5)
			active.Version++
			return db.UpdateGameChecked(ctx, eventID, active)
		})
		require.Error(t, err, "the second chunk must fail once the job is superseded")
		assert.Equal(t, 2, stagedFirstChunk, "the first chunk did commit (to a hidden revision)")

		after, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Nil(t, after.PendingQualifyingWrite)
		assert.Equal(t, event.ActiveQualifyingRevision, after.ActiveQualifyingRevision)
		assert.Equal(t, event.LastGameNo, after.LastGameNo, "old high-water mark untouched")
		assert.Equal(t, event.Version+1, after.Version, "only the accepted result bumped it")

		visible := activeGames(t, ctx, eventID)
		require.Len(t, visible, 2)
		assert.Equal(t, games.GameStatusCompleted, activeGame(t, ctx, eventID, 1).Status)
		assert.Equal(t, 2, countRevisionRows(t, ctx, eventID, pending.NewRevision),
			"the partially staged rows stay invisible")

		require.Error(t, db.CommitQualifyingWrite(ctx, eventID, pending))
		assert.Len(t, activeGames(t, ctx, eventID), 2)
	})

	t.Run("before commit, superseded by an accepted manual write", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		committed := createActiveGames(t, ctx, eventID, []games.Game{
			testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
			testGame(eventID, 2, games.GamePhaseQualifying, 1, 2),
		})
		_, pending := beginPending(t, ctx, eventID, 10)
		require.NoError(t, db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
			testGame(eventID, 3, games.GamePhaseQualifying, 2, 1),
			testGame(eventID, 4, games.GamePhaseQualifying, 2, 2),
		}))

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		manual := testGame(eventID, event.LastGameNo+1, games.GamePhaseQualifying, 3, 1)
		manual.Revision = event.ActiveQualifyingRevision
		require.NoError(t, db.CreateScheduledGame(ctx, eventID, event.Version, manual))

		after, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Nil(t, after.PendingQualifyingWrite)
		assert.Equal(t, event.Version+1, after.Version)
		assert.Equal(t, manual.GameNo, after.LastGameNo)
		assert.Equal(t, committed.ActiveQualifyingRevision, after.ActiveQualifyingRevision)

		require.Error(t, db.CommitQualifyingWrite(ctx, eventID, pending))
		assert.ElementsMatch(t, []int{1, 2, manual.GameNo}, gameNumbers(activeGames(t, ctx, eventID)))
		assert.Equal(t, 2, countRevisionRows(t, ctx, eventID, pending.NewRevision))
	})
}

func TestStaleGenerationCannotStageOrCommit(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	committed := createActiveGames(t, ctx, eventID, []games.Game{
		testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
		testGame(eventID, 2, games.GamePhaseQualifying, 1, 2),
	})

	first, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	job1 := games.PendingQualifyingWrite{
		JobID:         uuid.New(),
		BaseRevision:  committed.ActiveQualifyingRevision,
		NewRevision:   first.Version + 1,
		NewLastGameNo: 10,
	}
	require.NoError(t, db.BeginQualifyingWrite(ctx, eventID, first.Version, job1))
	require.NoError(t, db.StageQualifyingGames(ctx, eventID, job1, []games.Game{
		testGame(eventID, 3, games.GamePhaseQualifying, 2, 1),
	}))

	second, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	job2 := games.PendingQualifyingWrite{
		JobID:         uuid.New(),
		BaseRevision:  committed.ActiveQualifyingRevision,
		NewRevision:   second.Version + 1,
		NewLastGameNo: 20,
	}
	require.NoError(t, db.BeginQualifyingWrite(ctx, eventID, second.Version, job2))

	// Job 1 is now stale: both its next chunk and its commit are refused.
	require.Error(t, db.StageQualifyingGames(ctx, eventID, job1, []games.Game{
		testGame(eventID, 4, games.GamePhaseQualifying, 2, 2),
	}))
	require.Error(t, db.CommitQualifyingWrite(ctx, eventID, job1))

	require.NoError(t, db.StageQualifyingGames(ctx, eventID, job2, []games.Game{
		testGame(eventID, 5, games.GamePhaseQualifying, 2, 1),
		testGame(eventID, 6, games.GamePhaseQualifying, 2, 2),
		testGame(eventID, 7, games.GamePhaseQualifying, 2, 3),
	}))
	require.NoError(t, db.CommitQualifyingWrite(ctx, eventID, job2))

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, job2.NewRevision, after.ActiveQualifyingRevision)
	assert.Equal(t, job2.NewLastGameNo, after.LastGameNo)
	assert.Nil(t, after.PendingQualifyingWrite)
	assert.ElementsMatch(t, []int{5, 6, 7}, gameNumbers(activeGames(t, ctx, eventID)),
		"only the second job's rows become active; the first job's staged row stays hidden")
	require.Error(t, db.CommitQualifyingWrite(ctx, eventID, job1))
}

func TestResultWritesRaceStagedGeneration(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	committed := createActiveGames(t, ctx, eventID, []games.Game{
		testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
		testGame(eventID, 2, games.GamePhaseQualifying, 1, 2),
	})
	_, pending := beginPending(t, ctx, eventID, 10)
	require.NoError(t, db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
		testGame(eventID, 3, games.GamePhaseQualifying, 2, 1),
		testGame(eventID, 4, games.GamePhaseQualifying, 2, 2),
	}))

	game1 := activeGame(t, ctx, eventID, 1)
	game2 := activeGame(t, ctx, eventID, 2)
	before, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)

	game1.Status = games.GameStatusCompleted
	game1.ScoreA, game1.ScoreB = ptrInt(10), ptrInt(5)
	game1.Version++
	require.NoError(t, db.UpdateGameChecked(ctx, eventID, game1),
		"a result write still lands on the active revision while a generation is staged")

	// The first result cleared the pending job; a second, independent result
	// on another game still succeeds without refreshing an event version.
	game2.Status = games.GameStatusCompleted
	game2.ScoreA, game2.ScoreB = ptrInt(8), ptrInt(3)
	game2.Version++
	require.NoError(t, db.UpdateGameChecked(ctx, eventID, game2))

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Nil(t, after.PendingQualifyingWrite)
	assert.Equal(t, committed.ActiveQualifyingRevision, after.ActiveQualifyingRevision)
	assert.Equal(t, before.Version+2, after.Version, "each independent result bumps the event version")
	assert.Equal(t, committed.LastGameNo, after.LastGameNo)

	// The stale generation can no longer stage or commit, and the recorded
	// results are not overwritten by anything it wrote earlier.
	require.Error(t, db.CommitQualifyingWrite(ctx, eventID, pending))
	require.Error(t, db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
		testGame(eventID, 5, games.GamePhaseQualifying, 3, 1),
	}))
	visible := activeGames(t, ctx, eventID)
	require.Len(t, visible, 2)
	assert.Equal(t, games.GameStatusCompleted, activeGame(t, ctx, eventID, 1).Status)
	assert.Equal(t, games.GameStatusCompleted, activeGame(t, ctx, eventID, 2).Status)
	assert.Equal(t, 2, countRevisionRows(t, ctx, eventID, pending.NewRevision))
}

func TestManualWritesClearPendingGeneration(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name  string
		apply func(t *testing.T, ctx context.Context, eventID uuid.UUID, event events.Event)
	}{
		{
			name: "create",
			apply: func(t *testing.T, ctx context.Context, eventID uuid.UUID, event events.Event) {
				game := testGame(eventID, event.LastGameNo+1, games.GamePhaseQualifying, 2, 1)
				game.Revision = event.ActiveQualifyingRevision
				require.NoError(t, db.CreateScheduledGame(ctx, eventID, event.Version, game))
			},
		},
		{
			name: "delete",
			apply: func(t *testing.T, ctx context.Context, eventID uuid.UUID, event events.Event) {
				game := activeGame(t, ctx, eventID, 1)
				require.NoError(t, db.DeleteScheduledGame(ctx, eventID, event.Version, game))
			},
		},
		{
			name: "schedule edit",
			apply: func(t *testing.T, ctx context.Context, eventID uuid.UUID, event events.Event) {
				stored := activeGame(t, ctx, eventID, 1)
				updated := stored
				notes := "court 2"
				updated.Notes = &notes
				updated.Version++
				require.NoError(t, db.UpdateGameScheduleChecked(ctx, eventID, event.Version, stored, updated))
			},
		},
		{
			name: "format edit",
			apply: func(t *testing.T, ctx context.Context, eventID uuid.UUID, event events.Event) {
				stored := activeGame(t, ctx, eventID, 1)
				target := 7
				stored.MatchFormat = &games.MatchFormat{TargetScore: &target}
				stored.Version++
				require.NoError(t, db.UpdateGameFormatChecked(ctx, eventID, event.Version, stored))
			},
		},
		{
			name: "qualifying result",
			apply: func(t *testing.T, ctx context.Context, eventID uuid.UUID, event events.Event) {
				stored := activeGame(t, ctx, eventID, 1)
				stored.Status = games.GameStatusCompleted
				stored.ScoreA, stored.ScoreB = ptrInt(10), ptrInt(5)
				stored.Version++
				require.NoError(t, db.UpdateGameChecked(ctx, eventID, stored))
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetTable(ctx)
			eventID := uuid.New()
			seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
			createActiveGames(t, ctx, eventID, []games.Game{
				testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
				testGame(eventID, 2, games.GamePhaseQualifying, 1, 2),
			})
			_, pending := beginPending(t, ctx, eventID, 10)
			require.NoError(t, db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
				testGame(eventID, 3, games.GamePhaseQualifying, 2, 1),
			}))

			before, err := db.GetEvent(ctx, eventID)
			require.NoError(t, err)
			tc.apply(t, ctx, eventID, before)

			after, err := db.GetEvent(ctx, eventID)
			require.NoError(t, err)
			assert.Nil(t, after.PendingQualifyingWrite, "an accepted active mutation supersedes the generation")
			assert.Equal(t, before.Version+1, after.Version, "the accepted mutation bumps the event version")
			assert.Equal(t, before.ActiveQualifyingRevision, after.ActiveQualifyingRevision)

			require.Error(t, db.CommitQualifyingWrite(ctx, eventID, pending))
			require.Error(t, db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
				testGame(eventID, 4, games.GamePhaseQualifying, 2, 2),
			}))
			assert.Equal(t, 1, countRevisionRows(t, ctx, eventID, pending.NewRevision))
		})
	}
}

func TestParticipationWritesClearPendingGeneration(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	createActiveGames(t, ctx, eventID, []games.Game{
		testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
	})
	teamID := uuid.New()

	participation := teams.Participation{
		EventID: eventID,
		TeamID:  teamID,
		Status:  teams.ParticipationStatusConfirmed,
		Version: 1,
	}
	history := teams.TeamHistory{
		TeamID:    teamID,
		EventID:   eventID,
		EventName: "Games Test Event",
		EventDate: time.Now().UTC(),
		Status:    teams.ParticipationStatusConfirmed,
		Version:   1,
	}

	_, pending := beginPending(t, ctx, eventID, 10)
	require.NoError(t, db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
		testGame(eventID, 2, games.GamePhaseQualifying, 2, 1),
	}))
	before, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	require.NoError(t, db.SeedParticipation(ctx, participation, history, before.Version))

	afterSeed, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Nil(t, afterSeed.PendingQualifyingWrite)
	assert.Equal(t, before.Version+1, afterSeed.Version)
	require.Error(t, db.CommitQualifyingWrite(ctx, eventID, pending))

	_, pending = beginPending(t, ctx, eventID, 10)
	require.NoError(t, db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
		testGame(eventID, 3, games.GamePhaseQualifying, 2, 1),
	}))
	beforeRemove, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	require.NoError(t, db.RemoveParticipation(ctx, eventID, teamID, beforeRemove.Version))

	afterRemove, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Nil(t, afterRemove.PendingQualifyingWrite)
	assert.Equal(t, beforeRemove.Version+1, afterRemove.Version)
	require.Error(t, db.CommitQualifyingWrite(ctx, eventID, pending))
}

func TestFinalizeRaceWithPendingGeneration(t *testing.T) {
	ctx := context.Background()

	t.Run("accepted finalize supersedes the pending job", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		completed := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
		completed.Status = games.GameStatusCompleted
		completed.ScoreA, completed.ScoreB = ptrInt(10), ptrInt(5)
		createActiveGames(t, ctx, eventID, []games.Game{completed})

		_, pending := beginPending(t, ctx, eventID, 10)
		require.NoError(t, db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
			testGame(eventID, 2, games.GamePhaseQualifying, 2, 1),
		}))

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		body := event
		body.Phase = events.EventPhaseFinalized
		updated, err := events.UpdateEvent(ctx, db, db, eventID, body)
		require.NoError(t, err)
		assert.Equal(t, events.EventPhaseFinalized, updated.Phase)
		assert.Nil(t, updated.PendingQualifyingWrite)
		assert.Equal(t, event.Version+1, updated.Version)

		require.Error(t, db.CommitQualifyingWrite(ctx, eventID, pending))
		after, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Equal(t, events.EventPhaseFinalized, after.Phase)
		assert.Equal(t, event.ActiveQualifyingRevision, after.ActiveQualifyingRevision)
		assert.ElementsMatch(t, []int{1}, gameNumbers(activeGames(t, ctx, eventID)))
	})

	t.Run("a finalize built on a pre-commit read loses the version CAS", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		completed := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
		completed.Status = games.GameStatusCompleted
		completed.ScoreA, completed.ScoreB = ptrInt(10), ptrInt(5)
		createActiveGames(t, ctx, eventID, []games.Game{completed})

		_, pending := beginPending(t, ctx, eventID, 10)
		require.NoError(t, db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
			testGame(eventID, 2, games.GamePhaseQualifying, 2, 1),
		}))
		stale, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		require.NoError(t, db.CommitQualifyingWrite(ctx, eventID, pending))

		stale.Phase = events.EventPhaseFinalized
		stale.PendingQualifyingWrite = nil
		stale.Version++
		err = db.UpdateEvent(ctx, stale)
		require.Error(t, err)
		var eventErr *events.Error
		require.ErrorAs(t, err, &eventErr)
		assert.Equal(t, events.REASON_VERSION_CONFLICT, eventErr.Reason)

		after, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Equal(t, events.EventPhaseQualifying, after.Phase)
		assert.Equal(t, pending.NewRevision, after.ActiveQualifyingRevision)
	})
}

func bracketFixture(eventID uuid.UUID, teamIDs []uuid.UUID, firstGameNo int) (games.BracketSnapshot, int, []games.Game) {
	bracket, err := games.GenerateSingleElimination(eventID, teamIDs)
	if err != nil {
		panic(err)
	}
	for i := range bracket {
		bracket[i].GameNo = firstGameNo + i
	}
	last := firstGameNo + len(bracket) - 1
	qualifying := make([]games.TeamStanding, 0, len(teamIDs))
	seeds := make([]games.BracketSeed, 0, len(teamIDs))
	for i, teamID := range teamIDs {
		qualifying = append(qualifying, games.TeamStanding{
			TeamRecord:     games.TeamRecord{TeamID: teamID, TeamName: fmt.Sprintf("Team %d", i+1)},
			QualifyingRank: i + 1,
		})
		seeds = append(seeds, games.BracketSeed{TeamID: teamID, Seed: i + 1, QualifyingRank: i + 1})
	}
	return games.BracketSnapshot{EventID: eventID, Qualifying: qualifying, Seeds: seeds}, last, bracket
}

func TestBracketGenerationRaceWithPendingGeneration(t *testing.T) {
	ctx := context.Background()

	t.Run("accepted bracket generation supersedes the pending job", func(t *testing.T) {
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
		before, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)

		teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
		snapshot, last, bracket := bracketFixture(eventID, teamIDs, 20)
		snapshot.Version = before.Version + 1
		require.NoError(t, db.ReplaceBracket(ctx, eventID, before.Version, events.EventPhaseQualifying, snapshot, last, bracket))

		after, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Equal(t, events.EventPhasePlayoffs, after.Phase)
		assert.Nil(t, after.PendingQualifyingWrite, "the accepted bracket mutation clears pending")
		assert.Equal(t, before.ActiveQualifyingRevision, after.ActiveQualifyingRevision)
		assert.Equal(t, before.Version+1, after.Version)
		assert.Equal(t, last, after.LastGameNo)

		require.Error(t, db.CommitQualifyingWrite(ctx, eventID, pending))
		_, err = db.GetGameByNumber(ctx, eventID, 2)
		require.Error(t, err, "the staged row never becomes visible")
	})

	t.Run("a bracket built on a pre-commit read loses the version CAS", func(t *testing.T) {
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
		stale, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		require.NoError(t, db.CommitQualifyingWrite(ctx, eventID, pending))

		teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
		snapshot, last, bracket := bracketFixture(eventID, teamIDs, 20)
		snapshot.Version = stale.Version + 1
		err = db.ReplaceBracket(ctx, eventID, stale.Version, events.EventPhaseQualifying, snapshot, last, bracket)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)

		after, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Equal(t, events.EventPhaseQualifying, after.Phase)
		assert.Equal(t, pending.NewRevision, after.ActiveQualifyingRevision)
	})
}

func TestStaleRevisionZeroWritesAreNotRetargeted(t *testing.T) {
	ctx := context.Background()

	setup := func(t *testing.T) (uuid.UUID, games.Game) {
		t.Helper()
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

		// Revision zero is a real initial active revision. Seed one row there
		// without going through a generation commit.
		putGameRows(t, ctx, testGame(eventID, 1, games.GamePhaseQualifying, 1, 1))
		stale, err := db.GetGameByNumber(ctx, eventID, 1)
		require.NoError(t, err)
		require.Zero(t, stale.Revision)

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		require.Zero(t, event.ActiveQualifyingRevision)
		pending := games.PendingQualifyingWrite{
			JobID:         uuid.New(),
			BaseRevision:  0,
			NewRevision:   event.Version + 1,
			NewLastGameNo: 1,
		}
		require.NoError(t, db.BeginQualifyingWrite(ctx, eventID, event.Version, pending))
		// Deliberately use the same slot, GameNo, and row Version as the old
		// revision: if a write were re-targeted to the active revision instead
		// of failing the revision guard, it would land on this row.
		require.NoError(t, db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
			testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
		}))
		require.NoError(t, db.CommitQualifyingWrite(ctx, eventID, pending))

		after, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		require.NotZero(t, after.ActiveQualifyingRevision)
		require.Equal(t, pending.NewRevision, after.ActiveQualifyingRevision)
		return eventID, stale
	}

	t.Run("result", func(t *testing.T) {
		eventID, stale := setup(t)
		stale.Status = games.GameStatusCompleted
		stale.ScoreA, stale.ScoreB = ptrInt(10), ptrInt(5)
		stale.Version++
		err := db.UpdateGameChecked(ctx, eventID, stale)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)
	})

	t.Run("delete", func(t *testing.T) {
		eventID, stale := setup(t)
		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		err = db.DeleteScheduledGame(ctx, eventID, event.Version, stale)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)
	})

	t.Run("schedule", func(t *testing.T) {
		eventID, stale := setup(t)
		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		updated := stale
		notes := "stale"
		updated.Notes = &notes
		updated.Version++
		err = db.UpdateGameScheduleChecked(ctx, eventID, event.Version, stale, updated)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)
	})

	t.Run("format", func(t *testing.T) {
		eventID, stale := setup(t)
		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		target := 7
		stale.MatchFormat = &games.MatchFormat{TargetScore: &target}
		stale.Version++
		err = db.UpdateGameFormatChecked(ctx, eventID, event.Version, stale)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)
	})

	// None of the rejected writes may touch the new active revision, even
	// though the new row shares the old row's slot, GameNo, and Version.
	t.Run("new revision remains untouched", func(t *testing.T) {
		eventID, _ := setup(t)
		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		active := activeGame(t, ctx, eventID, 1)
		assert.Equal(t, event.ActiveQualifyingRevision, active.Revision)
		assert.Equal(t, games.GameStatusScheduled, active.Status)
		assert.Nil(t, active.ScoreA)
		assert.Nil(t, active.Notes)
		assert.Nil(t, active.MatchFormat)
		assert.Equal(t, 1, countRevisionRows(t, ctx, eventID, 0),
			"the old revision row is still there, just unreachable")
	})
}

func TestStageRejectsRowsOutsideTheTargetRevision(t *testing.T) {
	ctx := context.Background()

	newPending := func(t *testing.T, eventID uuid.UUID) games.PendingQualifyingWrite {
		t.Helper()
		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		pending := games.PendingQualifyingWrite{
			JobID:         uuid.New(),
			BaseRevision:  event.ActiveQualifyingRevision,
			NewRevision:   event.Version + 1,
			NewLastGameNo: 10,
		}
		require.NoError(t, db.BeginQualifyingWrite(ctx, eventID, event.Version, pending))
		return pending
	}

	t.Run("wrong event is rejected before any write", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		pending := newPending(t, eventID)

		other := testGame(uuid.New(), 3, games.GamePhaseQualifying, 1, 1)
		err := db.StageQualifyingGames(ctx, eventID, pending, []games.Game{other})
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_INVALID_SCHEDULE, gameErr.Reason)
		assert.Equal(t, 0, countRevisionRows(t, ctx, eventID, pending.NewRevision))
		_, err = db.GetGameByNumber(ctx, eventID, other.GameNo)
		require.Error(t, err)
	})

	t.Run("phase change is a structural staging barrier", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		pending := newPending(t, eventID)

		// Bypass the API and flip only the phase, leaving the pending record
		// installed: the staging transaction must still refuse to write.
		_, err := dynamoClient.UpdateItem(ctx, &dynamodb.UpdateItemInput{
			TableName: aws.String(tableName),
			Key: map[string]types.AttributeValue{
				"PK": &types.AttributeValueMemberS{Value: eventPK(eventID)},
				"SK": &types.AttributeValueMemberS{Value: eventSK(eventID)},
			},
			UpdateExpression: aws.String("SET #phase = :phase"),
			ExpressionAttributeNames: map[string]string{
				"#phase": "Phase",
			},
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":phase": &types.AttributeValueMemberS{Value: string(events.EventPhasePlayoffs)},
			},
		})
		require.NoError(t, err)

		err = db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
			testGame(eventID, 3, games.GamePhaseQualifying, 1, 1),
		})
		require.Error(t, err)
		assert.Equal(t, 0, countRevisionRows(t, ctx, eventID, pending.NewRevision))
	})

	t.Run("PLAYOFF row is rejected before any write", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		pending := newPending(t, eventID)

		playoff := testGame(eventID, 3, games.GamePhasePlayoff, 1, 1)
		err := db.StageQualifyingGames(ctx, eventID, pending, []games.Game{playoff})
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_INVALID_GAME_PHASE, gameErr.Reason)
		assert.Equal(t, 0, countRevisionRows(t, ctx, eventID, pending.NewRevision))
		_, err = db.GetGameByNumber(ctx, eventID, playoff.GameNo)
		require.Error(t, err)
		playoffRows, err := db.queryGamePartition(ctx, gamePK(eventID, games.GamePhasePlayoff, 0), true)
		require.NoError(t, err)
		assert.Empty(t, playoffRows)
	})
}

func TestBeginRejectsRevisionNotAllocatedFromEventVersion(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)

	pending := games.PendingQualifyingWrite{
		JobID:         uuid.New(),
		BaseRevision:  event.ActiveQualifyingRevision,
		NewRevision:   event.Version + 2,
		NewLastGameNo: 10,
	}
	err = db.BeginQualifyingWrite(ctx, eventID, event.Version, pending)
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_INVALID_SCHEDULE, gameErr.Reason)

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Nil(t, after.PendingQualifyingWrite)
	assert.Equal(t, event.Version, after.Version)
}

func TestScheduleUpdateTreatsRevisionAsGameIdentity(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	createActiveGames(t, ctx, eventID, []games.Game{
		testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
	})

	stored := activeGame(t, ctx, eventID, 1)
	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	updated := stored
	updated.Revision++
	updated.Version++

	err = db.UpdateGameScheduleChecked(ctx, eventID, event.Version, stored, updated)
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_INVALID_SCHEDULE, gameErr.Reason)

	unchanged := activeGame(t, ctx, eventID, 1)
	assert.Equal(t, stored.Revision, unchanged.Revision)
	assert.Equal(t, stored.Version, unchanged.Version)
}
