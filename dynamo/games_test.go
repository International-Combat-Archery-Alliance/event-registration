package dynamo

import (
	"context"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/Rhymond/go-money"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testGame(eventID uuid.UUID, gameNo int, phase games.GamePhase, round, seq int) games.Game {
	a, b := uuid.New(), uuid.New()
	return games.Game{
		ID:      uuid.New(),
		EventID: eventID,
		GameNo:  gameNo,
		Phase:   phase,
		Round:   round,
		Seq:     seq,
		Status:  games.GameStatusScheduled,
		SideA:   games.Side{TeamID: &a},
		SideB:   games.Side{TeamID: &b},
		Version: 1,
	}
}

func testGameEvent(eventID uuid.UUID, phase events.EventPhase) events.Event {
	return events.Event{
		ID:                    eventID,
		Name:                  "Games Test Event",
		TimeZone:              time.UTC,
		StartTime:             time.Now().UTC(),
		EndTime:               time.Now().Add(time.Hour).UTC(),
		RegistrationCloseTime: time.Now().Add(-time.Hour).UTC(),
		RegistrationOptions:   []events.EventRegistrationOption{{RegType: events.BY_TEAM, Price: money.New(1000, "USD")}},
		Version:               1,
		Phase:                 phase,
	}
}

func seedGameEvent(t *testing.T, ctx context.Context, eventID uuid.UUID, phase events.EventPhase) {
	t.Helper()
	require.NoError(t, db.CreateEvent(ctx, testGameEvent(eventID, phase)))
}

func TestGameKeys(t *testing.T) {
	assert.Equal(t, "GAME#QUALIFYING#03#07", gameSK(games.GamePhaseQualifying, 3, 7))
	assert.Equal(t, "GAME#PLAYOFF#01#10", gameSK(games.GamePhasePlayoff, 1, 10))

	t.Run("lexical order equals schedule order within a phase", func(t *testing.T) {
		keys := []string{
			gameSK(games.GamePhaseQualifying, 1, 9),
			gameSK(games.GamePhaseQualifying, 1, 10),
			gameSK(games.GamePhaseQualifying, 2, 1),
			gameSK(games.GamePhaseQualifying, 10, 1),
		}
		for i := 1; i < len(keys); i++ {
			assert.Less(t, keys[i-1], keys[i])
		}
	})
}

func TestCreateAndGetGame(t *testing.T) {
	ctx := context.Background()

	t.Run("round trip preserves every field", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		nextID, prevA, prevB := uuid.New(), uuid.New(), uuid.New()
		nextSlot := games.GameSlotB
		forfeitSide := games.GameSlotA
		notes := "semifinal"
		targetScore, timeLimitSeconds := 7, 1200
		formatNotes := "Higher score wins when time expires"
		start := time.Now().UTC().Truncate(time.Second)
		a, b := uuid.New(), uuid.New()

		game := games.Game{
			ID:           uuid.New(),
			EventID:      eventID,
			GameNo:       7,
			Phase:        games.GamePhasePlayoff,
			Round:        2,
			Seq:          3,
			Status:       games.GameStatusForfeit,
			SideA:        games.Side{TeamID: &a},
			SideB:        games.Side{TeamID: &b},
			ScoreA:       ptrInt(7),
			ScoreB:       ptrInt(2),
			ForfeitSide:  &forfeitSide,
			NextGameID:   &nextID,
			NextGameSlot: &nextSlot,
			PrevAID:      &prevA,
			PrevBID:      &prevB,
			Notes:        &notes,
			MatchFormat: &games.MatchFormat{
				TargetScore:      &targetScore,
				TimeLimitSeconds: &timeLimitSeconds,
				Notes:            &formatNotes,
			},
			StartTime: &start,
			Version:   1,
		}
		require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{game}))

		got, err := db.GetGameByNumber(ctx, eventID, game.GameNo)
		require.NoError(t, err)
		assert.Equal(t, game.ID, got.ID)
		assert.Equal(t, game.EventID, got.EventID)
		assert.Equal(t, game.GameNo, got.GameNo)
		assert.Equal(t, game.Phase, got.Phase)
		assert.Equal(t, game.Round, got.Round)
		assert.Equal(t, game.Seq, got.Seq)
		assert.Equal(t, game.Status, got.Status)
		assert.Equal(t, *game.SideA.TeamID, *got.SideA.TeamID)
		assert.Equal(t, *game.SideB.TeamID, *got.SideB.TeamID)
		assert.Equal(t, game.ScoreA, got.ScoreA)
		assert.Equal(t, game.ScoreB, got.ScoreB)
		assert.Equal(t, *game.ForfeitSide, *got.ForfeitSide)
		assert.Equal(t, *game.NextGameID, *got.NextGameID)
		assert.Equal(t, *game.NextGameSlot, *got.NextGameSlot)
		assert.Equal(t, *game.PrevAID, *got.PrevAID)
		assert.Equal(t, *game.PrevBID, *got.PrevBID)
		assert.Equal(t, *game.Notes, *got.Notes)
		require.NotNil(t, got.MatchFormat)
		assert.Equal(t, *game.MatchFormat.TargetScore, *got.MatchFormat.TargetScore)
		assert.Equal(t, *game.MatchFormat.TimeLimitSeconds, *got.MatchFormat.TimeLimitSeconds)
		assert.Equal(t, *game.MatchFormat.Notes, *got.MatchFormat.Notes)
		assert.True(t, game.StartTime.Equal(*got.StartTime))
		assert.Equal(t, 1, got.Version)
	})

	t.Run("stored sort key is zero-padded", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		game := testGame(eventID, 1, games.GamePhaseQualifying, 3, 7)
		require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{game}))

		key, err := attributevalue.MarshalMap(map[string]any{
			"PK": gamePK(eventID),
			"SK": gameSK(games.GamePhaseQualifying, 3, 7),
		})
		require.NoError(t, err)
		out, err := dynamoClient.GetItem(ctx, &dynamodb.GetItemInput{
			TableName: aws.String(tableName),
			Key:       key,
		})
		require.NoError(t, err)
		require.NotEmpty(t, out.Item)
	})

	t.Run("get missing game returns not-exist", func(t *testing.T) {
		resetTable(ctx)
		_, err := db.GetGameByNumber(ctx, uuid.New(), 1)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_GAME_DOES_NOT_EXIST, gameErr.Reason)
	})
}

func TestGameRoundTripPlayoffLinks(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	nextID, loserNextID, prevA, prevB := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	sideSourceA, sideSourceB := uuid.New(), uuid.New()
	nextSlot, loserSlot := games.GameSlotA, games.GameSlotB
	a, b := uuid.New(), uuid.New()

	game := games.Game{
		ID:                uuid.New(),
		EventID:           eventID,
		GameNo:            1,
		Phase:             games.GamePhasePlayoff,
		Round:             1,
		Seq:               1,
		Status:            games.GameStatusScheduled,
		SideA:             games.Side{TeamID: &a, AdvancedFrom: &sideSourceA},
		SideB:             games.Side{TeamID: &b, AdvancedFrom: &sideSourceB},
		NextGameID:        &nextID,
		NextGameSlot:      &nextSlot,
		LoserNextGameID:   &loserNextID,
		LoserNextGameSlot: &loserSlot,
		PrevAID:           &prevA,
		PrevAOutcome:      games.GameFeedLoser,
		PrevBID:           &prevB,
		PrevBOutcome:      games.GameFeedWinner,
		Version:           1,
	}
	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{game}))

	got, err := db.GetGameByNumber(ctx, eventID, game.GameNo)
	require.NoError(t, err)
	assert.Equal(t, *game.NextGameID, *got.NextGameID)
	assert.Equal(t, *game.NextGameSlot, *got.NextGameSlot)
	assert.Equal(t, *game.LoserNextGameID, *got.LoserNextGameID)
	assert.Equal(t, *game.LoserNextGameSlot, *got.LoserNextGameSlot)
	assert.Equal(t, game.PrevAOutcome, got.PrevAOutcome, "LOSER round-trips exactly")
	assert.Equal(t, game.PrevBOutcome, got.PrevBOutcome, "an explicit WINNER round-trips exactly")
	require.NotNil(t, got.SideA.AdvancedFrom)
	require.NotNil(t, got.SideB.AdvancedFrom)
	assert.Equal(t, sideSourceA, *got.SideA.AdvancedFrom)
	assert.Equal(t, sideSourceB, *got.SideB.AdvancedFrom)

	zero := games.Game{
		ID:      uuid.New(),
		EventID: eventID,
		GameNo:  2,
		Phase:   games.GamePhasePlayoff,
		Round:   1,
		Seq:     2,
		Status:  games.GameStatusScheduled,
		SideA:   games.Side{TeamID: &a},
		SideB:   games.Side{TeamID: &b},
		Version: 1,
	}
	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{zero}))
	gotZero, err := db.GetGameByNumber(ctx, eventID, zero.GameNo)
	require.NoError(t, err)
	assert.Equal(t, games.GameFeedOutcome(""), gotZero.PrevAOutcome)
	assert.Equal(t, games.GameFeedOutcome(""), gotZero.PrevBOutcome)
	assert.Nil(t, gotZero.SideA.AdvancedFrom)
	assert.Nil(t, gotZero.SideB.AdvancedFrom)
}

// advancingFixture seeds a semifinal that feeds the final's A slot and the
// third-place game's B slot, then returns fresh reads of all three rows.
func advancingFixture(t *testing.T) (eventID uuid.UUID, source, final, third games.Game) {
	t.Helper()
	ctx := context.Background()
	resetTable(ctx)

	eventID = uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	source = testGame(eventID, 1, games.GamePhasePlayoff, 1, 1)
	final = testGame(eventID, 2, games.GamePhasePlayoff, 2, 1)
	final.SideA, final.SideB = games.Side{}, games.Side{}
	third = testGame(eventID, 3, games.GamePhasePlayoff, 3, 1)
	third.SideA, third.SideB = games.Side{}, games.Side{}

	finalSlot, thirdSlot := games.GameSlotA, games.GameSlotB
	source.NextGameID = &final.ID
	source.NextGameSlot = &finalSlot
	source.LoserNextGameID = &third.ID
	source.LoserNextGameSlot = &thirdSlot

	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{source, final, third}))

	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	event.Phase = events.EventPhasePlayoffs
	event.Version++
	require.NoError(t, db.UpdateEvent(ctx, event))

	source, err = db.GetGameByNumber(ctx, eventID, source.GameNo)
	require.NoError(t, err)
	final, err = db.GetGameByNumber(ctx, eventID, final.GameNo)
	require.NoError(t, err)
	third, err = db.GetGameByNumber(ctx, eventID, third.GameNo)
	require.NoError(t, err)
	return eventID, source, final, third
}

func TestUpdateGameResultAdvancing(t *testing.T) {
	ctx := context.Background()

	updatedResult := func(source games.Game) games.Game {
		updated := source
		updated.Status = games.GameStatusCompleted
		updated.ScoreA, updated.ScoreB = ptrInt(10), ptrInt(5)
		updated.Version = source.Version + 1
		return updated
	}

	t.Run("fills both target slots and sets the champion", func(t *testing.T) {
		eventID, source, final, third := advancingFixture(t)
		updated := updatedResult(source)
		winner := *source.SideA.TeamID
		loser := *source.SideB.TeamID

		finalTarget := final
		finalTarget.SideA = games.Side{TeamID: &winner}
		thirdTarget := third
		thirdTarget.SideB = games.Side{TeamID: &loser}

		advances := []games.ResultAdvancement{
			{
				Advancement:   games.Advancement{TargetID: final.ID, Slot: games.GameSlotA, TeamID: winner},
				Target:        finalTarget,
				TargetVersion: final.Version,
			},
			{
				Advancement:   games.Advancement{TargetID: third.ID, Slot: games.GameSlotB, TeamID: loser},
				Target:        thirdTarget,
				TargetVersion: third.Version,
			},
		}
		require.NoError(t, db.UpdateGameResultAdvancing(ctx, eventID, updated, advances, games.ChampionChange{Set: &winner}))

		gotSource, err := db.GetGameByNumber(ctx, eventID, source.GameNo)
		require.NoError(t, err)
		assert.Equal(t, games.GameStatusCompleted, gotSource.Status)
		assert.Equal(t, 2, gotSource.Version)

		gotFinal, err := db.GetGameByNumber(ctx, eventID, final.GameNo)
		require.NoError(t, err)
		assert.Equal(t, winner, *gotFinal.SideA.TeamID)
		assert.Nil(t, gotFinal.SideB.TeamID)
		assert.Equal(t, final.Version+1, gotFinal.Version, "a target fill bumps its version")

		gotThird, err := db.GetGameByNumber(ctx, eventID, third.GameNo)
		require.NoError(t, err)
		assert.Equal(t, loser, *gotThird.SideB.TeamID)
		assert.Equal(t, third.Version+1, gotThird.Version)

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		require.NotNil(t, event.ChampionTeamID)
		assert.Equal(t, winner, *event.ChampionTeamID)
		assert.Equal(t, 3, event.Version, "the champion update bumps the event version")
	})

	t.Run("bumps the event version on a plain result write", func(t *testing.T) {
		eventID, source, _, _ := advancingFixture(t)

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		before := event.Version

		require.NoError(t, db.UpdateGameResultAdvancing(ctx, eventID, updatedResult(source), nil, games.ChampionChange{}))

		event, err = db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Equal(t, before+1, event.Version, "every result write bumps the event version (upstream result-write contract)")
	})

	t.Run("a stale target version rolls back the whole transaction", func(t *testing.T) {
		eventID, source, final, _ := advancingFixture(t)
		updated := updatedResult(source)
		winner := *source.SideA.TeamID
		finalTarget := final
		finalTarget.SideA = games.Side{TeamID: &winner}

		advances := []games.ResultAdvancement{
			{
				Advancement:   games.Advancement{TargetID: final.ID, Slot: games.GameSlotA, TeamID: winner},
				Target:        finalTarget,
				TargetVersion: 99,
			},
		}
		err := db.UpdateGameResultAdvancing(ctx, eventID, updated, advances, games.ChampionChange{Set: &winner})
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)

		gotSource, err := db.GetGameByNumber(ctx, eventID, source.GameNo)
		require.NoError(t, err)
		assert.Equal(t, games.GameStatusScheduled, gotSource.Status, "the result is rolled back")
		assert.Equal(t, 1, gotSource.Version)

		gotFinal, err := db.GetGameByNumber(ctx, eventID, final.GameNo)
		require.NoError(t, err)
		assert.Nil(t, gotFinal.SideA.TeamID, "the target is untouched")
		assert.Equal(t, 1, gotFinal.Version)

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Nil(t, event.ChampionTeamID)
		assert.Equal(t, 2, event.Version)
	})

	t.Run("a target at the same version but a different game number is rejected", func(t *testing.T) {
		eventID, source, final, _ := advancingFixture(t)
		updated := updatedResult(source)
		winner := *source.SideA.TeamID

		finalTarget := final
		finalTarget.SideA = games.Side{TeamID: &winner}
		// Simulate a caller whose target is a different game regenerated at
		// the same slot: same Version but a different GameNo identity.
		finalTarget.GameNo = 999

		advances := []games.ResultAdvancement{{
			Advancement:   games.Advancement{TargetID: final.ID, Slot: games.GameSlotA, TeamID: winner},
			Target:        finalTarget,
			TargetVersion: final.Version,
		}}
		err := db.UpdateGameResultAdvancing(ctx, eventID, updated, advances, games.ChampionChange{})
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)

		gotSource, err := db.GetGameByNumber(ctx, eventID, source.GameNo)
		require.NoError(t, err)
		assert.Equal(t, games.GameStatusScheduled, gotSource.Status, "the result is rolled back")
	})

	t.Run("clears the champion", func(t *testing.T) {
		eventID, source, _, _ := advancingFixture(t)
		winner := *source.SideA.TeamID

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		event.ChampionTeamID = &winner
		event.Version++
		require.NoError(t, db.UpdateEvent(ctx, event))

		require.NoError(t, db.UpdateGameResultAdvancing(ctx, eventID, updatedResult(source), nil, games.ChampionChange{Clear: true}))

		event, err = db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Nil(t, event.ChampionTeamID)
		assert.Equal(t, 4, event.Version)
	})

	t.Run("a finalized event refuses the result", func(t *testing.T) {
		eventID, source, _, _ := advancingFixture(t)
		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		event.Phase = events.EventPhaseFinalized
		event.Version++
		require.NoError(t, db.UpdateEvent(ctx, event))

		err = db.UpdateGameResultAdvancing(ctx, eventID, updatedResult(source), nil, games.ChampionChange{})
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_EVENT_FINALIZED, gameErr.Reason)
	})

	t.Run("set and clear together is rejected", func(t *testing.T) {
		id := uuid.New()
		err := db.UpdateGameResultAdvancing(ctx, uuid.New(), games.Game{GameNo: 1, Version: 2}, nil,
			games.ChampionChange{Set: &id, Clear: true})
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_INVALID_GAME_RESULT, gameErr.Reason)
	})
}

func TestListGamesForEventOrdering(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	seeds := []games.Game{
		testGame(eventID, 1, games.GamePhasePlayoff, 1, 1),
		testGame(eventID, 2, games.GamePhaseQualifying, 2, 1),
		testGame(eventID, 3, games.GamePhaseQualifying, 1, 2),
		testGame(eventID, 4, games.GamePhaseQualifying, 1, 1),
		testGame(eventID, 5, games.GamePhasePlayoff, 1, 2),
	}
	require.NoError(t, db.CreateGames(ctx, eventID, 1, seeds))

	got, err := db.ListGamesForEvent(ctx, eventID)
	require.NoError(t, err)
	require.Len(t, got, 5)

	want := []struct {
		phase games.GamePhase
		round int
		seq   int
	}{
		{games.GamePhaseQualifying, 1, 1},
		{games.GamePhaseQualifying, 1, 2},
		{games.GamePhaseQualifying, 2, 1},
		{games.GamePhasePlayoff, 1, 1},
		{games.GamePhasePlayoff, 1, 2},
	}
	for i, w := range want {
		assert.Equal(t, w.phase, got[i].Phase, "index %d phase", i)
		assert.Equal(t, w.round, got[i].Round, "index %d round", i)
		assert.Equal(t, w.seq, got[i].Seq, "index %d seq", i)
	}
}

func TestCreateGamesBatches(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	var batch []games.Game
	for i := 0; i < 30; i++ {
		g := testGame(eventID, i+1, games.GamePhaseQualifying, i/5+1, i%5+1)
		batch = append(batch, g)
	}
	require.NoError(t, db.CreateGames(ctx, eventID, 1, batch))

	got, err := db.ListGamesForEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Len(t, got, 30)
}

func TestCreateGamesValidates(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	game := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
	game.GameNo = 0

	err := db.CreateGames(ctx, eventID, 1, []games.Game{game})
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_INVALID_GAME_RESULT, gameErr.Reason)

	got, err := db.ListGamesForEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Empty(t, got, "a rejected batch must write nothing")
}

func TestDeleteGames(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	keep := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
	drop1 := testGame(eventID, 2, games.GamePhaseQualifying, 1, 2)
	drop2 := testGame(eventID, 3, games.GamePhaseQualifying, 2, 1)
	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{keep, drop1, drop2}))

	require.NoError(t, db.DeleteGames(ctx, eventID, 1, []int{drop1.GameNo, drop2.GameNo}))

	got, err := db.ListGamesForEvent(ctx, eventID)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, keep.ID, got[0].ID)
}

func TestDeleteGamesUnknownIDsAreNoOps(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	keep := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{keep}))

	require.NoError(t, db.DeleteGames(ctx, eventID, 1, []int{99}))

	got, err := db.ListGamesForEvent(ctx, eventID)
	require.NoError(t, err)
	require.Len(t, got, 1)
}

func TestDeleteGamesRefusesGamesWithResults(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	scheduled := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
	completed := testGame(eventID, 2, games.GamePhaseQualifying, 1, 2)
	completed.Status = games.GameStatusCompleted
	completed.ScoreA, completed.ScoreB = ptrInt(10), ptrInt(5)
	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{scheduled, completed}))

	err := db.DeleteGames(ctx, eventID, 1, []int{completed.GameNo})
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)

	got, err := db.ListGamesForEvent(ctx, eventID)
	require.NoError(t, err)
	require.Len(t, got, 2, "a refused delete must destroy nothing")
}

func TestDeleteGamesChunksBeyondTransactionCap(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	var batch []games.Game
	var gameNos []int
	for i := 0; i < 120; i++ {
		g := testGame(eventID, i+1, games.GamePhaseQualifying, i/10+1, i%10+1)
		batch = append(batch, g)
		gameNos = append(gameNos, g.GameNo)
	}
	require.NoError(t, db.CreateGames(ctx, eventID, 1, batch))

	require.NoError(t, db.DeleteGames(ctx, eventID, 1, gameNos))

	got, err := db.ListGamesForEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestCreateGamesOverwriteIsLastWriteWins(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	game := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{game}))

	// Puts are conditional on the slot not holding a result, not on emptiness:
	// an unplayed SCHEDULED slot may be replaced, which is what lets a retried
	// replace recover a partially-deleted schedule.
	game.Status = games.GameStatusCancelled
	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{game}))

	got, err := db.GetGameByNumber(ctx, eventID, game.GameNo)
	require.NoError(t, err)
	assert.Equal(t, games.GameStatusCancelled, got.Status)
}

func TestGamesDoNotPolluteEventsListing(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	event := events.Event{
		ID:                    uuid.New(),
		Name:                  "GSI Guard Event",
		TimeZone:              time.UTC,
		StartTime:             time.Now().UTC(),
		EndTime:               time.Now().Add(time.Hour).UTC(),
		RegistrationCloseTime: time.Now().Add(-time.Hour).UTC(),
		RegistrationOptions:   []events.EventRegistrationOption{{RegType: events.BY_TEAM, Price: money.New(1000, "USD")}},
		Version:               1,
		Phase:                 events.EventPhaseQualifying,
	}
	require.NoError(t, db.CreateEvent(ctx, event))
	require.NoError(t, db.CreateGames(ctx, event.ID, event.Version, []games.Game{
		testGame(event.ID, 1, games.GamePhaseQualifying, 1, 1),
		testGame(event.ID, 2, games.GamePhasePlayoff, 1, 1),
	}))

	// Game items must carry no GSI attributes at all; check one item per
	// phase since keys differ by phase prefix.
	for _, sk := range []string{
		gameSK(games.GamePhaseQualifying, 1, 1),
		gameSK(games.GamePhasePlayoff, 1, 1),
	} {
		key, err := attributevalue.MarshalMap(map[string]any{
			"PK": gamePK(event.ID),
			"SK": sk,
		})
		require.NoError(t, err)
		out, err := dynamoClient.GetItem(ctx, &dynamodb.GetItemInput{
			TableName: aws.String(tableName),
			Key:       key,
		})
		require.NoError(t, err)
		require.NotEmpty(t, out.Item)
		for _, attr := range []string{"GSI1PK", "GSI1SK"} {
			_, present := out.Item[attr]
			assert.False(t, present, "game item must not carry %s", attr)
		}
	}

	// The events listing still returns exactly the event master.
	resp, err := db.GetEvents(ctx, 10, nil)
	require.NoError(t, err)
	require.Len(t, resp.Data, 1)
	assert.Equal(t, event.ID, resp.Data[0].ID)
	assert.Equal(t, "GSI Guard Event", resp.Data[0].Name)
}

func ptrInt(i int) *int {
	return &i
}

func TestUpdateGameChecked(t *testing.T) {
	ctx := context.Background()

	newOpenEvent := func() events.Event {
		return events.Event{
			ID:                    uuid.New(),
			Name:                  "Checked Event",
			TimeZone:              time.UTC,
			StartTime:             time.Now().UTC(),
			EndTime:               time.Now().Add(time.Hour).UTC(),
			RegistrationCloseTime: time.Now().Add(-time.Hour).UTC(),
			RegistrationOptions:   []events.EventRegistrationOption{{RegType: events.BY_TEAM, Price: money.New(1000, "USD")}},
			Version:               1,
			Phase:                 events.EventPhaseQualifying,
		}
	}

	t.Run("writes when event not finalized", func(t *testing.T) {
		resetTable(ctx)
		event := newOpenEvent()
		require.NoError(t, db.CreateEvent(ctx, event))
		game := testGame(event.ID, 1, games.GamePhaseQualifying, 1, 1)
		require.NoError(t, db.CreateGames(ctx, event.ID, 1, []games.Game{game}))

		game.Status = games.GameStatusCancelled
		game.Version++
		require.NoError(t, db.UpdateGameChecked(ctx, event.ID, game))

		got, err := db.GetGameByNumber(ctx, event.ID, game.GameNo)
		require.NoError(t, err)
		assert.Equal(t, games.GameStatusCancelled, got.Status)

		updatedEvent, err := db.GetEvent(ctx, event.ID)
		require.NoError(t, err)
		assert.Equal(t, event.Version+1, updatedEvent.Version, "result writes bump the event epoch")
	})

	t.Run("refuses when event finalized", func(t *testing.T) {
		resetTable(ctx)
		event := newOpenEvent()
		require.NoError(t, db.CreateEvent(ctx, event))
		game := testGame(event.ID, 1, games.GamePhaseQualifying, 1, 1)
		require.NoError(t, db.CreateGames(ctx, event.ID, 1, []games.Game{game}))

		// Finalize after the schedule exists: the schedule write barrier now
		// also refuses to seed rows into a finalized event.
		event.Phase = events.EventPhaseFinalized
		event.Version++
		require.NoError(t, db.UpdateEvent(ctx, event))

		game.Status = games.GameStatusCancelled
		game.Version++
		err := db.UpdateGameChecked(ctx, event.ID, game)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_EVENT_FINALIZED, gameErr.Reason)
	})

	t.Run("version conflict surfaces as a conflict", func(t *testing.T) {
		resetTable(ctx)
		event := newOpenEvent()
		require.NoError(t, db.CreateEvent(ctx, event))
		game := testGame(event.ID, 1, games.GamePhaseQualifying, 1, 1)
		require.NoError(t, db.CreateGames(ctx, event.ID, 1, []games.Game{game}))

		game.Status = games.GameStatusCancelled
		game.Version = 99
		err := db.UpdateGameChecked(ctx, event.ID, game)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)
	})
}

// TestUpdateGameCheckedRejectsRegeneratedSlot pins the identity guard on
// result writes. A generate that replaces an unplayed row writes a NEW game at
// the same (phase, round, seq) key with a fresh gameNo and Version 1, so a
// result read before the replace also sees Version 1 and the version condition
// alone would pass by accident. The GameNo condition makes that stale write a
// plain version conflict instead of a silent revert of the regenerated
// pairing (and a resurrection of the deleted gameNo).
func TestUpdateGameCheckedRejectsRegeneratedSlot(t *testing.T) {
	ctx := context.Background()

	// regeneratedSlot is the reviewer's interleaving, faithful to the handler
	// order: create the original row, count it in LastGameNo, read it for a
	// result, then run Begin -> delete -> reserve -> create with a new gameNo
	// at the same slot.
	regeneratedSlot := func(t *testing.T, eventID uuid.UUID) (stale games.Game, a, b, c, d uuid.UUID) {
		t.Helper()
		require.NoError(t, db.CreateEvent(ctx, testGameEvent(eventID, events.EventPhaseQualifying)))

		a, b, c, d = uuid.New(), uuid.New(), uuid.New(), uuid.New()
		oldGame := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
		oldGame.SideA, oldGame.SideB = games.Side{TeamID: &a}, games.Side{TeamID: &b}
		require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{oldGame}))

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		_, err = db.ReserveGameNumbers(ctx, eventID, event.Version, 1)
		require.NoError(t, err)

		stale, err = db.GetGameByNumber(ctx, eventID, 1)
		require.NoError(t, err)

		event, err = db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		epoch, err := db.BeginScheduleWrite(ctx, eventID, event.Version)
		require.NoError(t, err)
		require.NoError(t, db.DeleteGames(ctx, eventID, epoch, []int{1}))
		epoch, err = db.ReserveGameNumbers(ctx, eventID, epoch, 2)
		require.NoError(t, err)
		newGame := testGame(eventID, 2, games.GamePhaseQualifying, 1, 1)
		newGame.SideA, newGame.SideB = games.Side{TeamID: &c}, games.Side{TeamID: &d}
		require.NoError(t, db.CreateGames(ctx, eventID, epoch, []games.Game{newGame}))

		// The regeneration really did land at the stale read's slot.
		regenerated, err := db.GetGameByNumber(ctx, eventID, 2)
		require.NoError(t, err)
		require.Equal(t, stale.Round, regenerated.Round)
		require.Equal(t, stale.Seq, regenerated.Seq)
		return stale, a, b, c, d
	}

	cases := []struct {
		name       string
		writeStale bool
		wantStatus games.GameStatus
	}{
		{name: "a result read before the replace is rejected", writeStale: true, wantStatus: games.GameStatusScheduled},
		{name: "a result write to the current row succeeds", writeStale: false, wantStatus: games.GameStatusCompleted},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetTable(ctx)
			eventID := uuid.New()
			stale, a, b, c, d := regeneratedSlot(t, eventID)

			toWrite := stale
			if !tc.writeStale {
				// Re-read the row that now occupies the slot: the legitimate
				// writer's view.
				var err error
				toWrite, err = db.GetGameByNumber(ctx, eventID, 2)
				require.NoError(t, err)
			}
			toWrite.Status = games.GameStatusCompleted
			toWrite.ScoreA, toWrite.ScoreB = ptrInt(10), ptrInt(5)
			toWrite.Version++

			err := db.UpdateGameChecked(ctx, eventID, toWrite)
			if tc.writeStale {
				require.Error(t, err)
				var gameErr *games.Error
				require.ErrorAs(t, err, &gameErr)
				assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)
			} else {
				require.NoError(t, err)
			}

			// The regenerated row survives with its own identity and pairing.
			current, err := db.GetGameByNumber(ctx, eventID, 2)
			require.NoError(t, err)
			assert.Equal(t, 2, current.GameNo)
			assert.Equal(t, games.GamePhaseQualifying, current.Phase)
			assert.Equal(t, 1, current.Round)
			assert.Equal(t, 1, current.Seq)
			assert.Equal(t, c, *current.SideA.TeamID)
			assert.Equal(t, d, *current.SideB.TeamID)
			assert.Equal(t, tc.wantStatus, current.Status)
			if tc.wantStatus == games.GameStatusCompleted {
				assert.Equal(t, ptrInt(10), current.ScoreA)
				assert.Equal(t, ptrInt(5), current.ScoreB)
			}

			// The deleted gameNo is not resurrected by the stale write, and
			// the slot still holds exactly one row.
			_, err = db.GetGameByNumber(ctx, eventID, 1)
			require.Error(t, err)
			var gameErr *games.Error
			require.ErrorAs(t, err, &gameErr)
			assert.Equal(t, games.REASON_GAME_DOES_NOT_EXIST, gameErr.Reason)

			all, err := db.ListGamesForEvent(ctx, eventID)
			require.NoError(t, err)
			require.Len(t, all, 1, "the slot must not hold the old game as well")
			assert.NotEqual(t, a, *all[0].SideA.TeamID, "the old pairing must not win")
			assert.NotEqual(t, b, *all[0].SideB.TeamID, "the old pairing must not win")

			event, err := db.GetEvent(ctx, eventID)
			require.NoError(t, err)
			assert.Equal(t, 2, event.LastGameNo)
		})
	}
}

func TestBeginScheduleWrite(t *testing.T) {
	ctx := context.Background()

	t.Run("bumps the event version and the schedule generation", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

		epoch, err := db.BeginScheduleWrite(ctx, eventID, 1)
		require.NoError(t, err)
		assert.Equal(t, 2, epoch, "the grant returns the new event version")

		got, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Equal(t, 2, got.Version, "the grant invalidates stale schedule writers")
		assert.Equal(t, 1, got.ScheduleGeneration)

		epoch, err = db.BeginScheduleWrite(ctx, eventID, epoch)
		require.NoError(t, err)
		assert.Equal(t, 3, epoch)
		got, err = db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Equal(t, 2, got.ScheduleGeneration)
	})

	t.Run("a stale version is a conflict", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

		_, err := db.BeginScheduleWrite(ctx, eventID, 99)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)
	})

	t.Run("finalized events are refused", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseFinalized)

		_, err := db.BeginScheduleWrite(ctx, eventID, 1)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)
	})
}

func TestReplaceBracket(t *testing.T) {
	ctx := context.Background()

	bracket := func(eventID uuid.UUID, firstGameNo int, seedIDs []uuid.UUID) []games.Game {
		generated, err := games.GenerateSingleElimination(eventID, seedIDs)
		require.NoError(t, err)
		for i := range generated {
			generated[i].GameNo = firstGameNo + i
		}
		return generated
	}
	snapshot := func(eventID uuid.UUID, version int, teams []uuid.UUID) games.BracketSnapshot {
		qualifying := make([]games.TeamStanding, 0, len(teams))
		seeds := make([]games.BracketSeed, 0, len(teams))
		for i, teamID := range teams {
			qualifying = append(qualifying, games.TeamStanding{
				TeamRecord:     games.TeamRecord{TeamID: teamID, TeamName: uuid.NewString()},
				QualifyingRank: i + 1,
			})
			seeds = append(seeds, games.BracketSeed{TeamID: teamID, Seed: i + 1, QualifyingRank: i + 1})
		}
		return games.BracketSnapshot{EventID: eventID, Version: version, Qualifying: qualifying, Seeds: seeds}
	}

	t.Run("commits phase, version, high-water mark, snapshot, and rows", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

		teams := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
		gamesToWrite := bracket(eventID, 1, teams)
		lastGameNo := gamesToWrite[len(gamesToWrite)-1].GameNo
		require.NoError(t, db.ReplaceBracket(ctx, eventID, 1, events.EventPhaseQualifying, snapshot(eventID, 2, teams), lastGameNo, gamesToWrite))

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Equal(t, events.EventPhasePlayoffs, event.Phase)
		assert.Equal(t, 2, event.Version)
		assert.Equal(t, lastGameNo, event.LastGameNo)

		storedSnapshot, ok, err := db.GetBracketSnapshot(ctx, eventID)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, 2, storedSnapshot.Version)
		assert.Len(t, storedSnapshot.Qualifying, 4)
		assert.Len(t, storedSnapshot.Seeds, 4)

		stored, err := db.ListGamesForEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Len(t, stored, len(gamesToWrite))
		for _, g := range stored {
			assert.Equal(t, games.GamePhasePlayoff, g.Phase)
		}
	})

	t.Run("regeneration replaces rows and snapshot", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

		first := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
		firstBracket := bracket(eventID, 1, first)
		require.NoError(t, db.ReplaceBracket(ctx, eventID, 1, events.EventPhaseQualifying,
			snapshot(eventID, 2, first), firstBracket[len(firstBracket)-1].GameNo, firstBracket))

		second := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
		secondBracket := bracket(eventID, 10, second)
		require.NoError(t, db.ReplaceBracket(ctx, eventID, 2, events.EventPhasePlayoffs,
			snapshot(eventID, 3, second), secondBracket[len(secondBracket)-1].GameNo, secondBracket))

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Equal(t, events.EventPhasePlayoffs, event.Phase)
		assert.Equal(t, 3, event.Version)
		assert.Equal(t, secondBracket[len(secondBracket)-1].GameNo, event.LastGameNo)

		storedSnapshot, ok, err := db.GetBracketSnapshot(ctx, eventID)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Len(t, storedSnapshot.Seeds, 3, "the snapshot is replaced, not appended")

		stored, err := db.ListGamesForEvent(ctx, eventID)
		require.NoError(t, err)
		require.Len(t, stored, len(secondBracket), "the previous bracket rows are removed in the same transaction")
		for _, g := range stored {
			assert.GreaterOrEqual(t, g.GameNo, 10)
		}
	})

	t.Run("a stale version is a conflict", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

		teams := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
		generated := bracket(eventID, 1, teams)
		err := db.ReplaceBracket(ctx, eventID, 99, events.EventPhaseQualifying,
			snapshot(eventID, 100, teams), generated[len(generated)-1].GameNo, generated)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Equal(t, events.EventPhaseQualifying, event.Phase)
	})

	t.Run("a phase mismatch is a conflict", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

		teams := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
		generated := bracket(eventID, 1, teams)
		err := db.ReplaceBracket(ctx, eventID, 1, events.EventPhasePlayoffs,
			snapshot(eventID, 2, teams), generated[len(generated)-1].GameNo, generated)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)
	})

	t.Run("qualifying writes are locked after the bracket commit", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

		teams := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
		generated := bracket(eventID, 1, teams)
		require.NoError(t, db.ReplaceBracket(ctx, eventID, 1, events.EventPhaseQualifying,
			snapshot(eventID, 2, teams), generated[len(generated)-1].GameNo, generated))

		_, err := db.BeginScheduleWrite(ctx, eventID, 2)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_QUALIFYING_LOCKED, gameErr.Reason)
	})

	t.Run("playoff schedule edits remain allowed after the commit", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

		teams := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
		generated := bracket(eventID, 1, teams)
		require.NoError(t, db.ReplaceBracket(ctx, eventID, 1, events.EventPhaseQualifying,
			snapshot(eventID, 2, teams), generated[len(generated)-1].GameNo, generated))

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		stored, err := db.GetGameByNumber(ctx, eventID, generated[1].GameNo)
		require.NoError(t, err)
		require.Equal(t, games.GameStatusScheduled, stored.Status)
		edited := stored
		notes := "court 2"
		edited.Notes = &notes
		edited.Version++
		require.NoError(t, db.UpdateGameScheduleChecked(ctx, eventID, event.Version, stored, edited))
	})
}

func TestReserveGameNumbers(t *testing.T) {
	ctx := context.Background()

	t.Run("advances the high-water mark and the version", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

		epoch, err := db.ReserveGameNumbers(ctx, eventID, 1, 120)
		require.NoError(t, err)
		assert.Equal(t, 2, epoch)

		got, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Equal(t, 120, got.LastGameNo)

		// Re-reserving the same value is allowed (monotone, not strictly).
		_, err = db.ReserveGameNumbers(ctx, eventID, 2, 120)
		require.NoError(t, err)
		got, err = db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Equal(t, 120, got.LastGameNo)
	})

	t.Run("never moves backwards", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		_, err := db.ReserveGameNumbers(ctx, eventID, 1, 50)
		require.NoError(t, err)

		_, err = db.ReserveGameNumbers(ctx, eventID, 2, 40)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)
	})
}

func TestCreateScheduledGameIsAtomic(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)
	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	first := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
	require.NoError(t, db.CreateScheduledGame(ctx, eventID, 1, first))

	// A second writer that minted from the same stale read (gameNo 1) loses
	// the Version condition instead of minting a duplicate.
	stale := testGame(eventID, 1, games.GamePhaseQualifying, 1, 2)
	err := db.CreateScheduledGame(ctx, eventID, 1, stale)
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)

	got, err := db.ListGamesForEvent(ctx, eventID)
	require.NoError(t, err)
	require.Len(t, got, 1, "a refused create must write nothing")

	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, 2, event.Version)
	assert.Equal(t, 1, event.LastGameNo)

	second := testGame(eventID, event.LastGameNo+1, games.GamePhaseQualifying, 1, 2)
	require.NoError(t, db.CreateScheduledGame(ctx, eventID, event.Version, second))

	event, err = db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, 2, event.LastGameNo)
}

func TestScheduledGameNumbersAreNotRecycledAfterDelete(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)
	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	first := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
	require.NoError(t, db.CreateScheduledGame(ctx, eventID, 1, first))

	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	require.NoError(t, db.DeleteScheduledGame(ctx, eventID, event.Version, first))

	event, err = db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, 1, event.LastGameNo, "deleting the row keeps the high-water mark")

	second := testGame(eventID, event.LastGameNo+1, games.GamePhaseQualifying, 1, 1)
	require.NoError(t, db.CreateScheduledGame(ctx, eventID, event.Version, second))

	got, err := db.GetGameByNumber(ctx, eventID, 2)
	require.NoError(t, err)
	assert.Equal(t, 2, got.GameNo, "the deleted number 1 is not reissued")
}

func TestDeleteScheduledGameRefusesResults(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)
	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	game := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{game}))

	game.Status = games.GameStatusCompleted
	game.ScoreA, game.ScoreB = ptrInt(10), ptrInt(5)
	game.Version = 2
	require.NoError(t, db.UpdateGameChecked(ctx, eventID, game))

	err := db.DeleteScheduledGame(ctx, eventID, 1, game)
	require.Error(t, err, "a result row is never deletable")
	got, err := db.GetGameByNumber(ctx, eventID, 1)
	require.NoError(t, err)
	assert.Equal(t, games.GameStatusCompleted, got.Status)
}

func TestDeleteGamesRefusesAProtectedResultAtChunkScale(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)
	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	// 120 rows means the delete spans two transactions (99 + 21). The result
	// sits in the second chunk; the pre-delete read refuses the whole set
	// before any chunk runs, so nothing is destroyed.
	var batch []games.Game
	var gameNos []int
	for i := 0; i < 120; i++ {
		g := testGame(eventID, i+1, games.GamePhaseQualifying, i/10+1, i%10+1)
		batch = append(batch, g)
		gameNos = append(gameNos, g.GameNo)
	}
	require.NoError(t, db.CreateGames(ctx, eventID, 1, batch))

	protected := batch[110]
	protected.Status = games.GameStatusCompleted
	protected.ScoreA, protected.ScoreB = ptrInt(10), ptrInt(5)
	protected.Version = 2
	require.NoError(t, db.UpdateGameChecked(ctx, eventID, protected))

	// The result write bumped the event epoch from the CreateGames version.
	err := db.DeleteGames(ctx, eventID, 2, gameNos)
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)

	got, err := db.ListGamesForEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Len(t, got, 120, "a refused delete set destroys nothing")

	// Recovery: the unplayed leftovers are sweepable; the result stays.
	var unplayed []int
	for _, g := range batch {
		if g.GameNo != protected.GameNo {
			unplayed = append(unplayed, g.GameNo)
		}
	}
	require.NoError(t, db.DeleteGames(ctx, eventID, 2, unplayed))
	got, err = db.ListGamesForEvent(ctx, eventID)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, protected.GameNo, got[0].GameNo)
	assert.Equal(t, games.GameStatusCompleted, got[0].Status)
}

func TestCreateGamesRefusesAResultSlot(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)
	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	a, b := uuid.New(), uuid.New()
	completed := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
	completed.Status = games.GameStatusCompleted
	completed.SideA, completed.SideB = games.Side{TeamID: &a}, games.Side{TeamID: &b}
	completed.ScoreA, completed.ScoreB = ptrInt(10), ptrInt(5)
	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{completed}))

	overwrite := testGame(eventID, 2, games.GamePhaseQualifying, 1, 1)
	err := db.CreateGames(ctx, eventID, 1, []games.Game{overwrite})
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_SLOT_OCCUPIED, gameErr.Reason)

	got, err := db.GetGameByNumber(ctx, eventID, 1)
	require.NoError(t, err)
	assert.Equal(t, games.GameStatusCompleted, got.Status, "the result is preserved")
}

func TestUpdateGameScheduleCheckedMovesChangedPosition(t *testing.T) {
	ctx := context.Background()

	t.Run("round and seq edits rewrite the sort key without duplicating", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
		game := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
		game.SideA, game.SideB = games.Side{TeamID: &a}, games.Side{TeamID: &b}
		require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{game}))

		moved := game
		moved.Round, moved.Seq = 2, 1
		moved.SideA, moved.SideB = games.Side{TeamID: &c}, games.Side{TeamID: &d}
		moved.Version++
		require.NoError(t, db.UpdateGameScheduleChecked(ctx, eventID, 1, game, moved))

		got, err := db.ListGamesForEvent(ctx, eventID)
		require.NoError(t, err)
		require.Len(t, got, 1, "the old row must be removed by the same transaction")
		assert.Equal(t, 2, got[0].Round)
		assert.Equal(t, 1, got[0].Seq)
		assert.Equal(t, game.GameNo, got[0].GameNo)
		assert.Equal(t, c, *got[0].SideA.TeamID)

		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		assert.Equal(t, 2, event.Version, "the edit grants a new schedule epoch")
	})

	t.Run("moving onto an occupied position is a slot conflict", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		moving := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
		occupant := testGame(eventID, 2, games.GamePhaseQualifying, 1, 2)
		require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{moving, occupant}))

		moved := moving
		moved.Seq = 2
		moved.Version++
		err := db.UpdateGameScheduleChecked(ctx, eventID, 1, moving, moved)
		require.Error(t, err)
		var gameErr *games.Error
		require.ErrorAs(t, err, &gameErr)
		assert.Equal(t, games.REASON_SLOT_OCCUPIED, gameErr.Reason)

		got, err := db.ListGamesForEvent(ctx, eventID)
		require.NoError(t, err)
		require.Len(t, got, 2, "a refused move must change nothing")
	})
}

func TestUpdateGameFormatChecked(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)
	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	game := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{game}))

	// A completed game proves format metadata is independent of results.
	completed := game
	completed.Status = games.GameStatusCompleted
	completed.ScoreA, completed.ScoreB = ptrInt(10), ptrInt(2)
	completed.Version = 2
	require.NoError(t, db.UpdateGameChecked(ctx, eventID, completed))

	stored, err := db.GetGameByNumber(ctx, eventID, 1)
	require.NoError(t, err)
	before, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)

	targetScore, timeLimit := 7, 1200
	notes := "Higher score wins when time expires"
	stored.MatchFormat = &games.MatchFormat{
		TargetScore:      &targetScore,
		TimeLimitSeconds: &timeLimit,
		Notes:            &notes,
	}
	stored.Version++
	require.NoError(t, db.UpdateGameFormatChecked(ctx, eventID, before.Version, stored))

	got, err := db.GetGameByNumber(ctx, eventID, 1)
	require.NoError(t, err)
	assert.Equal(t, games.GameStatusCompleted, got.Status)
	require.NotNil(t, got.MatchFormat)
	assert.Equal(t, targetScore, *got.MatchFormat.TargetScore)
	assert.Equal(t, timeLimit, *got.MatchFormat.TimeLimitSeconds)
	assert.Equal(t, notes, *got.MatchFormat.Notes)
	assert.Equal(t, stored.Version, got.Version)

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, before.Version+1, after.Version, "format writes bump the event version atomically")

	// A stale event version loses the conditional write.
	err = db.UpdateGameFormatChecked(ctx, eventID, before.Version, stored)
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)

	// A qualifying row cannot be formatted once the event is in PLAYOFFS.
	shifted, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	shifted.Phase = events.EventPhasePlayoffs
	shifted.Version++
	require.NoError(t, db.UpdateEvent(ctx, shifted))

	blocked := got
	blocked.Version++
	err = db.UpdateGameFormatChecked(ctx, eventID, shifted.Version, blocked)
	require.Error(t, err)
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_QUALIFYING_LOCKED, gameErr.Reason)

	// Finalization closes the format path as well.
	finalized, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	finalized.Phase = events.EventPhaseFinalized
	finalized.Version++
	require.NoError(t, db.UpdateEvent(ctx, finalized))

	next := got
	next.Version++
	err = db.UpdateGameFormatChecked(ctx, eventID, finalized.Version, next)
	require.Error(t, err)
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_EVENT_FINALIZED, gameErr.Reason)
}

func TestUpdateGameFormatCheckedRequiresPlayoffPhase(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)
	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	game := testGame(eventID, 1, games.GamePhasePlayoff, 1, 1)
	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{game}))

	stored, err := db.GetGameByNumber(ctx, eventID, 1)
	require.NoError(t, err)
	stored.Version++
	err = db.UpdateGameFormatChecked(ctx, eventID, 1, stored)
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)

	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	event.Phase = events.EventPhasePlayoffs
	event.Version++
	require.NoError(t, db.UpdateEvent(ctx, event))

	notes := "bracket rule"
	stored.MatchFormat = &games.MatchFormat{Notes: &notes}
	require.NoError(t, db.UpdateGameFormatChecked(ctx, eventID, event.Version, stored))
	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, event.Version+1, after.Version)
}

func TestUpdateGameScheduleCheckedRejectsPlayedRow(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)
	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	game := testGame(eventID, 1, games.GamePhaseQualifying, 1, 1)
	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{game}))

	completed := game
	completed.Status = games.GameStatusCompleted
	completed.ScoreA, completed.ScoreB = ptrInt(10), ptrInt(5)
	completed.Version = 2
	require.NoError(t, db.UpdateGameChecked(ctx, eventID, completed))

	stored, err := db.GetGameByNumber(ctx, eventID, 1)
	require.NoError(t, err)
	require.Equal(t, games.GameStatusCompleted, stored.Status)

	// A caller that lies about the stored status still fails the row's
	// structural Status=SCHEDULED condition.
	fakeStored := stored
	fakeStored.Status = games.GameStatusScheduled
	fakeStored.ScoreA, fakeStored.ScoreB = nil, nil
	fakeStored.ForfeitSide = nil
	notes := "must not land"
	updated := fakeStored
	updated.Notes = &notes
	updated.Version = fakeStored.Version + 1

	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	err = db.UpdateGameScheduleChecked(ctx, eventID, event.Version, fakeStored, updated)
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_VERSION_CONFLICT, gameErr.Reason)

	got, err := db.GetGameByNumber(ctx, eventID, 1)
	require.NoError(t, err)
	assert.Equal(t, games.GameStatusCompleted, got.Status)
	assert.Nil(t, got.Notes)
}

func TestUpdateGameScheduleCheckedPlayoffMetadataOnly(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)
	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)

	game := testGame(eventID, 1, games.GamePhasePlayoff, 1, 1)
	require.NoError(t, db.CreateGames(ctx, eventID, 1, []games.Game{game}))

	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	event.Phase = events.EventPhasePlayoffs
	event.Version++
	require.NoError(t, db.UpdateEvent(ctx, event))

	stored, err := db.GetGameByNumber(ctx, eventID, 1)
	require.NoError(t, err)
	originalSide := *stored.SideA.TeamID

	// Even a caller that supplies rebuilt sides cannot reach them: the
	// PLAYOFF persistence path updates metadata only.
	rebuiltTeam := uuid.New()
	fakeStored := stored
	fakeStored.SideA = games.Side{TeamID: &rebuiltTeam}
	notes := "court 3"
	start := time.Now().UTC().Truncate(time.Second)
	updated := fakeStored
	updated.Notes = &notes
	updated.StartTime = &start
	updated.Version = fakeStored.Version + 1
	require.NoError(t, db.UpdateGameScheduleChecked(ctx, eventID, event.Version, fakeStored, updated))

	got, err := db.GetGameByNumber(ctx, eventID, 1)
	require.NoError(t, err)
	require.NotNil(t, got.SideA.TeamID)
	assert.Equal(t, originalSide, *got.SideA.TeamID, "the narrow update leaves server-owned sides untouched")
	require.NotNil(t, got.Notes)
	assert.Equal(t, notes, *got.Notes)
	require.NotNil(t, got.StartTime)
	assert.WithinDuration(t, start, *got.StartTime, time.Second)
	assert.Equal(t, stored.Version+1, got.Version)

	// Moving a bracket row is rejected before any write.
	moved := got
	moved.Round++
	moved.Version++
	err = db.UpdateGameScheduleChecked(ctx, eventID, event.Version, got, moved)
	require.Error(t, err)
	var gameErr *games.Error
	require.ErrorAs(t, err, &gameErr)
	assert.Equal(t, games.REASON_INVALID_SCHEDULE, gameErr.Reason)

	unchanged, err := db.GetGameByNumber(ctx, eventID, 1)
	require.NoError(t, err)
	assert.Equal(t, got.Version, unchanged.Version)
}
