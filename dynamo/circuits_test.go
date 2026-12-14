package dynamo

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testCircuit(name string, startDate time.Time) circuits.Circuit {
	return circuits.Circuit{
		ID:            uuid.New(),
		Version:       1,
		Name:          name,
		Description:   "A test circuit.",
		StartDate:     startDate.UTC(),
		EndDate:       startDate.Add(30 * 24 * time.Hour).UTC(),
		Status:        circuits.CircuitStatusPlanned,
		DefaultPoints: circuits.PointsPerPosition{1: 100, 2: 80, 3: 60},
	}
}

func testCircuitEvent(eventID, circuitID uuid.UUID, startTime time.Time) events.Event {
	return events.Event{
		ID:                    eventID,
		Version:               1,
		Name:                  "Circuit Event",
		StartTime:             startTime,
		EndTime:               startTime.Add(time.Hour),
		RegistrationCloseTime: startTime.Add(-time.Hour),
		Phase:                 events.EventPhaseSetup,
		CircuitID:             &circuitID,
	}
}

func TestCreateAndGetCircuit(t *testing.T) {
	ctx := context.Background()

	t.Run("round trip preserves every field", func(t *testing.T) {
		resetTable(ctx)
		circuit := testCircuit("New England Circuit", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
		imageName := "new-england-circuit.jpg"
		circuit.ImageName = &imageName
		rulesDocLink := "https://docs.google.com/document/d/rules/view"
		circuit.RulesDocLink = &rulesDocLink
		require.NoError(t, db.CreateCircuit(ctx, circuit))

		got, err := db.GetCircuit(ctx, circuit.ID, circuits.Strong)
		require.NoError(t, err)
		assert.Equal(t, circuit.ID, got.ID)
		assert.Equal(t, circuit.Version, got.Version)
		assert.Equal(t, circuit.Name, got.Name)
		assert.Equal(t, circuit.Description, got.Description)
		assert.Equal(t, circuit.ImageName, got.ImageName)
		assert.Equal(t, circuit.RulesDocLink, got.RulesDocLink)
		assert.True(t, circuit.StartDate.Equal(got.StartDate))
		assert.True(t, circuit.EndDate.Equal(got.EndDate))
		assert.Equal(t, circuit.Status, got.Status)
		assert.Equal(t, circuit.DefaultPoints, got.DefaultPoints)
	})

	t.Run("get missing circuit returns not-exist", func(t *testing.T) {
		resetTable(ctx)
		_, err := db.GetCircuit(ctx, uuid.New(), circuits.Strong)
		require.Error(t, err)
		var circuitErr *circuits.Error
		require.ErrorAs(t, err, &circuitErr)
		assert.Equal(t, circuits.REASON_CIRCUIT_DOES_NOT_EXIST, circuitErr.Reason)
	})
}

func TestListCircuits(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	late := testCircuit("Late Circuit", time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	early := testCircuit("Early Circuit", time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	middle := testCircuit("Middle Circuit", time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	for _, circuit := range []circuits.Circuit{late, early, middle} {
		require.NoError(t, db.CreateCircuit(ctx, circuit))
	}

	listed, err := db.ListCircuits(ctx)
	require.NoError(t, err)
	require.Len(t, listed, 3)
	assert.Equal(t, "Early Circuit", listed[0].Name)
	assert.Equal(t, "Middle Circuit", listed[1].Name)
	assert.Equal(t, "Late Circuit", listed[2].Name)

	event := testCircuitEvent(uuid.New(), early.ID, time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))
	require.NoError(t, db.CreateEvent(ctx, event))

	listed, err = db.ListCircuits(ctx)
	require.NoError(t, err)
	assert.Len(t, listed, 3)
}

func TestUpdateCircuit(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	circuit := testCircuit("Original Circuit", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	require.NoError(t, db.CreateCircuit(ctx, circuit))

	current, err := db.GetCircuit(ctx, circuit.ID, circuits.Strong)
	require.NoError(t, err)

	updated := current
	updated.Name = "Updated Circuit"
	updated.Status = circuits.CircuitStatusActive
	updated.DefaultPoints = circuits.PointsPerPosition{1: 50, 2: 25}
	imageName := "updated-circuit.jpg"
	updated.ImageName = &imageName
	rulesDocLink := "https://docs.google.com/document/d/updated-rules/view"
	updated.RulesDocLink = &rulesDocLink
	updated.Version = current.Version + 1
	saved, err := db.UpdateCircuit(ctx, updated, current.Version)
	require.NoError(t, err)
	assert.Equal(t, "Updated Circuit", saved.Name)
	assert.Equal(t, circuits.CircuitStatusActive, saved.Status)
	assert.Equal(t, circuits.PointsPerPosition{1: 50, 2: 25}, saved.DefaultPoints)
	assert.Equal(t, &imageName, saved.ImageName)
	assert.Equal(t, &rulesDocLink, saved.RulesDocLink)

	got, err := db.GetCircuit(ctx, circuit.ID, circuits.Strong)
	require.NoError(t, err)
	assert.Equal(t, updated.Version, got.Version)
	assert.Equal(t, &imageName, got.ImageName)
	assert.Equal(t, &rulesDocLink, got.RulesDocLink)

	stale := got
	stale.Version = got.Version + 1
	_, err = db.UpdateCircuit(ctx, stale, current.Version)
	require.Error(t, err)
	var circuitErr *circuits.Error
	require.ErrorAs(t, err, &circuitErr)
	assert.Equal(t, circuits.REASON_VERSION_CONFLICT, circuitErr.Reason)
}

func TestCircuitRowsDoNotPolluteExistingListings(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	circuit := testCircuit("GSI Guard Circuit", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	require.NoError(t, db.CreateCircuit(ctx, circuit))

	startTime := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	event := testCircuitEvent(uuid.New(), circuit.ID, startTime)
	require.NoError(t, db.CreateEvent(ctx, event))

	teamID := uuid.New()
	contribution := circuits.TeamEventResult{
		CircuitID:      circuit.ID,
		EventID:        event.ID,
		TeamID:         teamID,
		FrozenTeamName: "Alpha Archers",
		Placement:      ptrInt(1),
		Points:         100,
		PointsSource:   circuits.PointsSourceDefault,
	}
	contributionItem, err := attributevalue.MarshalMap(newTeamEventResultDynamo(contribution))
	require.NoError(t, err)
	_, err = dynamoClient.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(tableName),
		Item:      contributionItem,
	})
	require.NoError(t, err)

	eventPage, err := db.GetEvents(ctx, 10, nil)
	require.NoError(t, err)
	require.Len(t, eventPage.Data, 1)
	assert.Equal(t, event.ID, eventPage.Data[0].ID)

	teamsPage, err := db.ListTeams(ctx, 10, nil)
	require.NoError(t, err)
	assert.Empty(t, teamsPage.Data)

	// GSI1 carries the event master under EVENT and the contribution under the
	// team; neither the circuit master nor the contribution is indexed as an
	// event.
	eventRows := queryIndex(t, ctx, gsi1, eventEntityName)
	require.Len(t, eventRows, 1)
	var storedEvent eventDynamo
	require.NoError(t, attributevalue.UnmarshalMap(eventRows[0], &storedEvent))
	assert.Equal(t, event.ID.String(), storedEvent.ID)
	assert.Equal(t, circuitPK(circuit.ID), storedEvent.GSI2PK)

	contributionRows := queryIndex(t, ctx, gsi1, teamPK(teamID))
	require.Len(t, contributionRows, 1)
	var storedContribution teamEventResultDynamo
	require.NoError(t, attributevalue.UnmarshalMap(contributionRows[0], &storedContribution))
	assert.Equal(t, "Alpha Archers", storedContribution.FrozenTeamName)
	assert.Equal(t, 100, storedContribution.Points)

	// GSI2 lists exactly the circuit's event.
	circuitEventRows := queryIndex(t, ctx, gsi2, circuitPK(circuit.ID))
	require.Len(t, circuitEventRows, 1)
	var circuitEvent eventDynamo
	require.NoError(t, attributevalue.UnmarshalMap(circuitEventRows[0], &circuitEvent))
	assert.Equal(t, eventPK(event.ID), circuitEvent.PK)
	assert.Equal(t, fmt.Sprintf("%s#%s#%s", eventEntityName, startTime.Format(time.RFC3339), event.ID), circuitEvent.GSI2SK)

	circuitEvents, err := db.ListEventsForCircuit(ctx, circuit.ID)
	require.NoError(t, err)
	require.Len(t, circuitEvents, 1)
	assert.Equal(t, event.ID, circuitEvents[0].ID)
	require.NotNil(t, circuitEvents[0].CircuitID)
	assert.Equal(t, circuit.ID, *circuitEvents[0].CircuitID)

	// The circuit detail reads the master only; member events are separate.
	got, err := db.GetCircuit(ctx, circuit.ID, circuits.Strong)
	require.NoError(t, err)
	assert.Equal(t, circuit.ID, got.ID)
}

func TestListTeamEventResults(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	circuit := testCircuit("Standings Circuit", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	require.NoError(t, db.CreateCircuit(ctx, circuit))

	eventID := uuid.New()
	placedTeamID := uuid.New()
	unplacedTeamID := uuid.New()
	rows := []circuits.TeamEventResult{
		{
			CircuitID:      circuit.ID,
			EventID:        eventID,
			TeamID:         placedTeamID,
			FrozenTeamName: "Placed Archers",
			Placement:      ptrInt(2),
			Points:         80,
			PointsSource:   circuits.PointsSourceDefault,
		},
		{
			CircuitID:      circuit.ID,
			EventID:        eventID,
			TeamID:         unplacedTeamID,
			FrozenTeamName: "Unplaced Archers",
			Placement:      nil,
			Points:         0,
			PointsSource:   circuits.PointsSourceOverride,
		},
	}
	for _, row := range rows {
		item, err := attributevalue.MarshalMap(newTeamEventResultDynamo(row))
		require.NoError(t, err)
		_, err = dynamoClient.PutItem(ctx, &dynamodb.PutItemInput{
			TableName: aws.String(tableName),
			Item:      item,
		})
		require.NoError(t, err)
	}

	results, err := db.ListTeamEventResults(ctx, circuit.ID, circuits.Strong)
	require.NoError(t, err)
	require.Len(t, results, 2)

	byTeam := make(map[uuid.UUID]circuits.TeamEventResult, len(results))
	for _, result := range results {
		byTeam[result.TeamID] = result
	}

	placed, ok := byTeam[placedTeamID]
	require.True(t, ok)
	assert.Equal(t, "Placed Archers", placed.FrozenTeamName)
	require.NotNil(t, placed.Placement)
	assert.Equal(t, 2, *placed.Placement)
	assert.Equal(t, 80, placed.Points)
	assert.Equal(t, circuits.PointsSourceDefault, placed.PointsSource)

	unplaced, ok := byTeam[unplacedTeamID]
	require.True(t, ok)
	assert.Equal(t, "Unplaced Archers", unplaced.FrozenTeamName)
	assert.Nil(t, unplaced.Placement)
	assert.Equal(t, 0, unplaced.Points)
	assert.Equal(t, circuits.PointsSourceOverride, unplaced.PointsSource)
}

func queryIndex(t *testing.T, ctx context.Context, indexName, partitionKey string) []map[string]types.AttributeValue {
	t.Helper()
	expr, err := expression.NewBuilder().
		WithKeyCondition(expression.Key(indexName + "PK").Equal(expression.Value(partitionKey))).
		Build()
	require.NoError(t, err)

	out, err := dynamoClient.Query(ctx, &dynamodb.QueryInput{
		IndexName:                 aws.String(indexName),
		TableName:                 aws.String(tableName),
		KeyConditionExpression:    expr.KeyCondition(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
	})
	require.NoError(t, err)
	return out.Items
}
