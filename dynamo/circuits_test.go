package dynamo

import (
	"context"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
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

func TestCreateAndGetCircuit(t *testing.T) {
	ctx := context.Background()

	t.Run("round trip preserves every field", func(t *testing.T) {
		resetTable(ctx)
		circuit := testCircuit("New England Circuit", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
		require.NoError(t, db.CreateCircuit(ctx, circuit))

		got, err := db.GetCircuit(ctx, circuit.ID)
		require.NoError(t, err)
		assert.Equal(t, circuit.ID, got.ID)
		assert.Equal(t, circuit.Version, got.Version)
		assert.Equal(t, circuit.Name, got.Name)
		assert.Equal(t, circuit.Description, got.Description)
		assert.True(t, circuit.StartDate.Equal(got.StartDate))
		assert.True(t, circuit.EndDate.Equal(got.EndDate))
		assert.Equal(t, circuit.Status, got.Status)
		assert.Equal(t, circuit.DefaultPoints, got.DefaultPoints)
		assert.Empty(t, got.Members)
	})

	t.Run("get missing circuit returns not-exist", func(t *testing.T) {
		resetTable(ctx)
		_, err := db.GetCircuit(ctx, uuid.New())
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
	for _, circuit := range listed {
		assert.Empty(t, circuit.Members)
	}

	// Membership rows are not circuit masters.
	_, err = db.AddMemberEvent(ctx, early.ID, early.Version, circuits.MemberEvent{EventID: uuid.New()})
	require.NoError(t, err)
	listed, err = db.ListCircuits(ctx)
	require.NoError(t, err)
	assert.Len(t, listed, 3)
}

func TestUpdateCircuit(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	circuit := testCircuit("Original Circuit", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	require.NoError(t, db.CreateCircuit(ctx, circuit))

	eventID := uuid.New()
	_, err := db.AddMemberEvent(ctx, circuit.ID, circuit.Version, circuits.MemberEvent{EventID: eventID})
	require.NoError(t, err)

	current, err := db.GetCircuit(ctx, circuit.ID)
	require.NoError(t, err)

	updated := current
	updated.Name = "Updated Circuit"
	updated.Status = circuits.CircuitStatusActive
	updated.DefaultPoints = circuits.PointsPerPosition{1: 50, 2: 25}
	updated.Version = current.Version + 1
	saved, err := db.UpdateCircuit(ctx, updated, current.Version)
	require.NoError(t, err)
	assert.Equal(t, "Updated Circuit", saved.Name)
	assert.Equal(t, circuits.CircuitStatusActive, saved.Status)
	assert.Equal(t, circuits.PointsPerPosition{1: 50, 2: 25}, saved.DefaultPoints)

	got, err := db.GetCircuit(ctx, circuit.ID)
	require.NoError(t, err)
	assert.Equal(t, updated.Version, got.Version)
	require.Len(t, got.Members, 1)
	assert.Equal(t, eventID, got.Members[0].EventID)

	stale := got
	stale.Version = got.Version + 1
	_, err = db.UpdateCircuit(ctx, stale, current.Version)
	require.Error(t, err)
	var circuitErr *circuits.Error
	require.ErrorAs(t, err, &circuitErr)
	assert.Equal(t, circuits.REASON_VERSION_CONFLICT, circuitErr.Reason)
}

func TestCircuitMembership(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	circuit := testCircuit("Membership Circuit", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	require.NoError(t, db.CreateCircuit(ctx, circuit))

	firstEventID := uuid.New()
	secondEventID := uuid.New()

	withFirst, err := db.AddMemberEvent(ctx, circuit.ID, 1, circuits.MemberEvent{EventID: firstEventID})
	require.NoError(t, err)
	assert.Equal(t, 2, withFirst.Version)
	require.Len(t, withFirst.Members, 1)
	assert.Equal(t, firstEventID, withFirst.Members[0].EventID)
	assert.Equal(t, 0, withFirst.Members[0].OrderIndex)

	withSecond, err := db.AddMemberEvent(ctx, circuit.ID, withFirst.Version, circuits.MemberEvent{EventID: secondEventID, OrderIndex: 1})
	require.NoError(t, err)
	assert.Equal(t, 3, withSecond.Version)
	require.Len(t, withSecond.Members, 2)

	override := circuits.PointsPerPosition{1: 10}
	withUpdated, err := db.UpdateMemberEvent(ctx, circuit.ID, withSecond.Version, circuits.MemberEvent{
		EventID:        secondEventID,
		OrderIndex:     5,
		PointsOverride: &override,
	})
	require.NoError(t, err)
	assert.Equal(t, 4, withUpdated.Version)
	require.Len(t, withUpdated.Members, 2)
	assert.Equal(t, firstEventID, withUpdated.Members[0].EventID)
	assert.Equal(t, secondEventID, withUpdated.Members[1].EventID)
	assert.Equal(t, 5, withUpdated.Members[1].OrderIndex)
	require.NotNil(t, withUpdated.Members[1].PointsOverride)
	assert.Equal(t, override, *withUpdated.Members[1].PointsOverride)

	withRemoved, err := db.RemoveMemberEvent(ctx, circuit.ID, withUpdated.Version, firstEventID)
	require.NoError(t, err)
	assert.Equal(t, 5, withRemoved.Version)
	require.Len(t, withRemoved.Members, 1)
	assert.Equal(t, secondEventID, withRemoved.Members[0].EventID)

	t.Run("stale version is a conflict", func(t *testing.T) {
		_, err := db.AddMemberEvent(ctx, circuit.ID, 1, circuits.MemberEvent{EventID: uuid.New()})
		require.Error(t, err)
		var circuitErr *circuits.Error
		require.ErrorAs(t, err, &circuitErr)
		assert.Equal(t, circuits.REASON_VERSION_CONFLICT, circuitErr.Reason)
	})

	t.Run("duplicate member is rejected", func(t *testing.T) {
		current, err := db.GetCircuit(ctx, circuit.ID)
		require.NoError(t, err)
		_, err = db.AddMemberEvent(ctx, circuit.ID, current.Version, circuits.MemberEvent{EventID: secondEventID})
		require.Error(t, err)
		var circuitErr *circuits.Error
		require.ErrorAs(t, err, &circuitErr)
		assert.Equal(t, circuits.REASON_MEMBER_EVENT_ALREADY_EXISTS, circuitErr.Reason)
	})

	t.Run("updating a missing member is not found", func(t *testing.T) {
		current, err := db.GetCircuit(ctx, circuit.ID)
		require.NoError(t, err)
		_, err = db.UpdateMemberEvent(ctx, circuit.ID, current.Version, circuits.MemberEvent{EventID: uuid.New()})
		require.Error(t, err)
		var circuitErr *circuits.Error
		require.ErrorAs(t, err, &circuitErr)
		assert.Equal(t, circuits.REASON_MEMBER_EVENT_DOES_NOT_EXIST, circuitErr.Reason)
	})

	t.Run("removing a missing member is not found", func(t *testing.T) {
		current, err := db.GetCircuit(ctx, circuit.ID)
		require.NoError(t, err)
		_, err = db.RemoveMemberEvent(ctx, circuit.ID, current.Version, uuid.New())
		require.Error(t, err)
		var circuitErr *circuits.Error
		require.ErrorAs(t, err, &circuitErr)
		assert.Equal(t, circuits.REASON_MEMBER_EVENT_DOES_NOT_EXIST, circuitErr.Reason)
	})

	t.Run("membership write against a missing circuit is not found", func(t *testing.T) {
		_, err := db.AddMemberEvent(ctx, uuid.New(), 1, circuits.MemberEvent{EventID: uuid.New()})
		require.Error(t, err)
		var circuitErr *circuits.Error
		require.ErrorAs(t, err, &circuitErr)
		assert.Equal(t, circuits.REASON_CIRCUIT_DOES_NOT_EXIST, circuitErr.Reason)
	})
}

func TestCircuitRowsDoNotPolluteExistingListings(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	circuit := testCircuit("GSI Guard Circuit", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	require.NoError(t, db.CreateCircuit(ctx, circuit))

	eventID := uuid.New()
	teamID := uuid.New()
	_, err := db.AddMemberEvent(ctx, circuit.ID, circuit.Version, circuits.MemberEvent{EventID: eventID})
	require.NoError(t, err)

	contribution := circuits.TeamEventResult{
		CircuitID:      circuit.ID,
		EventID:        eventID,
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

	events, err := db.GetEvents(ctx, 10, nil)
	require.NoError(t, err)
	assert.Empty(t, events.Data)

	teamsPage, err := db.ListTeams(ctx, 10, nil)
	require.NoError(t, err)
	assert.Empty(t, teamsPage.Data)

	// The only row indexed under the event is its membership row.
	membershipRows := queryGSI1(t, ctx, membershipSK(eventID))
	require.Len(t, membershipRows, 1)
	var membership membershipDynamo
	require.NoError(t, attributevalue.UnmarshalMap(membershipRows[0], &membership))
	assert.Equal(t, eventID.String(), membership.EventID)
	assert.Equal(t, circuit.ID.String(), membership.CircuitID)

	// The only row indexed under the team is its contribution row.
	contributionRows := queryGSI1(t, ctx, teamPK(teamID))
	require.Len(t, contributionRows, 1)
	var stored teamEventResultDynamo
	require.NoError(t, attributevalue.UnmarshalMap(contributionRows[0], &stored))
	assert.Equal(t, "Alpha Archers", stored.FrozenTeamName)
	assert.Equal(t, 100, stored.Points)

	// The detail read loads memberships but not contributions.
	got, err := db.GetCircuit(ctx, circuit.ID)
	require.NoError(t, err)
	require.Len(t, got.Members, 1)
	assert.Equal(t, eventID, got.Members[0].EventID)
}

func queryGSI1(t *testing.T, ctx context.Context, gsi1pk string) []map[string]types.AttributeValue {
	t.Helper()
	expr, err := expression.NewBuilder().
		WithKeyCondition(expression.Key("GSI1PK").Equal(expression.Value(gsi1pk))).
		Build()
	require.NoError(t, err)

	out, err := dynamoClient.Query(ctx, &dynamodb.QueryInput{
		IndexName:                 aws.String(gsi1),
		TableName:                 aws.String(tableName),
		KeyConditionExpression:    expr.KeyCondition(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
	})
	require.NoError(t, err)
	return out.Items
}
