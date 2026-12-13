package dynamo

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	circuitsSpikeCircuitEntity = "CIRCUIT"
	circuitsSpikeTeamCount     = 24
	circuitsSpikeDefaultPoints = "DEFAULT"
	circuitsSpikeOverride      = "OVERRIDE"
)

type circuitsSpikeCircuitItem struct {
	PK            string
	SK            string
	GSI1PK        string
	GSI1SK        string
	ID            string
	Name          string
	Status        string
	DefaultPoints map[string]int
	Version       int
}

type circuitsSpikeMembershipItem struct {
	PK             string
	SK             string
	GSI1PK         string
	GSI1SK         string
	CircuitID      string
	EventID        string
	OrderIndex     int
	PointsOverride map[string]int `dynamodbav:",omitempty"`
}

type circuitsSpikeContributionItem struct {
	PK             string
	SK             string
	GSI1PK         string
	GSI1SK         string
	CircuitID      string
	EventID        string
	TeamID         string
	FrozenTeamName string
	Placement      *int `dynamodbav:",omitempty"`
	Points         int
	PointsSource   string
}

type circuitsSpikeCircuitFixture struct {
	ID             uuid.UUID
	Name           string
	DefaultPoints  map[string]int
	PointsOverride map[string]int
}

func circuitsSpikeCircuitPK(id uuid.UUID) string {
	return fmt.Sprintf("%s#%s", circuitsSpikeCircuitEntity, id)
}

func circuitsSpikeContributionSK(eventID, teamID uuid.UUID) string {
	return fmt.Sprintf("EVENT#%s#TEAM#%s", eventID, teamID)
}

func circuitsSpikeCircuits() []circuitsSpikeCircuitFixture {
	return []circuitsSpikeCircuitFixture{
		{
			ID:            uuid.New(),
			Name:          "Kingdom Cup",
			DefaultPoints: circuitsSpikePointsTable(),
		},
		{
			ID:             uuid.New(),
			Name:           "Border Wars",
			DefaultPoints:  circuitsSpikePointsTable(),
			PointsOverride: map[string]int{"1": 150},
		},
	}
}

func circuitsSpikePointsTable() map[string]int {
	points := make(map[string]int, circuitsSpikeTeamCount)
	for placement := 1; placement < circuitsSpikeTeamCount; placement++ {
		points[strconv.Itoa(placement)] = 101 - placement*3
	}
	return points
}

func (f circuitsSpikeCircuitFixture) master() circuitsSpikeCircuitItem {
	return circuitsSpikeCircuitItem{
		PK:            circuitsSpikeCircuitPK(f.ID),
		SK:            circuitsSpikeCircuitPK(f.ID),
		GSI1PK:        circuitsSpikeCircuitEntity,
		GSI1SK:        fmt.Sprintf("%s#2026-05-01#%s", circuitsSpikeCircuitEntity, f.ID),
		ID:            f.ID.String(),
		Name:          f.Name,
		Status:        "OPEN",
		DefaultPoints: f.DefaultPoints,
		Version:       1,
	}
}

func (f circuitsSpikeCircuitFixture) membership(eventID uuid.UUID, orderIndex int) circuitsSpikeMembershipItem {
	return circuitsSpikeMembershipItem{
		PK:             circuitsSpikeCircuitPK(f.ID),
		SK:             "EVENT#" + eventID.String(),
		GSI1PK:         "EVENT#" + eventID.String(),
		GSI1SK:         "CIRCUIT#" + f.ID.String(),
		CircuitID:      f.ID.String(),
		EventID:        eventID.String(),
		OrderIndex:     orderIndex,
		PointsOverride: f.PointsOverride,
	}
}

// contributions mirrors the planned finalize derivation: placement and points
// are a pure function of the frozen snapshot and the circuit's points config.
func (f circuitsSpikeCircuitFixture) contributions(eventID uuid.UUID, standings finalStandingsDynamo) []circuitsSpikeContributionItem {
	items := make([]circuitsSpikeContributionItem, 0, len(standings.Entries))
	for _, entry := range standings.Entries {
		placement := 0
		if entry.Placement != nil {
			placement = *entry.Placement
		}
		key := strconv.Itoa(placement)
		points, source := f.DefaultPoints[key], circuitsSpikeDefaultPoints
		if override, ok := f.PointsOverride[key]; ok {
			points, source = override, circuitsSpikeOverride
		}
		items = append(items, circuitsSpikeContributionItem{
			PK:             circuitsSpikeCircuitPK(f.ID),
			SK:             fmt.Sprintf("EVENT#%s#TEAM#%s", eventID, entry.TeamID),
			GSI1PK:         "TEAM#" + entry.TeamID,
			GSI1SK:         fmt.Sprintf("CIRCUIT#%s#EVENT#%s", f.ID, eventID),
			CircuitID:      f.ID.String(),
			EventID:        eventID.String(),
			TeamID:         entry.TeamID,
			FrozenTeamName: entry.TeamName,
			Placement:      entry.Placement,
			Points:         points,
			PointsSource:   source,
		})
	}
	return items
}

func circuitsSpikeStandings(eventID uuid.UUID) games.FinalStandings {
	entries := make([]games.FinalTeamStanding, 0, circuitsSpikeTeamCount)
	for i := range circuitsSpikeTeamCount {
		entry := games.FinalTeamStanding{
			TeamID:         uuid.New(),
			TeamName:       fmt.Sprintf("Spike Team %02d", i+1),
			QualifyingRank: i + 1,
			GP:             5,
			Wins:           circuitsSpikeTeamCount - i,
			Losses:         i,
			PF:             100 - i,
			PA:             50 + i,
			Net:            50 - 2*i,
		}
		if i == circuitsSpikeTeamCount-1 {
			entry.DNS = true
		} else {
			placement := i + 1
			entry.Placement = &placement
		}
		entries = append(entries, entry)
	}
	return games.FinalStandings{EventID: eventID, Entries: entries}
}

func putCircuitsSpikeItem(t *testing.T, ctx context.Context, item any) {
	t.Helper()

	marshaled, err := attributevalue.MarshalMap(item)
	require.NoError(t, err)
	_, err = dynamoClient.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(db.tableName),
		Item:      marshaled,
	})
	require.NoError(t, err)
}

func circuitsSpikeMarshaledJSON(t *testing.T, items []circuitsSpikeContributionItem) []byte {
	t.Helper()

	marshaled := make([]map[string]types.AttributeValue, 0, len(items))
	for _, item := range items {
		m, err := attributevalue.MarshalMap(item)
		require.NoError(t, err)
		marshaled = append(marshaled, m)
	}
	out, err := json.Marshal(marshaled)
	require.NoError(t, err)
	return out
}

func TestCircuitsSpikeFinalizeTransactionSizing(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)

	standings := circuitsSpikeStandings(eventID)
	standingsItem, err := attributevalue.MarshalMap(newFinalStandingsDynamo(standings))
	require.NoError(t, err)

	circuits := circuitsSpikeCircuits()
	var contributions []circuitsSpikeContributionItem
	for orderIndex, circuit := range circuits {
		putCircuitsSpikeItem(t, ctx, circuit.master())
		putCircuitsSpikeItem(t, ctx, circuit.membership(eventID, orderIndex))
		contributions = append(contributions, circuit.contributions(eventID, newFinalStandingsDynamo(standings))...)
	}
	require.Len(t, contributions, len(circuits)*circuitsSpikeTeamCount)

	finalized := event
	finalized.Phase = events.EventPhaseFinalized
	finalized.Version = event.Version + 1
	require.NoError(t, events.ValidateFinalizeCommit(finalized, event.Version, events.EventPhaseQualifying, standings))
	eventItem, err := attributevalue.MarshalMap(newEventDynamo(finalized))
	require.NoError(t, err)

	eventCondition := exprMustBuild(expression.NewBuilder().WithCondition(
		expression.Name("Version").Equal(expression.Value(event.Version)).
			And(expression.Name("Phase").Equal(expression.Value(string(events.EventPhaseQualifying)))),
	))
	snapshotCondition := exprMustBuild(expression.NewBuilder().WithCondition(
		expression.Name("PK").AttributeNotExists(),
	))

	transactItems := []types.TransactWriteItem{
		{
			Put: &types.Put{
				TableName:                 aws.String(db.tableName),
				Item:                      eventItem,
				ConditionExpression:       eventCondition.Condition(),
				ExpressionAttributeNames:  eventCondition.Names(),
				ExpressionAttributeValues: eventCondition.Values(),
			},
		},
		{
			Put: &types.Put{
				TableName:                 aws.String(db.tableName),
				Item:                      standingsItem,
				ConditionExpression:       snapshotCondition.Condition(),
				ExpressionAttributeNames:  snapshotCondition.Names(),
				ExpressionAttributeValues: snapshotCondition.Values(),
			},
		},
	}
	for _, contribution := range contributions {
		item, err := attributevalue.MarshalMap(contribution)
		require.NoError(t, err)
		transactItems = append(transactItems, types.TransactWriteItem{
			Put: &types.Put{
				TableName: aws.String(db.tableName),
				Item:      item,
			},
		})
	}

	const expectedActions = 2 + 2*circuitsSpikeTeamCount
	assert.Equal(t, 50, expectedActions)
	require.Len(t, transactItems, expectedActions)
	assert.Less(t, len(transactItems), 100, "DynamoDB TransactWriteItems caps a transaction at 100 actions")

	start := time.Now()
	_, err = dynamoClient.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: transactItems,
	})
	elapsed := time.Since(start)
	require.NoError(t, err)
	t.Logf("finalize transaction: %d actions (%d circuits x %d teams + 2), wall time %s",
		len(transactItems), len(circuits), circuitsSpikeTeamCount, elapsed)
	assert.Less(t, elapsed, 10*time.Second, "the transaction alone must stay far below the 10s Lambda envelope")

	written, ok, err := db.GetFinalStandings(ctx, eventID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, written.Entries, circuitsSpikeTeamCount)

	t.Run("every contribution row round-trips", func(t *testing.T) {
		for _, want := range contributions {
			resp, err := dynamoClient.GetItem(ctx, &dynamodb.GetItemInput{
				TableName:      aws.String(db.tableName),
				ConsistentRead: aws.Bool(true),
				Key: map[string]types.AttributeValue{
					"PK": &types.AttributeValueMemberS{Value: want.PK},
					"SK": &types.AttributeValueMemberS{Value: want.SK},
				},
			})
			require.NoError(t, err)
			require.NotEmpty(t, resp.Item)

			var got circuitsSpikeContributionItem
			require.NoError(t, attributevalue.UnmarshalMap(resp.Item, &got))
			assert.Equal(t, want, got)
		}
	})
}

func TestCircuitsSpikeIdempotency(t *testing.T) {
	ctx := context.Background()

	t.Run("non-circuit finalize writes only the event and snapshot rows", func(t *testing.T) {
		resetTable(ctx)

		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)

		standings := finalStandingsFixture(eventID, uuid.New(), uuid.New())
		finalized := event
		finalized.Phase = events.EventPhaseFinalized
		finalized.Version = event.Version + 1
		require.NoError(t, db.FinalizeEvent(ctx, finalized, event.Version, events.EventPhaseQualifying, standings))

		partition, err := dynamoClient.Query(ctx, &dynamodb.QueryInput{
			TableName:              aws.String(db.tableName),
			KeyConditionExpression: aws.String("PK = :pk"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":pk": &types.AttributeValueMemberS{Value: eventPK(eventID)},
			},
		})
		require.NoError(t, err)
		require.Len(t, partition.Items, 2)

		var sks []string
		for _, item := range partition.Items {
			sk, ok := item["SK"].(*types.AttributeValueMemberS)
			require.True(t, ok)
			sks = append(sks, sk.Value)
		}
		assert.ElementsMatch(t, []string{eventSK(eventID), finalStandingsSK}, sks)

		// The table was just recreated, so a table-wide count is the explicit
		// proof that no contribution row was written anywhere.
		table, err := dynamoClient.Scan(ctx, &dynamodb.ScanInput{TableName: aws.String(db.tableName)})
		require.NoError(t, err)
		require.Len(t, table.Items, 2)
	})

	t.Run("retry after success is rejected by the attribute_not_exists guard", func(t *testing.T) {
		resetTable(ctx)

		eventID := uuid.New()
		seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
		event, err := db.GetEvent(ctx, eventID)
		require.NoError(t, err)

		standings := finalStandingsFixture(eventID, uuid.New(), uuid.New())
		finalized := event
		finalized.Phase = events.EventPhaseFinalized
		finalized.Version = event.Version + 1
		require.NoError(t, db.FinalizeEvent(ctx, finalized, event.Version, events.EventPhaseQualifying, standings))

		snapshotItem, err := attributevalue.MarshalMap(newFinalStandingsDynamo(standings))
		require.NoError(t, err)
		snapshotCondition := exprMustBuild(expression.NewBuilder().WithCondition(
			expression.Name("PK").AttributeNotExists(),
		))

		_, err = dynamoClient.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
			TransactItems: []types.TransactWriteItem{
				{
					Put: &types.Put{
						TableName:                 aws.String(db.tableName),
						Item:                      snapshotItem,
						ConditionExpression:       snapshotCondition.Condition(),
						ExpressionAttributeNames:  snapshotCondition.Names(),
						ExpressionAttributeValues: snapshotCondition.Values(),
					},
				},
			},
		})
		var canceled *types.TransactionCanceledException
		require.ErrorAs(t, err, &canceled)
		require.NotEmpty(t, canceled.CancellationReasons)
		require.NotNil(t, canceled.CancellationReasons[0].Code)
		assert.Equal(t, "ConditionalCheckFailed", *canceled.CancellationReasons[0].Code)

		after, ok, err := db.GetFinalStandings(ctx, eventID)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, standings, after, "the rejected retry leaves the snapshot untouched")
	})

	t.Run("contribution derivation is deterministic", func(t *testing.T) {
		eventID := uuid.New()
		standings := newFinalStandingsDynamo(circuitsSpikeStandings(eventID))

		for _, circuit := range circuitsSpikeCircuits() {
			t.Run(circuit.Name, func(t *testing.T) {
				first := circuit.contributions(eventID, standings)
				second := circuit.contributions(eventID, standings)
				require.Len(t, first, circuitsSpikeTeamCount)
				assert.Equal(t, circuitsSpikeMarshaledJSON(t, first), circuitsSpikeMarshaledJSON(t, second))
			})
		}
	})
}

func TestCircuitsSpikeGSIReverseMembershipAndIsolation(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	teamID := uuid.New()
	require.NoError(t, db.CreateEvent(ctx, testGameEvent(eventID, events.EventPhaseQualifying)))
	require.NoError(t, db.CreateTeam(ctx, teams.Team{
		ID:        teamID,
		Version:   1,
		Name:      "Spike Archers",
		HomeCity:  "Test City",
		Status:    teams.TeamStatusActive,
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}))

	circuits := circuitsSpikeCircuits()
	for orderIndex, circuit := range circuits {
		putCircuitsSpikeItem(t, ctx, circuit.master())
		putCircuitsSpikeItem(t, ctx, circuit.membership(eventID, orderIndex))
	}
	putCircuitsSpikeItem(t, ctx, circuitsSpikeContributionItem{
		PK:             circuitsSpikeCircuitPK(circuits[0].ID),
		SK:             circuitsSpikeContributionSK(eventID, teamID),
		GSI1PK:         "TEAM#" + teamID.String(),
		GSI1SK:         fmt.Sprintf("CIRCUIT#%s#EVENT#%s", circuits[0].ID, eventID),
		CircuitID:      circuits[0].ID.String(),
		EventID:        eventID.String(),
		TeamID:         teamID.String(),
		FrozenTeamName: "Spike Archers",
		Placement:      ptrInt(1),
		Points:         150,
		PointsSource:   circuitsSpikeOverride,
	})

	t.Run("reverse membership query returns exactly the circuit memberships", func(t *testing.T) {
		result, err := dynamoClient.Query(ctx, &dynamodb.QueryInput{
			TableName:              aws.String(db.tableName),
			IndexName:              aws.String(gsi1),
			KeyConditionExpression: aws.String("GSI1PK = :pk"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":pk": &types.AttributeValueMemberS{Value: "EVENT#" + eventID.String()},
			},
		})
		require.NoError(t, err)

		var memberships []circuitsSpikeMembershipItem
		require.NoError(t, attributevalue.UnmarshalListOfMaps(result.Items, &memberships))
		require.Len(t, memberships, len(circuits))

		var gotCircuitIDs []string
		for _, membership := range memberships {
			gotCircuitIDs = append(gotCircuitIDs, membership.CircuitID)
			assert.Equal(t, eventID.String(), membership.EventID)
			assert.Equal(t, "CIRCUIT#"+membership.CircuitID, membership.GSI1SK)
		}
		assert.ElementsMatch(t,
			[]string{circuits[0].ID.String(), circuits[1].ID.String()},
			gotCircuitIDs)
	})

	t.Run("GetEvents returns only event masters", func(t *testing.T) {
		got, err := db.GetEvents(ctx, 10, nil)
		require.NoError(t, err)
		require.Len(t, got.Data, 1)
		assert.Equal(t, eventID, got.Data[0].ID)
	})

	t.Run("ListTeams returns only team masters", func(t *testing.T) {
		got, err := db.ListTeams(ctx, 10, nil)
		require.NoError(t, err)
		require.Len(t, got.Data, 1)
		assert.Equal(t, teamID, got.Data[0].ID)
	})
}
