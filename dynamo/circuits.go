package dynamo

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"
)

var _ circuits.Repository = &DB{}

// CIRCUIT items (master and contribution rows) carry GSI attributes for the
// circuit list and team look-back access patterns.
type circuitDynamo struct {
	PK           string
	SK           string
	GSI1PK       string
	GSI1SK       string
	ID           string
	Version      int
	Name         string
	Description  string
	ImageName    *string
	RulesDocLink *string
	StartDate    time.Time
	EndDate      time.Time
	Status       string
	// DynamoDB map attribute keys are strings, so placement keys are stored
	// as decimal strings (see defaultPointsToDynamo/defaultPointsFromDynamo).
	DefaultPoints map[string]int
}

type teamEventResultDynamo struct {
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

const circuitEntityName = "CIRCUIT"

func circuitPK(id uuid.UUID) string {
	return fmt.Sprintf("%s#%s", circuitEntityName, id)
}

func circuitSK(id uuid.UUID) string {
	return fmt.Sprintf("%s#%s", circuitEntityName, id)
}

func teamEventResultSK(eventID, teamID uuid.UUID) string {
	return fmt.Sprintf("%s#%s#%s#%s", eventEntityName, eventID, teamEntityName, teamID)
}

func teamEventResultGSI1SK(circuitID, eventID uuid.UUID) string {
	return fmt.Sprintf("%s#%s#%s#%s", circuitEntityName, circuitID, eventEntityName, eventID)
}

func circuitKey(id uuid.UUID) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"PK": &types.AttributeValueMemberS{Value: circuitPK(id)},
		"SK": &types.AttributeValueMemberS{Value: circuitSK(id)},
	}
}

func newCircuitDynamo(circuit circuits.Circuit) circuitDynamo {
	return circuitDynamo{
		PK:            circuitPK(circuit.ID),
		SK:            circuitSK(circuit.ID),
		GSI1PK:        circuitEntityName,
		GSI1SK:        fmt.Sprintf("%s#%s#%s", circuitEntityName, circuit.StartDate.UTC().Format(time.RFC3339), circuit.ID),
		ID:            circuit.ID.String(),
		Version:       circuit.Version,
		Name:          circuit.Name,
		Description:   circuit.Description,
		ImageName:     circuit.ImageName,
		RulesDocLink:  circuit.RulesDocLink,
		StartDate:     circuit.StartDate.UTC(),
		EndDate:       circuit.EndDate.UTC(),
		Status:        string(circuit.Status),
		DefaultPoints: defaultPointsToDynamo(circuit.DefaultPoints),
	}
}

func circuitFromCircuitDynamo(item circuitDynamo) (circuits.Circuit, error) {
	id, err := uuid.Parse(item.ID)
	if err != nil {
		return circuits.Circuit{}, err
	}
	defaultPoints, err := defaultPointsFromDynamo(item.DefaultPoints)
	if err != nil {
		return circuits.Circuit{}, err
	}
	return circuits.Circuit{
		ID:            id,
		Version:       item.Version,
		Name:          item.Name,
		Description:   item.Description,
		ImageName:     item.ImageName,
		RulesDocLink:  item.RulesDocLink,
		StartDate:     item.StartDate,
		EndDate:       item.EndDate,
		Status:        circuits.CircuitStatus(item.Status),
		DefaultPoints: defaultPoints,
	}, nil
}

func newTeamEventResultDynamo(result circuits.TeamEventResult) teamEventResultDynamo {
	return teamEventResultDynamo{
		PK:             circuitPK(result.CircuitID),
		SK:             teamEventResultSK(result.EventID, result.TeamID),
		GSI1PK:         teamPK(result.TeamID),
		GSI1SK:         teamEventResultGSI1SK(result.CircuitID, result.EventID),
		CircuitID:      result.CircuitID.String(),
		EventID:        result.EventID.String(),
		TeamID:         result.TeamID.String(),
		FrozenTeamName: result.FrozenTeamName,
		Placement:      result.Placement,
		Points:         result.Points,
		PointsSource:   string(result.PointsSource),
	}
}

func teamEventResultFromDynamo(item teamEventResultDynamo) (circuits.TeamEventResult, error) {
	circuitID, err := uuid.Parse(item.CircuitID)
	if err != nil {
		return circuits.TeamEventResult{}, err
	}
	eventID, err := uuid.Parse(item.EventID)
	if err != nil {
		return circuits.TeamEventResult{}, err
	}
	teamID, err := uuid.Parse(item.TeamID)
	if err != nil {
		return circuits.TeamEventResult{}, err
	}
	return circuits.TeamEventResult{
		CircuitID:      circuitID,
		EventID:        eventID,
		TeamID:         teamID,
		FrozenTeamName: item.FrozenTeamName,
		Placement:      item.Placement,
		Points:         item.Points,
		PointsSource:   circuits.PointsSource(item.PointsSource),
	}, nil
}

func defaultPointsToDynamo(points circuits.PointsPerPosition) map[string]int {
	if points == nil {
		return nil
	}
	out := make(map[string]int, len(points))
	for placement, value := range points {
		out[strconv.Itoa(placement)] = value
	}
	return out
}

func defaultPointsFromDynamo(points map[string]int) (circuits.PointsPerPosition, error) {
	if points == nil {
		return nil, nil
	}
	out := make(circuits.PointsPerPosition, len(points))
	for key, value := range points {
		placement, err := strconv.Atoi(key)
		if err != nil {
			return nil, fmt.Errorf("invalid placement key %q: %w", key, err)
		}
		out[placement] = value
	}
	return out, nil
}

func (d *DB) CreateCircuit(ctx context.Context, circuit circuits.Circuit) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	item, err := attributevalue.MarshalMap(newCircuitDynamo(circuit))
	if err != nil {
		return circuits.NewFailedToTranslateToDBModelError("Failed to convert Circuit to circuitDynamo", err)
	}
	expr := exprMustBuild(expression.NewBuilder().
		WithCondition(newEntityVersionConditional(circuit.Version)))

	_, err = d.dynamoClient.PutItem(ctx, &dynamodb.PutItemInput{
		TableName:                 aws.String(d.tableName),
		Item:                      item,
		ConditionExpression:       expr.Condition(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
	})
	if err != nil {
		var condCheckFailedErr *types.ConditionalCheckFailedException
		if errors.As(err, &condCheckFailedErr) {
			return circuits.NewFailedToWriteError(fmt.Sprintf("Circuit with ID %q already exists", circuit.ID), err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return circuits.NewTimeoutError("CreateCircuit timed out")
		}
		return circuits.NewFailedToWriteError("Failed PutItem call", err)
	}
	return nil
}

// GetCircuit returns a circuit master. Member events are read separately via
// the events GSI2 (see events.ListEventsForCircuit), so this is a single
// keyed GetItem.
func (d *DB) GetCircuit(ctx context.Context, id uuid.UUID, consistency circuits.ReadConsistency) (circuits.Circuit, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	resp, err := d.dynamoClient.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(d.tableName),
		ConsistentRead: aws.Bool(consistency == circuits.Strong),
		Key:            circuitKey(id),
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return circuits.Circuit{}, circuits.NewTimeoutError("GetCircuit timed out")
		}
		return circuits.Circuit{}, circuits.NewFailedToFetchError(fmt.Sprintf("Failed to fetch circuit with ID %q", id), err)
	}
	if len(resp.Item) == 0 {
		return circuits.Circuit{}, circuits.NewCircuitDoesNotExistError(fmt.Sprintf("Circuit with ID %q not found", id), nil)
	}

	var item circuitDynamo
	if err := attributevalue.UnmarshalMap(resp.Item, &item); err != nil {
		return circuits.Circuit{}, circuits.NewFailedToFetchError("Failed to parse circuit from DB", err)
	}
	circuit, err := circuitFromCircuitDynamo(item)
	if err != nil {
		return circuits.Circuit{}, circuits.NewFailedToFetchError("Failed to parse circuit from DB", err)
	}
	if !circuit.Status.Valid() {
		return circuits.Circuit{}, circuits.NewFailedToFetchError("Stored circuit has invalid status", nil)
	}
	return circuit, nil
}

// ListCircuits returns every circuit ordered by start date. Circuits are few,
// so a single unpaginated GSI query is sufficient. GSI1 is always eventually
// consistent, so there is no ReadConsistency parameter.
func (d *DB) ListCircuits(ctx context.Context) ([]circuits.Circuit, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	keyCond := expression.Key("GSI1PK").Equal(expression.Value(circuitEntityName))
	expr, err := expression.NewBuilder().WithKeyCondition(keyCond).Build()
	if err != nil {
		return nil, circuits.NewFailedToFetchError("Failed to build circuit list query", err)
	}

	out, err := d.dynamoClient.Query(ctx, &dynamodb.QueryInput{
		IndexName:                 aws.String(gsi1),
		TableName:                 aws.String(d.tableName),
		KeyConditionExpression:    expr.KeyCondition(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
		ScanIndexForward:          aws.Bool(true),
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, circuits.NewTimeoutError("ListCircuits timed out")
		}
		return nil, circuits.NewFailedToFetchError("Failed to fetch circuits from dynamo", err)
	}

	var page []circuitDynamo
	if err := attributevalue.UnmarshalListOfMaps(out.Items, &page); err != nil {
		return nil, circuits.NewFailedToFetchError("Failed to parse circuits from DB", err)
	}
	result := make([]circuits.Circuit, 0, len(page))
	for _, item := range page {
		circuit, err := circuitFromCircuitDynamo(item)
		if err != nil {
			return nil, circuits.NewFailedToFetchError("Failed to parse circuit from DB", err)
		}
		result = append(result, circuit)
	}
	return result, nil
}

func (d *DB) UpdateCircuit(ctx context.Context, circuit circuits.Circuit, expectedVersion int) (circuits.Circuit, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	item, err := attributevalue.MarshalMap(newCircuitDynamo(circuit))
	if err != nil {
		return circuits.Circuit{}, circuits.NewFailedToTranslateToDBModelError("Failed to convert Circuit to circuitDynamo", err)
	}
	expr := exprMustBuild(expression.NewBuilder().
		WithCondition(expression.Name("PK").AttributeExists().
			And(expression.Name("Version").Equal(expression.Value(expectedVersion)))))

	_, err = d.dynamoClient.PutItem(ctx, &dynamodb.PutItemInput{
		TableName:                 aws.String(d.tableName),
		Item:                      item,
		ConditionExpression:       expr.Condition(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
	})
	if err != nil {
		var condCheckFailedErr *types.ConditionalCheckFailedException
		if errors.As(err, &condCheckFailedErr) {
			return circuits.Circuit{}, circuits.NewVersionConflictError(fmt.Sprintf("Circuit with ID %q changed concurrently", circuit.ID), err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return circuits.Circuit{}, circuits.NewTimeoutError("UpdateCircuit timed out")
		}
		return circuits.Circuit{}, circuits.NewFailedToWriteError("Failed PutItem call", err)
	}
	return circuit, nil
}

// ListTeamEventResults returns every team-event-result row in a circuit
// partition. The circuit master shares the partition but carries no TeamID,
// which is what distinguishes it from a result row.
func (d *DB) ListTeamEventResults(ctx context.Context, circuitID uuid.UUID, consistency circuits.ReadConsistency) ([]circuits.TeamEventResult, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	expr, err := expression.NewBuilder().
		WithKeyCondition(expression.Key("PK").Equal(expression.Value(circuitPK(circuitID)))).
		WithFilter(expression.Name("TeamID").AttributeExists()).
		Build()
	if err != nil {
		return nil, circuits.NewFailedToFetchError("Failed to build team event results query", err)
	}

	result, err := d.dynamoClient.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(d.tableName),
		ConsistentRead:            aws.Bool(consistency == circuits.Strong),
		KeyConditionExpression:    expr.KeyCondition(),
		FilterExpression:          expr.Filter(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, circuits.NewTimeoutError("ListTeamEventResults timed out")
		}
		return nil, circuits.NewFailedToFetchError(fmt.Sprintf("Failed to fetch team event results for circuit with ID %q", circuitID), err)
	}

	var items []teamEventResultDynamo
	if err := attributevalue.UnmarshalListOfMaps(result.Items, &items); err != nil {
		return nil, circuits.NewFailedToFetchError("Failed to parse team event results from DB", err)
	}

	results := make([]circuits.TeamEventResult, 0, len(items))
	for _, item := range items {
		teamEventResult, err := teamEventResultFromDynamo(item)
		if err != nil {
			return nil, circuits.NewFailedToFetchError("Failed to parse team event results from DB", err)
		}
		results = append(results, teamEventResult)
	}
	return results, nil
}
