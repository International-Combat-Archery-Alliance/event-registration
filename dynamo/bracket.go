package dynamo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"
)

const bracketSnapshotSK = "BRACKET_SNAPSHOT"

type bracketSnapshotDynamo struct {
	PK         string
	SK         string
	EventID    string
	Version    int
	Qualifying []bracketStandingDynamo
	Seeds      []bracketSeedDynamo
}

type bracketStandingDynamo struct {
	TeamID         string
	TeamName       string
	Wins           int
	Draws          int
	Net            int
	PF             int
	GP             int
	Losses         int
	PA             int
	QualifyingRank int
	DNS            bool
}

type bracketSeedDynamo struct {
	TeamID         string
	Seed           int
	QualifyingRank int
}

func newBracketSnapshotDynamo(snapshot games.BracketSnapshot) bracketSnapshotDynamo {
	qualifying := make([]bracketStandingDynamo, 0, len(snapshot.Qualifying))
	for _, standing := range snapshot.Qualifying {
		qualifying = append(qualifying, bracketStandingDynamo{
			TeamID:         standing.TeamID.String(),
			TeamName:       standing.TeamName,
			Wins:           standing.Wins,
			Draws:          standing.Draws,
			Net:            standing.Net,
			PF:             standing.PF,
			GP:             standing.GP,
			Losses:         standing.Losses,
			PA:             standing.PA,
			QualifyingRank: standing.QualifyingRank,
			DNS:            standing.DNS,
		})
	}
	seeds := make([]bracketSeedDynamo, 0, len(snapshot.Seeds))
	for _, seed := range snapshot.Seeds {
		seeds = append(seeds, bracketSeedDynamo{
			TeamID:         seed.TeamID.String(),
			Seed:           seed.Seed,
			QualifyingRank: seed.QualifyingRank,
		})
	}
	return bracketSnapshotDynamo{
		PK:         eventPK(snapshot.EventID),
		SK:         bracketSnapshotSK,
		EventID:    snapshot.EventID.String(),
		Version:    snapshot.Version,
		Qualifying: qualifying,
		Seeds:      seeds,
	}
}

func bracketSnapshotFromDynamo(item bracketSnapshotDynamo) (games.BracketSnapshot, error) {
	eventID, err := uuid.Parse(item.EventID)
	if err != nil {
		return games.BracketSnapshot{}, err
	}
	qualifying := make([]games.TeamStanding, 0, len(item.Qualifying))
	for _, standing := range item.Qualifying {
		teamID, err := uuid.Parse(standing.TeamID)
		if err != nil {
			return games.BracketSnapshot{}, err
		}
		qualifying = append(qualifying, games.TeamStanding{
			TeamRecord: games.TeamRecord{
				TeamID:   teamID,
				TeamName: standing.TeamName,
				Wins:     standing.Wins,
				Draws:    standing.Draws,
				Net:      standing.Net,
				PF:       standing.PF,
			},
			GP:             standing.GP,
			Losses:         standing.Losses,
			PA:             standing.PA,
			QualifyingRank: standing.QualifyingRank,
			DNS:            standing.DNS,
		})
	}
	seeds := make([]games.BracketSeed, 0, len(item.Seeds))
	for _, seed := range item.Seeds {
		teamID, err := uuid.Parse(seed.TeamID)
		if err != nil {
			return games.BracketSnapshot{}, err
		}
		seeds = append(seeds, games.BracketSeed{
			TeamID:         teamID,
			Seed:           seed.Seed,
			QualifyingRank: seed.QualifyingRank,
		})
	}
	return games.BracketSnapshot{
		EventID:    eventID,
		Version:    item.Version,
		Qualifying: qualifying,
		Seeds:      seeds,
	}, nil
}

func (d *DB) GetBracketSnapshot(ctx context.Context, eventID uuid.UUID) (games.BracketSnapshot, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	resp, err := d.dynamoClient.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(d.tableName),
		ConsistentRead: aws.Bool(true),
		Key: map[string]types.AttributeValue{
			"PK": &types.AttributeValueMemberS{Value: eventPK(eventID)},
			"SK": &types.AttributeValueMemberS{Value: bracketSnapshotSK},
		},
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return games.BracketSnapshot{}, false, games.NewTimeoutError("GetBracketSnapshot timed out")
		}
		return games.BracketSnapshot{}, false, games.NewFailedToFetchError(fmt.Sprintf("Failed to fetch bracket snapshot for event %q", eventID), err)
	}
	if len(resp.Item) == 0 {
		return games.BracketSnapshot{}, false, nil
	}

	var item bracketSnapshotDynamo
	if err := attributevalue.UnmarshalMap(resp.Item, &item); err != nil {
		return games.BracketSnapshot{}, false, games.NewFailedToFetchError("Failed to unmarshal bracket snapshot", err)
	}
	snapshot, err := bracketSnapshotFromDynamo(item)
	if err != nil {
		return games.BracketSnapshot{}, false, games.NewFailedToFetchError("Failed to parse bracket snapshot", err)
	}
	if snapshot.EventID != eventID {
		return games.BracketSnapshot{}, false, games.NewFailedToFetchError("Bracket snapshot belongs to a different event", nil)
	}
	return snapshot, true, nil
}

func eventPhaseVersionCondition(expectedVersion int, expectedPhase events.EventPhase) expression.ConditionBuilder {
	return expression.Name("Version").Equal(expression.Value(expectedVersion)).
		And(expression.Name("Phase").Equal(expression.Value(string(expectedPhase))))
}

// ReplaceBracket is the atomic bracket commit: event version and phase CAS,
// PLAYOFFS transition, version increment, LastGameNo advance, the complete
// seed snapshot, and every bracket row. Old PLAYOFF rows not reused by the new
// bracket are deleted in the same transaction.
func (d *DB) ReplaceBracket(ctx context.Context, eventID uuid.UUID, expectedVersion int, expectedPhase events.EventPhase, snapshot games.BracketSnapshot, lastGameNo int, bracket []games.Game) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	if snapshot.EventID != eventID {
		return games.NewInvalidScheduleError("bracket snapshot event does not match the bracket event", nil)
	}
	if snapshot.Version != expectedVersion+1 {
		return games.NewInvalidScheduleError("bracket snapshot version must be the committed event version", nil)
	}
	if expectedPhase != events.EventPhaseQualifying && expectedPhase != events.EventPhasePlayoffs {
		return games.NewInvalidScheduleError("bracket generation requires the event to be QUALIFYING or PLAYOFFS", nil)
	}
	if err := games.ValidateBracket(bracket); err != nil {
		return err
	}
	for _, game := range bracket {
		if game.EventID != eventID {
			return games.NewInvalidScheduleError("bracket game belongs to a different event", nil)
		}
		if err := game.Validate(); err != nil {
			return err
		}
	}

	existing, err := d.queryGamePartition(ctx, gamePK(eventID, games.GamePhasePlayoff, 0), true)
	if err != nil {
		return err
	}

	newKeys := make(map[string]struct{}, len(bracket))
	for _, game := range bracket {
		newKeys[gameSK(game.Phase, game.Round, game.Seq)] = struct{}{}
	}

	condition := eventPhaseVersionCondition(expectedVersion, expectedPhase).
		And(expression.Name("LastGameNo").AttributeNotExists().
			Or(expression.Name("LastGameNo").LessThanEqual(expression.Value(lastGameNo))))
	cond := exprMustBuild(expression.NewBuilder().WithCondition(condition))
	values := cond.Values()
	values[":playoffs"] = &types.AttributeValueMemberS{Value: string(events.EventPhasePlayoffs)}
	values[":one"] = &types.AttributeValueMemberN{Value: "1"}
	values[":lastGameNo"] = &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", lastGameNo)}
	names := cond.Names()
	names["#phase"] = "Phase"

	items := make([]types.TransactWriteItem, 0, len(bracket)+len(existing)+2)
	items = append(items, types.TransactWriteItem{
		Update: &types.Update{
			TableName: aws.String(d.tableName),
			Key: map[string]types.AttributeValue{
				"PK": &types.AttributeValueMemberS{Value: eventPK(eventID)},
				"SK": &types.AttributeValueMemberS{Value: eventSK(eventID)},
			},
			UpdateExpression:          aws.String("SET #phase = :playoffs, Version = Version + :one, LastGameNo = :lastGameNo REMOVE PendingQualifyingWrite"),
			ConditionExpression:       cond.Condition(),
			ExpressionAttributeNames:  names,
			ExpressionAttributeValues: values,
		},
	})

	snapshotItem, err := attributevalue.MarshalMap(newBracketSnapshotDynamo(snapshot))
	if err != nil {
		return games.NewFailedToTranslateToDBModelError("Failed to convert bracket snapshot to DynamoDB", err)
	}
	items = append(items, types.TransactWriteItem{
		Put: &types.Put{
			TableName: aws.String(d.tableName),
			Item:      snapshotItem,
		},
	})

	for _, item := range existing {
		if item.Phase != string(games.GamePhasePlayoff) {
			continue
		}
		if _, reused := newKeys[item.SK]; reused {
			continue
		}
		items = append(items, types.TransactWriteItem{
			Delete: &types.Delete{
				TableName: aws.String(d.tableName),
				Key: map[string]types.AttributeValue{
					"PK": &types.AttributeValueMemberS{Value: item.PK},
					"SK": &types.AttributeValueMemberS{Value: item.SK},
				},
			},
		})
	}

	for _, game := range bracket {
		item, err := attributevalue.MarshalMap(newGameDynamo(game))
		if err != nil {
			return games.NewFailedToTranslateToDBModelError("Failed to convert bracket game to DynamoDB", err)
		}
		items = append(items, types.TransactWriteItem{
			Put: &types.Put{
				TableName: aws.String(d.tableName),
				Item:      item,
			},
		})
	}

	_, err = d.dynamoClient.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
	if err != nil {
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			return games.NewVersionConflictError(fmt.Sprintf("Event %q changed concurrently; refetch and retry the bracket", eventID), err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return games.NewTimeoutError("ReplaceBracket timed out")
		}
		return games.NewFailedToWriteError("Bracket transaction failed", err)
	}
	return nil
}
