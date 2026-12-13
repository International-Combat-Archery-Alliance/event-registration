package dynamo

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func circuitStandingsFixture(eventID uuid.UUID, teamIDs []uuid.UUID) games.FinalStandings {
	standings := games.FinalStandings{EventID: eventID}
	for i, teamID := range teamIDs {
		entry := games.FinalTeamStanding{
			TeamID:         teamID,
			TeamName:       "Circuit Team " + teamID.String(),
			QualifyingRank: i + 1,
			GP:             1,
			Wins:           1,
			PF:             10,
			PA:             5,
			Net:            5,
		}
		if i == len(teamIDs)-1 {
			entry.DNS = true
		} else {
			placement := i + 1
			entry.Placement = &placement
		}
		standings.Entries = append(standings.Entries, entry)
	}
	return standings
}

func queryTeamEventResults(t *testing.T, ctx context.Context, circuitID uuid.UUID) []circuits.TeamEventResult {
	t.Helper()

	keyCond := expression.Key("PK").Equal(expression.Value(circuitPK(circuitID))).
		And(expression.Key("SK").BeginsWith(eventEntityName + "#"))
	expr, err := expression.NewBuilder().WithKeyCondition(keyCond).Build()
	require.NoError(t, err)

	out, err := dynamoClient.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(tableName),
		KeyConditionExpression:    expr.KeyCondition(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
	})
	require.NoError(t, err)

	var items []teamEventResultDynamo
	require.NoError(t, attributevalue.UnmarshalListOfMaps(out.Items, &items))
	results := make([]circuits.TeamEventResult, 0, len(items))
	for _, item := range items {
		result, err := teamEventResultFromDynamo(item)
		require.NoError(t, err)
		results = append(results, result)
	}
	return results
}

func TestFinalizeCircuitEventWritesTeamEventResults(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	circuit := testCircuit("Finalize Circuit", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	require.NoError(t, db.CreateCircuit(ctx, circuit))

	eventID := uuid.New()
	teamIDs := make([]uuid.UUID, 24)
	override := make(circuits.PointsPerPosition, len(teamIDs))
	for i := range teamIDs {
		teamIDs[i] = uuid.New()
		override[i+1] = (i + 1) * 10
	}
	event := testCircuitEvent(eventID, circuit.ID, time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))
	event.Phase = events.EventPhaseQualifying
	event.CircuitPointsOverride = &override
	require.NoError(t, db.CreateEvent(ctx, event))

	standings := circuitStandingsFixture(eventID, teamIDs)
	results, err := circuits.TeamEventResultsForEvent(ctx, db, event.CircuitID, event.CircuitPointsOverride, eventID, standings)
	require.NoError(t, err)
	require.Len(t, results, len(teamIDs))

	stored, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	finalized := stored
	finalized.Phase = events.EventPhaseFinalized
	finalized.Version = stored.Version + 1
	require.NoError(t, db.FinalizeEvent(ctx, finalized, stored.Version, stored.Phase, standings, results))

	persisted := queryTeamEventResults(t, ctx, circuit.ID)
	require.Len(t, persisted, len(teamIDs))
	byTeam := make(map[uuid.UUID]circuits.TeamEventResult, len(persisted))
	for _, result := range persisted {
		byTeam[result.TeamID] = result
	}
	for _, want := range results {
		got, ok := byTeam[want.TeamID]
		require.True(t, ok, "missing result for team %s", want.TeamID)
		assert.Equal(t, want, got)
	}

	dnsResult := byTeam[teamIDs[len(teamIDs)-1]]
	assert.Nil(t, dnsResult.Placement)
	assert.Equal(t, 0, dnsResult.Points)
	assert.Equal(t, circuits.PointsSourceDefault, dnsResult.PointsSource)
	assert.Contains(t, dnsResult.FrozenTeamName, teamIDs[len(teamIDs)-1].String())
}

func TestFinalizeWithZeroResultsWritesOnlyEventAndSnapshot(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)

	standings := games.FinalStandings{EventID: eventID}
	finalized := event
	finalized.Phase = events.EventPhaseFinalized
	finalized.Version = event.Version + 1
	require.NoError(t, db.FinalizeEvent(ctx, finalized, event.Version, event.Phase, standings, nil))

	keyCond := expression.Key("PK").Equal(expression.Value(eventPK(eventID)))
	expr, err := expression.NewBuilder().WithKeyCondition(keyCond).Build()
	require.NoError(t, err)
	out, err := dynamoClient.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(tableName),
		KeyConditionExpression:    expr.KeyCondition(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
	})
	require.NoError(t, err)
	assert.Len(t, out.Items, 2, "zero-result finalize writes only the event and its snapshot")

	err = db.FinalizeEvent(ctx, finalized, event.Version, event.Phase, standings, nil)
	require.Error(t, err)
	var eventErr *events.Error
	require.ErrorAs(t, err, &eventErr)
	assert.Equal(t, events.REASON_VERSION_CONFLICT, eventErr.Reason)

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, events.EventPhaseFinalized, after.Phase)
	assert.Equal(t, event.Version+1, after.Version)
}

func TestTeamEventResultsForEventIsDeterministic(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	circuit := testCircuit("Deterministic Circuit", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	require.NoError(t, db.CreateCircuit(ctx, circuit))

	eventID := uuid.New()
	standings := circuitStandingsFixture(eventID, []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()})

	first, err := circuits.TeamEventResultsForEvent(ctx, db, &circuit.ID, nil, eventID, standings)
	require.NoError(t, err)
	second, err := circuits.TeamEventResultsForEvent(ctx, db, &circuit.ID, nil, eventID, standings)
	require.NoError(t, err)
	assert.True(t, reflect.DeepEqual(first, second), "the same standings and circuit produce identical results")
}

func TestFinalizeRefusesResultsOverTheTransactionBudget(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)

	circuitID := uuid.New()
	results := make([]circuits.TeamEventResult, 89)
	for i := range results {
		results[i] = circuits.TeamEventResult{
			CircuitID:    circuitID,
			EventID:      eventID,
			TeamID:       uuid.New(),
			Placement:    ptrInt(i + 1),
			Points:       i + 1,
			PointsSource: circuits.PointsSourceDefault,
		}
	}

	standings := games.FinalStandings{EventID: eventID}
	finalized := event
	finalized.Phase = events.EventPhaseFinalized
	finalized.Version = event.Version + 1
	err = db.FinalizeEvent(ctx, finalized, event.Version, event.Phase, standings, results)
	require.Error(t, err)
	var eventErr *events.Error
	require.ErrorAs(t, err, &eventErr)
	assert.Equal(t, events.REASON_FINALIZE_PRECONDITION, eventErr.Reason)
	assert.Contains(t, eventErr.Message, circuitID.String())
	assert.Contains(t, eventErr.Message, "90")

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, events.EventPhaseQualifying, after.Phase)
	_, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	assert.False(t, ok, "a refused finalize writes no snapshot")
}

func TestFinalizeNonCircuitEventWritesNoResults(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	require.Nil(t, event.CircuitID)

	standings := games.FinalStandings{EventID: eventID}
	finalized := event
	finalized.Phase = events.EventPhaseFinalized
	finalized.Version = event.Version + 1
	require.NoError(t, db.FinalizeEvent(ctx, finalized, event.Version, event.Phase, standings, nil))

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Equal(t, events.EventPhaseFinalized, after.Phase)
	_, ok, err := db.GetFinalStandings(ctx, eventID, circuits.Strong)
	require.NoError(t, err)
	assert.True(t, ok)
}
