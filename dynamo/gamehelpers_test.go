package dynamo

import (
	"context"
	"testing"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// createActiveGames stages a complete qualifying revision and commits it. It
// is the test-only shorthand for the production Begin -> Stage -> Commit
// protocol. PLAYOFF rows are written directly because they live outside the
// revision namespace and are normally created by ReplaceBracket.
func createActiveGames(t *testing.T, ctx context.Context, eventID uuid.UUID, list []games.Game) events.Event {
	t.Helper()

	var qualifying, playoff []games.Game
	for _, game := range list {
		if game.Phase == games.GamePhaseQualifying {
			qualifying = append(qualifying, game)
		} else {
			playoff = append(playoff, game)
		}
	}

	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)

	if len(qualifying) > 0 {
		pending := games.PendingQualifyingWrite{
			JobID:         uuid.New(),
			BaseRevision:  event.ActiveQualifyingRevision,
			NewRevision:   event.Version + 1,
			NewLastGameNo: lastGameNoOf(qualifying, event.LastGameNo),
		}
		require.NoError(t, db.BeginQualifyingWrite(ctx, eventID, event.Version, pending))
		require.NoError(t, db.StageQualifyingGames(ctx, eventID, pending, qualifying))
		require.NoError(t, db.CommitQualifyingWrite(ctx, eventID, pending))
		event, err = db.GetEvent(ctx, eventID)
		require.NoError(t, err)
	}

	if len(playoff) > 0 {
		putGameRows(t, ctx, playoff...)
		if high := lastGameNoOf(playoff, event.LastGameNo); high > event.LastGameNo {
			event.LastGameNo = high
			event.Version++
			require.NoError(t, db.UpdateEvent(ctx, event))
			event, err = db.GetEvent(ctx, eventID)
			require.NoError(t, err)
		}
	}

	return event
}

func lastGameNoOf(list []games.Game, previous int) int {
	last := previous
	for _, game := range list {
		if game.GameNo > last {
			last = game.GameNo
		}
	}
	return last
}

// putGameRows writes rows without protocol conditions. Test setup only.
func putGameRows(t *testing.T, ctx context.Context, list ...games.Game) {
	t.Helper()
	for _, game := range list {
		item, err := attributevalue.MarshalMap(newGameDynamo(game))
		require.NoError(t, err)
		_, err = dynamoClient.PutItem(ctx, &dynamodb.PutItemInput{
			TableName: aws.String(tableName),
			Item:      item,
		})
		require.NoError(t, err)
	}
}

// beginPending starts a generation that the caller can stage manually.
func beginPending(t *testing.T, ctx context.Context, eventID uuid.UUID, newLastGameNo int) (events.Event, games.PendingQualifyingWrite) {
	t.Helper()
	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	pending := games.PendingQualifyingWrite{
		JobID:         uuid.New(),
		BaseRevision:  event.ActiveQualifyingRevision,
		NewRevision:   event.Version + 1,
		NewLastGameNo: newLastGameNo,
	}
	require.NoError(t, db.BeginQualifyingWrite(ctx, eventID, event.Version, pending))
	event, err = db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	return event, pending
}
