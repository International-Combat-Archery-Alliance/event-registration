package dynamo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"
)

// participationDynamo and teamHistoryDynamo carry no GSI attributes: only
// EVENT masters, TEAM masters, and CIRCUIT items (master/membership/
// contribution) carry GSI attributes (RFC-0001/0002 GSI rule).
type participationDynamo struct {
	PK                string
	SK                string
	EventID           string
	TeamID            string
	Status            string
	RosterSnapshot    []string
	RosterSizeAtEvent int
	Version           int
}

type teamHistoryDynamo struct {
	PK        string
	SK        string
	TeamID    string
	EventID   string
	EventName string
	EventDate time.Time
	Status    string
	Result    *teamHistoryResultDynamo
	Version   int
}

type teamHistoryResultDynamo struct {
	Wins      int
	Losses    int
	PF        int
	PA        int
	Placement int
	// TODO(INT-62 wave 2): persist Draws/GP/Placed/FinalizeGeneration;
	// finalize stamping owns the write path.
}

func participationPK(eventID uuid.UUID) string {
	return fmt.Sprintf("%s#%s", eventEntityName, eventID)
}

func participationSK(teamID uuid.UUID) string {
	return fmt.Sprintf("%s#%s", teamEntityName, teamID)
}

func teamHistoryPK(teamID uuid.UUID) string {
	return fmt.Sprintf("%s#%s", teamEntityName, teamID)
}

func teamHistorySK(eventID uuid.UUID) string {
	return fmt.Sprintf("%s#%s", eventEntityName, eventID)
}

func newParticipationDynamo(p teams.Participation) participationDynamo {
	snapshot := make([]string, 0, len(p.RosterSnapshot))
	for _, id := range p.RosterSnapshot {
		snapshot = append(snapshot, id.String())
	}
	return participationDynamo{
		PK:                participationPK(p.EventID),
		SK:                participationSK(p.TeamID),
		EventID:           p.EventID.String(),
		TeamID:            p.TeamID.String(),
		Status:            string(p.Status),
		RosterSnapshot:    snapshot,
		RosterSizeAtEvent: p.RosterSizeAtEvent,
		Version:           p.Version,
	}
}

func participationFromDynamo(item participationDynamo) (teams.Participation, error) {
	eventID, err := uuid.Parse(item.EventID)
	if err != nil {
		return teams.Participation{}, err
	}
	teamID, err := uuid.Parse(item.TeamID)
	if err != nil {
		return teams.Participation{}, err
	}
	snapshot := make([]uuid.UUID, 0, len(item.RosterSnapshot))
	for _, s := range item.RosterSnapshot {
		id, err := uuid.Parse(s)
		if err != nil {
			return teams.Participation{}, err
		}
		snapshot = append(snapshot, id)
	}
	return teams.Participation{
		EventID:           eventID,
		TeamID:            teamID,
		Status:            teams.ParticipationStatus(item.Status),
		RosterSnapshot:    snapshot,
		RosterSizeAtEvent: item.RosterSizeAtEvent,
		Version:           item.Version,
	}, nil
}

func newTeamHistoryDynamo(h teams.TeamHistory) teamHistoryDynamo {
	var result *teamHistoryResultDynamo
	if h.Result != nil {
		result = &teamHistoryResultDynamo{
			Wins:      h.Result.Wins,
			Losses:    h.Result.Losses,
			PF:        h.Result.PF,
			PA:        h.Result.PA,
			Placement: h.Result.Placement,
		}
	}
	return teamHistoryDynamo{
		PK:        teamHistoryPK(h.TeamID),
		SK:        teamHistorySK(h.EventID),
		TeamID:    h.TeamID.String(),
		EventID:   h.EventID.String(),
		EventName: h.EventName,
		EventDate: h.EventDate.UTC(),
		Status:    string(h.Status),
		Result:    result,
		Version:   h.Version,
	}
}

// participationRowConflict classifies a cancellation on the participation and
// history actions. Conditional failures keep the caller's not-found or
// already-exists meaning; a transaction race is retryable.
func participationRowConflict(reasons []types.CancellationReason, conditionalErr error, cause error) error {
	if cancellationFailed(reasons, 0) || cancellationFailed(reasons, 1) {
		return conditionalErr
	}
	if cancellationConflict(reasons, 0) || cancellationConflict(reasons, 1) {
		return teams.NewVersionConflictError("Participation changed concurrently; retry", cause)
	}
	return nil
}

func (d *DB) SeedParticipation(ctx context.Context, participation teams.Participation, history teams.TeamHistory, expectedEventVersion int) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	if err := participation.Validate(); err != nil {
		return err
	}
	if participation.EventID != history.EventID || participation.TeamID != history.TeamID {
		return teams.NewInvalidTeamError("participation and history must reference the same event and team", nil)
	}

	participationItem, err := attributevalue.MarshalMap(newParticipationDynamo(participation))
	if err != nil {
		return teams.NewFailedToTranslateToDBModelError("Failed to convert Participation to dynamo model", err)
	}
	participationExpr := exprMustBuild(expression.NewBuilder().
		WithCondition(expression.Name("PK").AttributeNotExists()))

	historyItem, err := attributevalue.MarshalMap(newTeamHistoryDynamo(history))
	if err != nil {
		return teams.NewFailedToTranslateToDBModelError("Failed to convert TeamHistory to dynamo model", err)
	}
	historyExpr := exprMustBuild(expression.NewBuilder().
		WithCondition(expression.Name("PK").AttributeNotExists()))

	// Participation changes are event writes: bump the event Version so a
	// concurrent generate/edit/finalize cannot keep operating on the old
	// roster snapshot. The condition also freezes the roster once the event
	// reaches PLAYOFFS.
	eventItem := d.eventScheduleUpdate(participation.EventID, eventRosterCondition(expectedEventVersion), eventMutationUpdate(nil, nil, false), map[string]types.AttributeValue{
		":one": &types.AttributeValueMemberN{Value: "1"},
	})

	_, err = d.dynamoClient.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			{
				Put: &types.Put{
					TableName:                 aws.String(d.tableName),
					Item:                      participationItem,
					ConditionExpression:       participationExpr.Condition(),
					ExpressionAttributeNames:  participationExpr.Names(),
					ExpressionAttributeValues: participationExpr.Values(),
				},
			},
			{
				Put: &types.Put{
					TableName:                 aws.String(d.tableName),
					Item:                      historyItem,
					ConditionExpression:       historyExpr.Condition(),
					ExpressionAttributeNames:  historyExpr.Names(),
					ExpressionAttributeValues: historyExpr.Values(),
				},
			},
			eventItem,
		},
	})
	if err != nil {
		var transactionFailedErr *types.TransactionCanceledException
		if errors.As(err, &transactionFailedErr) {
			reasons := transactionFailedErr.CancellationReasons
			if cancellationConflict(reasons, 2) {
				if phase, ok := d.eventPhase(ctx, participation.EventID); ok &&
					(phase == events.EventPhasePlayoffs || phase == events.EventPhaseFinalized) {
					return teams.NewQualifyingLockedError(
						fmt.Sprintf("Event %q qualifying field is locked once a playoff bracket exists", participation.EventID), err)
				}
				return teams.NewVersionConflictError(
					fmt.Sprintf("Event %q participation changed concurrently", participation.EventID), err)
			}
			if rowErr := participationRowConflict(reasons,
				teams.NewParticipationAlreadyExistsError(
					fmt.Sprintf("Team %q already participates in event %q", participation.TeamID, participation.EventID), err),
				err); rowErr != nil {
				return rowErr
			}
			return teams.NewFailedToWriteError("Seed participation transaction failed", err)
		} else if errors.Is(err, context.DeadlineExceeded) {
			return teams.NewTimeoutError("SeedParticipation timed out")
		} else {
			return teams.NewFailedToWriteError("Failed TransactWriteItems call", err)
		}
	}

	return nil
}

func (d *DB) GetParticipation(ctx context.Context, eventID, teamID uuid.UUID) (teams.Participation, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	resp, err := d.dynamoClient.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(d.tableName),
		Key: map[string]types.AttributeValue{
			"PK": &types.AttributeValueMemberS{Value: participationPK(eventID)},
			"SK": &types.AttributeValueMemberS{Value: participationSK(teamID)},
		},
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return teams.Participation{}, teams.NewTimeoutError("GetParticipation timed out")
		}
		return teams.Participation{}, teams.NewFailedToFetchError("Failed to fetch participation", err)
	}

	if len(resp.Item) == 0 {
		return teams.Participation{}, teams.NewParticipationDoesNotExistError("Participation not found", nil)
	}

	var item participationDynamo
	if err := attributevalue.UnmarshalMap(resp.Item, &item); err != nil {
		return teams.Participation{}, teams.NewFailedToFetchError("Failed to parse participation from DB", err)
	}
	participation, err := participationFromDynamo(item)
	if err != nil {
		return teams.Participation{}, teams.NewFailedToFetchError("Failed to parse participation from DB", err)
	}
	if err := participation.Validate(); err != nil {
		return teams.Participation{}, teams.NewFailedToFetchError("Stored participation is invalid", err)
	}
	return participation, nil
}

func (d *DB) ListParticipationsForEvent(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
	return d.listParticipationsForEvent(ctx, eventID, false)
}

func (d *DB) ListParticipationsForEventConsistent(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
	return d.listParticipationsForEvent(ctx, eventID, true)
}

func (d *DB) listParticipationsForEvent(ctx context.Context, eventID uuid.UUID, consistent bool) ([]teams.Participation, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	expr, err := expression.NewBuilder().
		WithKeyCondition(
			expression.Key("PK").Equal(expression.Value(participationPK(eventID))).
				And(expression.Key("SK").BeginsWith(teamEntityName + "#")),
		).Build()
	if err != nil {
		return nil, teams.NewFailedToFetchError("Failed to build participation query", err)
	}

	var result []teams.Participation
	var startKey map[string]types.AttributeValue
	for {
		out, err := d.dynamoClient.Query(ctx, &dynamodb.QueryInput{
			TableName:                 aws.String(d.tableName),
			ConsistentRead:            aws.Bool(consistent),
			KeyConditionExpression:    expr.KeyCondition(),
			ExpressionAttributeNames:  expr.Names(),
			ExpressionAttributeValues: expr.Values(),
			ExclusiveStartKey:         startKey,
		})
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, teams.NewTimeoutError("ListParticipationsForEvent timed out")
			}
			return nil, teams.NewFailedToFetchError("Failed to fetch participations", err)
		}

		var page []participationDynamo
		if err := attributevalue.UnmarshalListOfMaps(out.Items, &page); err != nil {
			return nil, teams.NewFailedToFetchError("Failed to parse participations from DB", err)
		}
		for _, item := range page {
			participation, err := participationFromDynamo(item)
			if err != nil {
				return nil, teams.NewFailedToFetchError("Failed to parse participations from DB", err)
			}
			if err := participation.Validate(); err != nil {
				return nil, teams.NewFailedToFetchError("Stored participation is invalid", err)
			}
			result = append(result, participation)
		}

		if len(out.LastEvaluatedKey) == 0 {
			return result, nil
		}
		startKey = out.LastEvaluatedKey
	}
}

func (d *DB) RemoveParticipation(ctx context.Context, eventID, teamID uuid.UUID, expectedEventVersion int) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	participationKey, err := attributevalue.MarshalMap(map[string]string{
		"PK": participationPK(eventID),
		"SK": participationSK(teamID),
	})
	if err != nil {
		return teams.NewFailedToTranslateToDBModelError("Failed to build participation key", err)
	}
	historyKey, err := attributevalue.MarshalMap(map[string]string{
		"PK": teamHistoryPK(teamID),
		"SK": teamHistorySK(eventID),
	})
	if err != nil {
		return teams.NewFailedToTranslateToDBModelError("Failed to build team-history key", err)
	}

	// Only the participation row is conditional: it proves the team is in the
	// event. The history row is expected but a legacy/missing row must not
	// make the delete fail, so its delete carries no condition.
	participationExpr := exprMustBuild(expression.NewBuilder().
		WithCondition(expression.Name("PK").AttributeExists()))

	eventItem := d.eventScheduleUpdate(eventID, eventRosterCondition(expectedEventVersion), eventMutationUpdate(nil, nil, false), map[string]types.AttributeValue{
		":one": &types.AttributeValueMemberN{Value: "1"},
	})

	_, err = d.dynamoClient.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			{
				Delete: &types.Delete{
					TableName:                 aws.String(d.tableName),
					Key:                       participationKey,
					ConditionExpression:       participationExpr.Condition(),
					ExpressionAttributeNames:  participationExpr.Names(),
					ExpressionAttributeValues: participationExpr.Values(),
				},
			},
			{
				Delete: &types.Delete{
					TableName: aws.String(d.tableName),
					Key:       historyKey,
				},
			},
			eventItem,
		},
	})
	if err != nil {
		var transactionFailedErr *types.TransactionCanceledException
		if errors.As(err, &transactionFailedErr) {
			reasons := transactionFailedErr.CancellationReasons
			if rowErr := participationRowConflict(reasons,
				teams.NewParticipationDoesNotExistError(
					fmt.Sprintf("Team %q does not participate in event %q", teamID, eventID), err),
				err); rowErr != nil {
				return rowErr
			}
			if cancellationConflict(reasons, 2) {
				if phase, ok := d.eventPhase(ctx, eventID); ok &&
					(phase == events.EventPhasePlayoffs || phase == events.EventPhaseFinalized) {
					return teams.NewQualifyingLockedError(
						fmt.Sprintf("Event %q qualifying field is locked once a playoff bracket exists", eventID), err)
				}
				return teams.NewVersionConflictError(
					fmt.Sprintf("Event %q participation changed concurrently", eventID), err)
			}
			return teams.NewFailedToWriteError("Remove participation transaction failed", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return teams.NewTimeoutError("RemoveParticipation timed out")
		}
		return teams.NewFailedToWriteError("Failed TransactWriteItems call", err)
	}
	return nil
}
