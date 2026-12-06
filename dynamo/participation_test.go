package dynamo

import (
	"context"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/Rhymond/go-money"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testParticipation(eventID, teamID uuid.UUID) (teams.Participation, teams.TeamHistory) {
	participation := teams.Participation{
		EventID:           eventID,
		TeamID:            teamID,
		Status:            teams.ParticipationStatusConfirmed,
		RosterSnapshot:    []uuid.UUID{},
		RosterSizeAtEvent: 0,
		Version:           1,
	}
	history := teams.TeamHistory{
		TeamID:    teamID,
		EventID:   eventID,
		EventName: "Seed Cup",
		EventDate: time.Now().UTC().Truncate(time.Second),
		Status:    teams.ParticipationStatusConfirmed,
		Version:   1,
	}
	return participation, history
}

func participationEventVersion(t *testing.T, ctx context.Context, eventID uuid.UUID) int {
	t.Helper()
	event, err := db.GetEvent(ctx, eventID)
	if err != nil {
		event = events.Event{
			ID:                    eventID,
			Name:                  "Participation Event",
			TimeZone:              time.UTC,
			StartTime:             time.Now().UTC(),
			EndTime:               time.Now().Add(time.Hour).UTC(),
			RegistrationCloseTime: time.Now().Add(-time.Hour).UTC(),
			RegistrationOptions:   []events.EventRegistrationOption{{RegType: events.BY_TEAM, Price: money.New(1000, "USD")}},
			Version:               1,
			Phase:                 events.EventPhaseQualifying,
		}
		require.NoError(t, db.CreateEvent(ctx, event))
	}
	return event.Version
}

func seedParticipation(t *testing.T, ctx context.Context, participation teams.Participation, history teams.TeamHistory) {
	t.Helper()
	version := participationEventVersion(t, ctx, participation.EventID)
	require.NoError(t, db.SeedParticipation(ctx, participation, history, version))
}

func removeParticipation(t *testing.T, ctx context.Context, eventID, teamID uuid.UUID) {
	t.Helper()
	require.NoError(t, db.RemoveParticipation(ctx, eventID, teamID, participationEventVersion(t, ctx, eventID)))
}

func TestSeedAndGetParticipation(t *testing.T) {
	ctx := context.Background()

	t.Run("round trip writes participation and history", func(t *testing.T) {
		resetTable(ctx)
		eventID, teamID := uuid.New(), uuid.New()
		participation, history := testParticipation(eventID, teamID)
		seedParticipation(t, ctx, participation, history)

		got, err := db.GetParticipation(ctx, eventID, teamID)
		require.NoError(t, err)
		assert.Equal(t, eventID, got.EventID)
		assert.Equal(t, teamID, got.TeamID)
		assert.Equal(t, teams.ParticipationStatusConfirmed, got.Status)
		assert.Empty(t, got.RosterSnapshot)
		assert.Equal(t, 0, got.RosterSizeAtEvent)
		assert.Equal(t, 1, got.Version)

		key, err := attributevalue.MarshalMap(map[string]any{
			"PK": teamHistoryPK(teamID),
			"SK": teamHistorySK(eventID),
		})
		require.NoError(t, err)
		out, err := dynamoClient.GetItem(ctx, &dynamodb.GetItemInput{
			TableName: aws.String(tableName),
			Key:       key,
		})
		require.NoError(t, err)
		require.NotEmpty(t, out.Item, "team-history row written in the same transaction")
	})

	t.Run("second seed conflicts", func(t *testing.T) {
		resetTable(ctx)
		eventID, teamID := uuid.New(), uuid.New()
		participation, history := testParticipation(eventID, teamID)
		seedParticipation(t, ctx, participation, history)

		err := db.SeedParticipation(ctx, participation, history, participationEventVersion(t, ctx, eventID))
		require.Error(t, err)
		var teamErr *teams.Error
		require.ErrorAs(t, err, &teamErr)
		assert.Equal(t, teams.REASON_PARTICIPATION_ALREADY_EXISTS, teamErr.Reason)
	})

	t.Run("seed bumps the event version and rejects a stale version", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		participation, history := testParticipation(eventID, uuid.New())
		seedParticipation(t, ctx, participation, history)
		assert.Equal(t, 2, participationEventVersion(t, ctx, eventID))

		stale, staleHistory := testParticipation(eventID, uuid.New())
		err := db.SeedParticipation(ctx, stale, staleHistory, 1)
		require.Error(t, err)
		var teamErr *teams.Error
		require.ErrorAs(t, err, &teamErr)
		assert.Equal(t, teams.REASON_VERSION_CONFLICT, teamErr.Reason)
	})

	t.Run("get missing returns not-exist", func(t *testing.T) {
		resetTable(ctx)
		_, err := db.GetParticipation(ctx, uuid.New(), uuid.New())
		require.Error(t, err)
		var teamErr *teams.Error
		require.ErrorAs(t, err, &teamErr)
		assert.Equal(t, teams.REASON_PARTICIPATION_DOES_NOT_EXIST, teamErr.Reason)
	})

	t.Run("seeded rows carry no GSI attributes", func(t *testing.T) {
		resetTable(ctx)
		eventID, teamID := uuid.New(), uuid.New()
		participation, history := testParticipation(eventID, teamID)
		seedParticipation(t, ctx, participation, history)

		for _, key := range []map[string]any{
			{"PK": participationPK(eventID), "SK": participationSK(teamID)},
			{"PK": teamHistoryPK(teamID), "SK": teamHistorySK(eventID)},
		} {
			marshaled, err := attributevalue.MarshalMap(key)
			require.NoError(t, err)
			out, err := dynamoClient.GetItem(ctx, &dynamodb.GetItemInput{
				TableName: aws.String(tableName),
				Key:       marshaled,
			})
			require.NoError(t, err)
			require.NotEmpty(t, out.Item)
			for _, attr := range []string{"GSI1PK", "GSI1SK"} {
				_, present := out.Item[attr]
				assert.False(t, present, "seeded row must not carry %s", attr)
			}
		}
	})
}

func TestListParticipationsForEvent(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID, otherEventID := uuid.New(), uuid.New()
	teamA, teamB := uuid.New(), uuid.New()
	partA, histA := testParticipation(eventID, teamA)
	partB, histB := testParticipation(eventID, teamB)
	partB.Status = teams.ParticipationStatusWithdrawn
	other, otherHist := testParticipation(otherEventID, teamA)
	seedParticipation(t, ctx, partA, histA)
	seedParticipation(t, ctx, partB, histB)
	seedParticipation(t, ctx, other, otherHist)

	got, err := db.ListParticipationsForEvent(ctx, eventID)
	require.NoError(t, err)
	require.Len(t, got, 2)
}

func TestRemoveParticipation(t *testing.T) {
	ctx := context.Background()

	itemExists := func(key map[string]any) bool {
		marshaled, err := attributevalue.MarshalMap(key)
		require.NoError(t, err)
		out, err := dynamoClient.GetItem(ctx, &dynamodb.GetItemInput{
			TableName: aws.String(tableName),
			Key:       marshaled,
		})
		require.NoError(t, err)
		return len(out.Item) > 0
	}

	t.Run("removes participation and team history only for the target event", func(t *testing.T) {
		resetTable(ctx)
		eventID, otherEventID := uuid.New(), uuid.New()
		teamA, teamB := uuid.New(), uuid.New()
		partA, histA := testParticipation(eventID, teamA)
		partB, histB := testParticipation(eventID, teamB)
		other, otherHist := testParticipation(otherEventID, teamA)
		seedParticipation(t, ctx, partA, histA)
		seedParticipation(t, ctx, partB, histB)
		seedParticipation(t, ctx, other, otherHist)

		removeParticipation(t, ctx, eventID, teamA)

		assert.False(t, itemExists(map[string]any{"PK": participationPK(eventID), "SK": participationSK(teamA)}))
		assert.False(t, itemExists(map[string]any{"PK": teamHistoryPK(teamA), "SK": teamHistorySK(eventID)}))
		assert.True(t, itemExists(map[string]any{"PK": participationPK(eventID), "SK": participationSK(teamB)}))
		assert.True(t, itemExists(map[string]any{"PK": teamHistoryPK(teamB), "SK": teamHistorySK(eventID)}))
		assert.True(t, itemExists(map[string]any{"PK": participationPK(otherEventID), "SK": participationSK(teamA)}))
		assert.True(t, itemExists(map[string]any{"PK": teamHistoryPK(teamA), "SK": teamHistorySK(otherEventID)}))
	})

	t.Run("remove bumps the event version and rejects a stale version", func(t *testing.T) {
		resetTable(ctx)
		eventID, teamID := uuid.New(), uuid.New()
		participation, history := testParticipation(eventID, teamID)
		seedParticipation(t, ctx, participation, history)

		err := db.RemoveParticipation(ctx, eventID, teamID, 1)
		require.Error(t, err)
		var teamErr *teams.Error
		require.ErrorAs(t, err, &teamErr)
		assert.Equal(t, teams.REASON_VERSION_CONFLICT, teamErr.Reason)

		require.NoError(t, db.RemoveParticipation(ctx, eventID, teamID, 2))
		assert.Equal(t, 3, participationEventVersion(t, ctx, eventID))
	})

	t.Run("missing participation is not-exist", func(t *testing.T) {
		resetTable(ctx)
		err := db.RemoveParticipation(ctx, uuid.New(), uuid.New(), 1)
		require.Error(t, err)
		var teamErr *teams.Error
		require.ErrorAs(t, err, &teamErr)
		assert.Equal(t, teams.REASON_PARTICIPATION_DOES_NOT_EXIST, teamErr.Reason)
	})

	t.Run("succeeds when the legacy history row is missing", func(t *testing.T) {
		resetTable(ctx)
		eventID, teamID := uuid.New(), uuid.New()
		participation, history := testParticipation(eventID, teamID)
		seedParticipation(t, ctx, participation, history)

		historyKey, err := attributevalue.MarshalMap(map[string]any{
			"PK": teamHistoryPK(teamID),
			"SK": teamHistorySK(eventID),
		})
		require.NoError(t, err)
		_, err = dynamoClient.DeleteItem(ctx, &dynamodb.DeleteItemInput{
			TableName: aws.String(tableName),
			Key:       historyKey,
		})
		require.NoError(t, err)

		removeParticipation(t, ctx, eventID, teamID)
		assert.False(t, itemExists(map[string]any{"PK": participationPK(eventID), "SK": participationSK(teamID)}))
	})
}

func TestParticipationLockedAfterBracketCommit(t *testing.T) {
	ctx := context.Background()

	t.Run("seed is refused after a bracket commit", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		event := testGameEvent(eventID, events.EventPhaseQualifying)
		event.Phase = events.EventPhasePlayoffs
		require.NoError(t, db.CreateEvent(ctx, event))

		participation, history := testParticipation(eventID, uuid.New())
		err := db.SeedParticipation(ctx, participation, history, event.Version)
		require.Error(t, err)
		var teamErr *teams.Error
		require.ErrorAs(t, err, &teamErr)
		assert.Equal(t, teams.REASON_QUALIFYING_LOCKED, teamErr.Reason)
	})

	t.Run("remove is refused after a bracket commit", func(t *testing.T) {
		resetTable(ctx)
		eventID := uuid.New()
		event := testGameEvent(eventID, events.EventPhaseQualifying)
		require.NoError(t, db.CreateEvent(ctx, event))

		participation, history := testParticipation(eventID, uuid.New())
		seedParticipation(t, ctx, participation, history)

		stored, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)
		stored.Phase = events.EventPhasePlayoffs
		stored.Version++
		require.NoError(t, db.UpdateEvent(ctx, stored))

		err = db.RemoveParticipation(ctx, eventID, participation.TeamID, stored.Version)
		require.Error(t, err)
		var teamErr *teams.Error
		require.ErrorAs(t, err, &teamErr)
		assert.Equal(t, teams.REASON_QUALIFYING_LOCKED, teamErr.Reason)
	})
}
