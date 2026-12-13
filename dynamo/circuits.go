package dynamo

import (
	"context"
	"errors"
	"fmt"
	"sort"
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

// CIRCUIT items (master, membership, and contribution rows) carry GSI
// attributes for the circuit list, reverse membership, and team look-back
// access patterns.
type circuitDynamo struct {
	PK          string
	SK          string
	GSI1PK      string
	GSI1SK      string
	ID          string
	Version     int
	Name        string
	Description string
	StartDate   time.Time
	EndDate     time.Time
	Status      string
	// DynamoDB map attribute keys are strings, so placement keys are stored
	// as decimal strings (see defaultPointsToDynamo/defaultPointsFromDynamo).
	DefaultPoints map[string]int
}

type membershipDynamo struct {
	PK             string
	SK             string
	GSI1PK         string
	GSI1SK         string
	CircuitID      string
	EventID        string
	OrderIndex     int
	PointsOverride map[string]int `dynamodbav:",omitempty"`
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

func membershipSK(eventID uuid.UUID) string {
	return fmt.Sprintf("%s#%s", eventEntityName, eventID)
}

func teamEventResultSK(eventID, teamID uuid.UUID) string {
	return fmt.Sprintf("%s#%s#%s#%s", eventEntityName, eventID, teamEntityName, teamID)
}

func membershipGSI1SK(circuitID uuid.UUID) string {
	return fmt.Sprintf("%s#%s", circuitEntityName, circuitID)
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
		StartDate:     item.StartDate,
		EndDate:       item.EndDate,
		Status:        circuits.CircuitStatus(item.Status),
		DefaultPoints: defaultPoints,
	}, nil
}

func newMembershipDynamo(circuitID uuid.UUID, member circuits.MemberEvent) membershipDynamo {
	item := membershipDynamo{
		PK:         circuitPK(circuitID),
		SK:         membershipSK(member.EventID),
		GSI1PK:     membershipSK(member.EventID),
		GSI1SK:     membershipGSI1SK(circuitID),
		CircuitID:  circuitID.String(),
		EventID:    member.EventID.String(),
		OrderIndex: member.OrderIndex,
	}
	if member.PointsOverride != nil {
		item.PointsOverride = defaultPointsToDynamo(*member.PointsOverride)
	}
	return item
}

func membershipFromDynamo(item membershipDynamo) (circuits.MemberEvent, error) {
	eventID, err := uuid.Parse(item.EventID)
	if err != nil {
		return circuits.MemberEvent{}, err
	}
	override, err := defaultPointsFromDynamo(item.PointsOverride)
	if err != nil {
		return circuits.MemberEvent{}, err
	}
	var pointsOverride *circuits.PointsPerPosition
	if item.PointsOverride != nil {
		pointsOverride = &override
	}
	return circuits.MemberEvent{
		EventID:        eventID,
		OrderIndex:     item.OrderIndex,
		PointsOverride: pointsOverride,
	}, nil
}

func newTeamEventResultDynamo(contribution circuits.TeamEventResult) teamEventResultDynamo {
	return teamEventResultDynamo{
		PK:             circuitPK(contribution.CircuitID),
		SK:             teamEventResultSK(contribution.EventID, contribution.TeamID),
		GSI1PK:         teamPK(contribution.TeamID),
		GSI1SK:         teamEventResultGSI1SK(contribution.CircuitID, contribution.EventID),
		CircuitID:      contribution.CircuitID.String(),
		EventID:        contribution.EventID.String(),
		TeamID:         contribution.TeamID.String(),
		FrozenTeamName: contribution.FrozenTeamName,
		Placement:      contribution.Placement,
		Points:         contribution.Points,
		PointsSource:   string(contribution.PointsSource),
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

// GetCircuit returns a circuit with its member events. The master and its
// memberships share one partition, so a single strongly-consistent query reads
// them together (contributions also live in the partition but carry a TeamID
// attribute, which the filter drops). Strong consistency keeps the membership
// set in step with the strongly-consistent contribution read the standings
// endpoint pairs with it; a circuit partition is small enough that one
// unpaginated query always suffices.
func (d *DB) GetCircuit(ctx context.Context, id uuid.UUID) (circuits.Circuit, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	expr, err := expression.NewBuilder().
		WithKeyCondition(expression.Key("PK").Equal(expression.Value(circuitPK(id)))).
		WithFilter(expression.Name("TeamID").AttributeNotExists()).
		Build()
	if err != nil {
		return circuits.Circuit{}, circuits.NewFailedToFetchError("Failed to build circuit query", err)
	}

	out, err := d.dynamoClient.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(d.tableName),
		ConsistentRead:            aws.Bool(true),
		KeyConditionExpression:    expr.KeyCondition(),
		FilterExpression:          expr.Filter(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return circuits.Circuit{}, circuits.NewTimeoutError("GetCircuit timed out")
		}
		return circuits.Circuit{}, circuits.NewFailedToFetchError(fmt.Sprintf("Failed to fetch circuit with ID %q", id), err)
	}

	var circuit circuits.Circuit
	var foundMaster bool
	var members []circuits.MemberEvent
	for _, item := range out.Items {
		var key struct {
			SK string `dynamodbav:"SK"`
		}
		if err := attributevalue.UnmarshalMap(item, &key); err != nil {
			return circuits.Circuit{}, circuits.NewFailedToFetchError("Failed to parse circuit row key from DB", err)
		}
		if key.SK == circuitSK(id) {
			var master circuitDynamo
			if err := attributevalue.UnmarshalMap(item, &master); err != nil {
				return circuits.Circuit{}, circuits.NewFailedToFetchError("Failed to parse circuit from DB", err)
			}
			circuit, err = circuitFromCircuitDynamo(master)
			if err != nil {
				return circuits.Circuit{}, circuits.NewFailedToFetchError("Failed to parse circuit from DB", err)
			}
			foundMaster = true
			continue
		}
		var member membershipDynamo
		if err := attributevalue.UnmarshalMap(item, &member); err != nil {
			return circuits.Circuit{}, circuits.NewFailedToFetchError("Failed to parse circuit member from DB", err)
		}
		m, err := membershipFromDynamo(member)
		if err != nil {
			return circuits.Circuit{}, circuits.NewFailedToFetchError("Failed to parse circuit member from DB", err)
		}
		members = append(members, m)
	}

	if !foundMaster {
		return circuits.Circuit{}, circuits.NewCircuitDoesNotExistError(fmt.Sprintf("Circuit with ID %q not found", id), nil)
	}
	if !circuit.Status.Valid() {
		return circuits.Circuit{}, circuits.NewFailedToFetchError("Stored circuit has invalid status", nil)
	}

	sort.Slice(members, func(i, j int) bool {
		if members[i].OrderIndex != members[j].OrderIndex {
			return members[i].OrderIndex < members[j].OrderIndex
		}
		return members[i].EventID.String() < members[j].EventID.String()
	})
	circuit.Members = members
	return circuit, nil
}

// ListCircuits returns every circuit ordered by start date. Circuits are few,
// so a single unpaginated GSI query is sufficient.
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

// ListMemberCircuitsForEvent returns every circuit that lists this event as a
// member, with its scoring config. The reverse-membership GSI indexes
// memberships by event, so one strongly-consistent query finds them all, and a
// single BatchGetItem loads each circuit master's points table. Strong
// consistency matters because finalize derives contribution rows from this, so
// it must see every committed membership.
func (d *DB) ListMemberCircuitsForEvent(ctx context.Context, eventID uuid.UUID) ([]circuits.EventMembership, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	keyCond := expression.Key("GSI1PK").Equal(expression.Value(membershipSK(eventID)))
	expr, err := expression.NewBuilder().WithKeyCondition(keyCond).Build()
	if err != nil {
		return nil, circuits.NewFailedToFetchError("Failed to build member circuit query", err)
	}

	out, err := d.dynamoClient.Query(ctx, &dynamodb.QueryInput{
		IndexName:                 aws.String(gsi1),
		TableName:                 aws.String(d.tableName),
		ConsistentRead:            aws.Bool(true),
		KeyConditionExpression:    expr.KeyCondition(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, circuits.NewTimeoutError("ListMemberCircuitsForEvent timed out")
		}
		return nil, circuits.NewFailedToFetchError(fmt.Sprintf("Failed to fetch member circuits for event %q", eventID), err)
	}

	var memberships []membershipDynamo
	if err := attributevalue.UnmarshalListOfMaps(out.Items, &memberships); err != nil {
		return nil, circuits.NewFailedToFetchError("Failed to parse member circuits from DB", err)
	}
	if len(memberships) == 0 {
		return nil, nil
	}

	keys := make([]map[string]types.AttributeValue, 0, len(memberships))
	for _, m := range memberships {
		circuitID, err := uuid.Parse(m.CircuitID)
		if err != nil {
			return nil, circuits.NewFailedToFetchError("Failed to parse member circuit id", err)
		}
		keys = append(keys, circuitKey(circuitID))
	}

	batchOut, err := d.dynamoClient.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{
		RequestItems: map[string]types.KeysAndAttributes{
			d.tableName: {Keys: keys},
		},
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, circuits.NewTimeoutError("ListMemberCircuitsForEvent timed out")
		}
		return nil, circuits.NewFailedToFetchError("Failed to fetch member circuit masters", err)
	}

	pointsByCircuit := make(map[string]circuits.PointsPerPosition, len(memberships))
	for _, item := range batchOut.Responses[d.tableName] {
		var master circuitDynamo
		if err := attributevalue.UnmarshalMap(item, &master); err != nil {
			return nil, circuits.NewFailedToFetchError("Failed to parse circuit master from DB", err)
		}
		circuit, err := circuitFromCircuitDynamo(master)
		if err != nil {
			return nil, circuits.NewFailedToFetchError("Failed to parse circuit master from DB", err)
		}
		pointsByCircuit[master.ID] = circuit.DefaultPoints
	}

	result := make([]circuits.EventMembership, 0, len(memberships))
	for _, m := range memberships {
		circuitID, err := uuid.Parse(m.CircuitID)
		if err != nil {
			return nil, circuits.NewFailedToFetchError("Failed to parse member circuit id", err)
		}
		member, err := membershipFromDynamo(m)
		if err != nil {
			return nil, circuits.NewFailedToFetchError("Failed to parse member circuit from DB", err)
		}
		result = append(result, circuits.EventMembership{
			CircuitID:      circuitID,
			DefaultPoints:  pointsByCircuit[m.CircuitID],
			PointsOverride: member.PointsOverride,
		})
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

func (d *DB) AddMemberEvent(ctx context.Context, circuitID uuid.UUID, expectedVersion int, member circuits.MemberEvent) (circuits.Circuit, error) {
	item, err := attributevalue.MarshalMap(newMembershipDynamo(circuitID, member))
	if err != nil {
		return circuits.Circuit{}, circuits.NewFailedToTranslateToDBModelError("Failed to convert member event to dynamo model", err)
	}
	expr := exprMustBuild(expression.NewBuilder().
		WithCondition(expression.Name("PK").AttributeNotExists()))

	action := types.TransactWriteItem{
		Put: &types.Put{
			TableName:                 aws.String(d.tableName),
			Item:                      item,
			ConditionExpression:       expr.Condition(),
			ExpressionAttributeNames:  expr.Names(),
			ExpressionAttributeValues: expr.Values(),
		},
	}
	return d.commitMemberEvent(ctx, circuitID, expectedVersion, action, func(cause error) error {
		return circuits.NewMemberEventAlreadyExistsError(
			fmt.Sprintf("Event %q is already a member of circuit %q", member.EventID, circuitID), cause)
	})
}

func (d *DB) UpdateMemberEvent(ctx context.Context, circuitID uuid.UUID, expectedVersion int, member circuits.MemberEvent) (circuits.Circuit, error) {
	item, err := attributevalue.MarshalMap(newMembershipDynamo(circuitID, member))
	if err != nil {
		return circuits.Circuit{}, circuits.NewFailedToTranslateToDBModelError("Failed to convert member event to dynamo model", err)
	}
	expr := exprMustBuild(expression.NewBuilder().
		WithCondition(expression.Name("PK").AttributeExists()))

	action := types.TransactWriteItem{
		Put: &types.Put{
			TableName:                 aws.String(d.tableName),
			Item:                      item,
			ConditionExpression:       expr.Condition(),
			ExpressionAttributeNames:  expr.Names(),
			ExpressionAttributeValues: expr.Values(),
		},
	}
	return d.commitMemberEvent(ctx, circuitID, expectedVersion, action, func(cause error) error {
		return circuits.NewMemberEventDoesNotExistError(
			fmt.Sprintf("Event %q is not a member of circuit %q", member.EventID, circuitID), cause)
	})
}

func (d *DB) RemoveMemberEvent(ctx context.Context, circuitID uuid.UUID, expectedVersion int, eventID uuid.UUID) (circuits.Circuit, error) {
	key, err := attributevalue.MarshalMap(map[string]string{
		"PK": circuitPK(circuitID),
		"SK": membershipSK(eventID),
	})
	if err != nil {
		return circuits.Circuit{}, circuits.NewFailedToTranslateToDBModelError("Failed to build membership key", err)
	}
	expr := exprMustBuild(expression.NewBuilder().
		WithCondition(expression.Name("PK").AttributeExists()))

	action := types.TransactWriteItem{
		Delete: &types.Delete{
			TableName:                 aws.String(d.tableName),
			Key:                       key,
			ConditionExpression:       expr.Condition(),
			ExpressionAttributeNames:  expr.Names(),
			ExpressionAttributeValues: expr.Values(),
		},
	}
	return d.commitMemberEvent(ctx, circuitID, expectedVersion, action, func(cause error) error {
		return circuits.NewMemberEventDoesNotExistError(
			fmt.Sprintf("Event %q is not a member of circuit %q", eventID, circuitID), cause)
	})
}

func (d *DB) commitMemberEvent(ctx context.Context, circuitID uuid.UUID, expectedVersion int, membershipAction types.TransactWriteItem, conditionalErr func(error) error) (circuits.Circuit, error) {
	opCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	masterExpr := exprMustBuild(expression.NewBuilder().
		WithUpdate(expression.Set(expression.Name("Version"), expression.Value(expectedVersion+1))).
		WithCondition(existingEntityVersionConditional(expectedVersion + 1)))

	_, err := d.dynamoClient.TransactWriteItems(opCtx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			membershipAction,
			{
				Update: &types.Update{
					TableName:                 aws.String(d.tableName),
					Key:                       circuitKey(circuitID),
					UpdateExpression:          masterExpr.Update(),
					ConditionExpression:       masterExpr.Condition(),
					ExpressionAttributeNames:  masterExpr.Names(),
					ExpressionAttributeValues: masterExpr.Values(),
				},
			},
		},
	})
	if err != nil {
		var transactionFailedErr *types.TransactionCanceledException
		if errors.As(err, &transactionFailedErr) {
			reasons := transactionFailedErr.CancellationReasons
			if cancellationFailed(reasons, 0) {
				return circuits.Circuit{}, conditionalErr(err)
			}
			if cancellationConflict(reasons, 0) {
				return circuits.Circuit{}, circuits.NewVersionConflictError(
					fmt.Sprintf("Circuit %q membership changed concurrently", circuitID), err)
			}
			if cancellationConflict(reasons, 1) {
				exists, existsErr := d.circuitExists(opCtx, circuitID)
				if existsErr != nil {
					return circuits.Circuit{}, circuits.NewFailedToFetchError("Failed to check circuit existence", existsErr)
				}
				if !exists {
					return circuits.Circuit{}, circuits.NewCircuitDoesNotExistError(
						fmt.Sprintf("Circuit with ID %q not found", circuitID), err)
				}
				return circuits.Circuit{}, circuits.NewVersionConflictError(
					fmt.Sprintf("Circuit %q changed concurrently", circuitID), err)
			}
			return circuits.Circuit{}, circuits.NewFailedToWriteError("Circuit membership transaction failed", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return circuits.Circuit{}, circuits.NewTimeoutError("Circuit membership write timed out")
		}
		return circuits.Circuit{}, circuits.NewFailedToWriteError("Failed TransactWriteItems call", err)
	}

	return d.GetCircuit(ctx, circuitID)
}

func (d *DB) circuitExists(ctx context.Context, id uuid.UUID) (bool, error) {
	resp, err := d.dynamoClient.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:            aws.String(d.tableName),
		ConsistentRead:       aws.Bool(true),
		Key:                  circuitKey(id),
		ProjectionExpression: aws.String("PK"),
	})
	if err != nil {
		return false, err
	}
	return len(resp.Item) > 0, nil
}
