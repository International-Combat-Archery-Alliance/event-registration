package dynamo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"
)

const finalStandingsSK = "FINAL_STANDINGS"

// maxFinalizeActions leaves headroom under DynamoDB's 100-action transaction
// limit for the event row and the standings snapshot.
const maxFinalizeActions = 90

type finalStandingsDynamo struct {
	PK      string
	SK      string
	EventID string
	Entries []finalTeamStandingDynamo
}

type finalTeamStandingDynamo struct {
	TeamID         string
	TeamName       string
	Placement      *int `dynamodbav:",omitempty"`
	QualifyingRank int
	GP             int
	Wins           int
	Draws          int
	Losses         int
	PF             int
	PA             int
	Net            int
	DNS            bool
}

func newFinalStandingsDynamo(standings games.FinalStandings) finalStandingsDynamo {
	entries := make([]finalTeamStandingDynamo, 0, len(standings.Entries))
	for _, entry := range standings.Entries {
		entries = append(entries, finalTeamStandingDynamo{
			TeamID:         entry.TeamID.String(),
			TeamName:       entry.TeamName,
			Placement:      entry.Placement,
			QualifyingRank: entry.QualifyingRank,
			GP:             entry.GP,
			Wins:           entry.Wins,
			Draws:          entry.Draws,
			Losses:         entry.Losses,
			PF:             entry.PF,
			PA:             entry.PA,
			Net:            entry.Net,
			DNS:            entry.DNS,
		})
	}
	return finalStandingsDynamo{
		PK:      eventPK(standings.EventID),
		SK:      finalStandingsSK,
		EventID: standings.EventID.String(),
		Entries: entries,
	}
}

func finalStandingsFromDynamo(item finalStandingsDynamo) (games.FinalStandings, error) {
	eventID, err := uuid.Parse(item.EventID)
	if err != nil {
		return games.FinalStandings{}, err
	}
	entries := make([]games.FinalTeamStanding, 0, len(item.Entries))
	for _, entry := range item.Entries {
		teamID, err := uuid.Parse(entry.TeamID)
		if err != nil {
			return games.FinalStandings{}, err
		}
		entries = append(entries, games.FinalTeamStanding{
			TeamID:         teamID,
			TeamName:       entry.TeamName,
			Placement:      entry.Placement,
			QualifyingRank: entry.QualifyingRank,
			GP:             entry.GP,
			Wins:           entry.Wins,
			Draws:          entry.Draws,
			Losses:         entry.Losses,
			PF:             entry.PF,
			PA:             entry.PA,
			Net:            entry.Net,
			DNS:            entry.DNS,
		})
	}
	return games.FinalStandings{EventID: eventID, Entries: entries}, nil
}

func (d *DB) GetFinalStandings(ctx context.Context, eventID uuid.UUID, consistency circuits.ReadConsistency) (games.FinalStandings, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	resp, err := d.dynamoClient.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(d.tableName),
		ConsistentRead: aws.Bool(consistency == circuits.Strong),
		Key: map[string]types.AttributeValue{
			"PK": &types.AttributeValueMemberS{Value: eventPK(eventID)},
			"SK": &types.AttributeValueMemberS{Value: finalStandingsSK},
		},
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return games.FinalStandings{}, false, events.NewTimeoutError("GetFinalStandings timed out")
		}
		return games.FinalStandings{}, false, events.NewFailedToFetchError(
			fmt.Sprintf("Failed to fetch final standings for event %q", eventID), err)
	}
	if len(resp.Item) == 0 {
		return games.FinalStandings{}, false, nil
	}

	var item finalStandingsDynamo
	if err := attributevalue.UnmarshalMap(resp.Item, &item); err != nil {
		return games.FinalStandings{}, false, events.NewFailedToFetchError("Failed to unmarshal final standings", err)
	}
	standings, err := finalStandingsFromDynamo(item)
	if err != nil {
		return games.FinalStandings{}, false, events.NewFailedToFetchError("Failed to parse final standings", err)
	}
	if standings.EventID != eventID {
		return games.FinalStandings{}, false, events.NewFailedToFetchError("Final standings belong to a different event", nil)
	}
	return standings, true, nil
}

// distinctResultCircuitIDs returns the sorted unique circuit IDs among the
// results, for diagnostics that name every circuit a refused finalize involved.
func distinctResultCircuitIDs(results []circuits.TeamEventResult) []string {
	seen := make(map[uuid.UUID]struct{}, len(results))
	ids := make([]string, 0, len(results))
	for _, result := range results {
		if _, ok := seen[result.CircuitID]; ok {
			continue
		}
		seen[result.CircuitID] = struct{}{}
		ids = append(ids, result.CircuitID.String())
	}
	slices.Sort(ids)
	return ids
}

// FinalizeEvent writes the FINALIZED event row, the official snapshot, and the
// circuit team event results in one transaction. The event condition is the
// finalize CAS: its Version must still be expectedVersion and its Phase must be
// the phase the snapshot was built from. A concurrent result, generation
// begin/commit, or bracket commit changes one of those and rolls the whole
// finalize back.
func (d *DB) FinalizeEvent(ctx context.Context, event events.Event, expectedVersion int, expectedPhase events.EventPhase, standings games.FinalStandings, results []circuits.TeamEventResult) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	if err := events.ValidateFinalizeCommit(event, expectedVersion, expectedPhase, standings); err != nil {
		return err
	}
	if 2+len(results) > maxFinalizeActions {
		return events.NewFinalizePreconditionError(fmt.Sprintf(
			"Cannot finalize: %d team event result(s) across circuit(s) %s exceed the %d-action transaction budget",
			len(results), strings.Join(distinctResultCircuitIDs(results), ", "), maxFinalizeActions,
		), nil)
	}

	item, err := attributevalue.MarshalMap(newEventDynamo(event))
	if err != nil {
		return events.NewFailedToTranslateToDBModelError("Failed to convert Event to eventDynamo", err)
	}
	condition := exprMustBuild(expression.NewBuilder().WithCondition(
		expression.Name("Version").Equal(expression.Value(expectedVersion)).
			And(expression.Name("Phase").Equal(expression.Value(string(expectedPhase)))),
	))
	snapshotItem, err := attributevalue.MarshalMap(newFinalStandingsDynamo(standings))
	if err != nil {
		return events.NewFailedToTranslateToDBModelError("Failed to convert final standings to DynamoDB", err)
	}
	snapshotCondition := exprMustBuild(expression.NewBuilder().WithCondition(
		expression.Name("PK").AttributeNotExists(),
	))

	transactItems := []types.TransactWriteItem{
		{
			Put: &types.Put{
				TableName:                 aws.String(d.tableName),
				Item:                      item,
				ConditionExpression:       condition.Condition(),
				ExpressionAttributeNames:  condition.Names(),
				ExpressionAttributeValues: condition.Values(),
			},
		},
		{
			Put: &types.Put{
				TableName:                 aws.String(d.tableName),
				Item:                      snapshotItem,
				ConditionExpression:       snapshotCondition.Condition(),
				ExpressionAttributeNames:  snapshotCondition.Names(),
				ExpressionAttributeValues: snapshotCondition.Values(),
			},
		},
	}
	for _, result := range results {
		resultItem, err := attributevalue.MarshalMap(newTeamEventResultDynamo(result))
		if err != nil {
			return events.NewFailedToTranslateToDBModelError("Failed to convert team event result to DynamoDB", err)
		}
		transactItems = append(transactItems, types.TransactWriteItem{
			Put: &types.Put{
				TableName: aws.String(d.tableName),
				Item:      resultItem,
			},
		})
	}

	_, err = d.dynamoClient.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: transactItems,
	})
	if err != nil {
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			return events.NewVersionConflictError(
				fmt.Sprintf("Event %q changed concurrently; refetch and retry finalize", event.ID), err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return events.NewTimeoutError("FinalizeEvent timed out")
		}
		return events.NewFailedToWriteError("Finalize transaction failed", err)
	}
	return nil
}
