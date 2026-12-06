package dynamo

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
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

var _ games.Repository = &DB{}

// gameDynamo carries no GSI1PK/GSI1SK: only EVENT and TEAM masters carry GSI
// attributes (RFC-0001/0002 GSI rule). The struct shape makes poisoning the
// GSI1 events-list query impossible.
type gameDynamo struct {
	PK                    string
	SK                    string
	ID                    string
	EventID               string
	GameNo                int
	Phase                 string
	Round                 int
	Seq                   int
	Status                string
	SideATeamID           *string
	SideAIsBye            bool
	SideASource           *string `dynamodbav:",omitempty"`
	SideASeed             *int    `dynamodbav:",omitempty"`
	SideBTeamID           *string
	SideBIsBye            bool
	SideBSource           *string `dynamodbav:",omitempty"`
	SideBSeed             *int    `dynamodbav:",omitempty"`
	ScoreA                *int
	ScoreB                *int
	ForfeitSide           *string
	NextGameID            *string
	NextGameSlot          *string
	LoserNextGameID       *string
	LoserNextGameSlot     *string
	PrevAID               *string
	PrevBID               *string
	PrevAOutcome          *string `dynamodbav:",omitempty"`
	PrevBOutcome          *string `dynamodbav:",omitempty"`
	Notes                 *string
	MatchTargetScore      *int    `dynamodbav:",omitempty"`
	MatchTimeLimitSeconds *int    `dynamodbav:",omitempty"`
	MatchFormatNotes      *string `dynamodbav:",omitempty"`
	StartTime             *time.Time
	Version               int
}

const gameEntityName = "GAME"

func gamePK(eventID uuid.UUID) string {
	return fmt.Sprintf("%s#%s", gameEntityName, eventID)
}

func gameSK(phase games.GamePhase, round, seq int) string {
	return fmt.Sprintf("%s#%s#%02d#%02d", gameEntityName, phase, round, seq)
}

func newGameDynamo(game games.Game) gameDynamo {
	return gameDynamo{
		PK:                    gamePK(game.EventID),
		SK:                    gameSK(game.Phase, game.Round, game.Seq),
		ID:                    game.ID.String(),
		EventID:               game.EventID.String(),
		GameNo:                game.GameNo,
		Phase:                 string(game.Phase),
		Round:                 game.Round,
		Seq:                   game.Seq,
		Status:                string(game.Status),
		SideATeamID:           uuidPtrToStringPtr(game.SideA.TeamID),
		SideAIsBye:            game.SideA.IsBye,
		SideASource:           uuidPtrToStringPtr(game.SideA.AdvancedFrom),
		SideASeed:             game.SideA.Seed,
		SideBTeamID:           uuidPtrToStringPtr(game.SideB.TeamID),
		SideBIsBye:            game.SideB.IsBye,
		SideBSource:           uuidPtrToStringPtr(game.SideB.AdvancedFrom),
		SideBSeed:             game.SideB.Seed,
		ScoreA:                game.ScoreA,
		ScoreB:                game.ScoreB,
		ForfeitSide:           slotPtrToStringPtr(game.ForfeitSide),
		NextGameID:            uuidPtrToStringPtr(game.NextGameID),
		NextGameSlot:          slotPtrToStringPtr(game.NextGameSlot),
		LoserNextGameID:       uuidPtrToStringPtr(game.LoserNextGameID),
		LoserNextGameSlot:     slotPtrToStringPtr(game.LoserNextGameSlot),
		PrevAID:               uuidPtrToStringPtr(game.PrevAID),
		PrevBID:               uuidPtrToStringPtr(game.PrevBID),
		PrevAOutcome:          outcomePtrToStringPtr(game.PrevAOutcome),
		PrevBOutcome:          outcomePtrToStringPtr(game.PrevBOutcome),
		Notes:                 game.Notes,
		MatchTargetScore:      matchFormatTargetScore(game.MatchFormat),
		MatchTimeLimitSeconds: matchFormatTimeLimit(game.MatchFormat),
		MatchFormatNotes:      matchFormatNotes(game.MatchFormat),
		StartTime:             game.StartTime,
		Version:               game.Version,
	}
}

func matchFormatTargetScore(format *games.MatchFormat) *int {
	if format == nil {
		return nil
	}
	return format.TargetScore
}

func matchFormatTimeLimit(format *games.MatchFormat) *int {
	if format == nil {
		return nil
	}
	return format.TimeLimitSeconds
}

func matchFormatNotes(format *games.MatchFormat) *string {
	if format == nil {
		return nil
	}
	return format.Notes
}

func matchFormatFromDynamo(targetScore, timeLimitSeconds *int, notes *string) *games.MatchFormat {
	if targetScore == nil && timeLimitSeconds == nil && notes == nil {
		return nil
	}
	return &games.MatchFormat{
		TargetScore:      targetScore,
		TimeLimitSeconds: timeLimitSeconds,
		Notes:            notes,
	}
}

// outcomePtrToStringPtr writes a feed outcome only when it is explicit: the
// zero value means WINNER and stays absent.
func outcomePtrToStringPtr(outcome games.GameFeedOutcome) *string {
	if outcome == "" {
		return nil
	}
	v := string(outcome)
	return &v
}

func stringPtrToOutcome(s *string) games.GameFeedOutcome {
	if s == nil {
		return ""
	}
	return games.GameFeedOutcome(*s)
}

func uuidPtrToStringPtr(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

func slotPtrToStringPtr(s *games.GameSlot) *string {
	if s == nil {
		return nil
	}
	v := string(*s)
	return &v
}

func stringPtrToUUIDPtr(s *string) (*uuid.UUID, error) {
	if s == nil {
		return nil, nil
	}
	id, err := uuid.Parse(*s)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func stringPtrToSlotPtr(s *string) *games.GameSlot {
	if s == nil {
		return nil
	}
	slot := games.GameSlot(*s)
	return &slot
}

func gameFromGameDynamo(item gameDynamo) (games.Game, error) {
	id, err := uuid.Parse(item.ID)
	if err != nil {
		return games.Game{}, err
	}
	eventID, err := uuid.Parse(item.EventID)
	if err != nil {
		return games.Game{}, err
	}
	sideATeamID, err := stringPtrToUUIDPtr(item.SideATeamID)
	if err != nil {
		return games.Game{}, err
	}
	sideBTeamID, err := stringPtrToUUIDPtr(item.SideBTeamID)
	if err != nil {
		return games.Game{}, err
	}
	sideASource, err := stringPtrToUUIDPtr(item.SideASource)
	if err != nil {
		return games.Game{}, err
	}
	sideBSource, err := stringPtrToUUIDPtr(item.SideBSource)
	if err != nil {
		return games.Game{}, err
	}
	nextGameID, err := stringPtrToUUIDPtr(item.NextGameID)
	if err != nil {
		return games.Game{}, err
	}
	loserNextGameID, err := stringPtrToUUIDPtr(item.LoserNextGameID)
	if err != nil {
		return games.Game{}, err
	}
	prevAID, err := stringPtrToUUIDPtr(item.PrevAID)
	if err != nil {
		return games.Game{}, err
	}
	prevBID, err := stringPtrToUUIDPtr(item.PrevBID)
	if err != nil {
		return games.Game{}, err
	}

	return games.Game{
		ID:                id,
		EventID:           eventID,
		GameNo:            item.GameNo,
		Phase:             games.GamePhase(item.Phase),
		Round:             item.Round,
		Seq:               item.Seq,
		Status:            games.GameStatus(item.Status),
		SideA:             games.Side{TeamID: sideATeamID, IsBye: item.SideAIsBye, AdvancedFrom: sideASource, Seed: item.SideASeed},
		SideB:             games.Side{TeamID: sideBTeamID, IsBye: item.SideBIsBye, AdvancedFrom: sideBSource, Seed: item.SideBSeed},
		ScoreA:            item.ScoreA,
		ScoreB:            item.ScoreB,
		ForfeitSide:       stringPtrToSlotPtr(item.ForfeitSide),
		NextGameID:        nextGameID,
		NextGameSlot:      stringPtrToSlotPtr(item.NextGameSlot),
		LoserNextGameID:   loserNextGameID,
		LoserNextGameSlot: stringPtrToSlotPtr(item.LoserNextGameSlot),
		PrevAID:           prevAID,
		PrevBID:           prevBID,
		PrevAOutcome:      stringPtrToOutcome(item.PrevAOutcome),
		PrevBOutcome:      stringPtrToOutcome(item.PrevBOutcome),
		Notes:             item.Notes,
		MatchFormat:       matchFormatFromDynamo(item.MatchTargetScore, item.MatchTimeLimitSeconds, item.MatchFormatNotes),
		StartTime:         item.StartTime,
		Version:           item.Version,
	}, nil
}

// queryGamesForEvent reads the whole GAME# partition for an event. Game SKs
// carry phase/round/seq, not the game UUID, so ID lookups filter in code;
// partitions stay small (a 16-team round robin is 120 games).
func (d *DB) queryGamesForEvent(ctx context.Context, eventID uuid.UUID, consistent bool) ([]gameDynamo, error) {
	var items []gameDynamo
	var startKey map[string]types.AttributeValue

	for {
		out, err := d.dynamoClient.Query(ctx, &dynamodb.QueryInput{
			TableName:              aws.String(d.tableName),
			ConsistentRead:         aws.Bool(consistent),
			KeyConditionExpression: aws.String("PK = :pk"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":pk": &types.AttributeValueMemberS{Value: gamePK(eventID)},
			},
			ExclusiveStartKey: startKey,
		})
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, games.NewTimeoutError("ListGamesForEvent timed out")
			}
			return nil, games.NewFailedToFetchError(fmt.Sprintf("Failed to fetch games for event %q", eventID), err)
		}

		var page []gameDynamo
		if err := attributevalue.UnmarshalListOfMaps(out.Items, &page); err != nil {
			return nil, games.NewFailedToFetchError("Failed to unmarshal games from DB", err)
		}
		items = append(items, page...)

		if len(out.LastEvaluatedKey) == 0 {
			return items, nil
		}
		startKey = out.LastEvaluatedKey
	}
}

func orderGamesQualifyingFirst(items []gameDynamo) {
	phaseRank := func(phase string) int {
		if phase == string(games.GamePhaseQualifying) {
			return 0
		}
		return 1
	}
	sort.SliceStable(items, func(i, j int) bool {
		if phaseRank(items[i].Phase) != phaseRank(items[j].Phase) {
			return phaseRank(items[i].Phase) < phaseRank(items[j].Phase)
		}
		if items[i].Round != items[j].Round {
			return items[i].Round < items[j].Round
		}
		return items[i].Seq < items[j].Seq
	})
}

func (d *DB) GetGameByNumber(ctx context.Context, eventID uuid.UUID, gameNo int) (games.Game, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	items, err := d.queryGamesForEvent(ctx, eventID, false)
	if err != nil {
		return games.Game{}, err
	}

	for _, item := range items {
		if item.GameNo == gameNo {
			game, err := gameFromGameDynamo(item)
			if err != nil {
				return games.Game{}, games.NewFailedToFetchError(fmt.Sprintf("Failed to parse game %d", gameNo), err)
			}
			return game, nil
		}
	}

	return games.Game{}, games.NewGameDoesNotExistError(fmt.Sprintf("Game %d not found for event %q", gameNo, eventID), nil)
}

func (d *DB) ListGamesForEvent(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
	return d.listGamesForEvent(ctx, eventID, false)
}

func (d *DB) ListGamesForEventConsistent(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
	return d.listGamesForEvent(ctx, eventID, true)
}

func (d *DB) listGamesForEvent(ctx context.Context, eventID uuid.UUID, consistent bool) ([]games.Game, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	items, err := d.queryGamesForEvent(ctx, eventID, consistent)
	if err != nil {
		return nil, err
	}

	// 'P' < 'Q' lexically, so PLAYOFF sort keys precede QUALIFYING ones;
	// the schedule always reads QUALIFYING first.
	orderGamesQualifyingFirst(items)

	result := make([]games.Game, 0, len(items))
	for _, item := range items {
		game, err := gameFromGameDynamo(item)
		if err != nil {
			return nil, games.NewFailedToFetchError("Failed to parse games from DB", err)
		}
		result = append(result, game)
	}
	return result, nil
}

// gameWriteChunk is the number of game actions per transaction. A
// TransactWriteItems call carries at most 100 actions; each chunk also carries
// one ConditionCheck on the EVENT item, so 99 rows per chunk.
const gameWriteChunk = 99

// eventQualifyingScheduleCondition is the structural write barrier for a
// qualifying schedule mutation: the caller's event Version must still be
// current and the event must still be QUALIFYING. Once the phase moves to
// PLAYOFFS the qualifying field is frozen.
func eventQualifyingScheduleCondition(expectedVersion int) expression.ConditionBuilder {
	return expression.Name("Version").Equal(expression.Value(expectedVersion)).
		And(expression.Name("Phase").Equal(expression.Value(string(events.EventPhaseQualifying))))
}

// scheduleConditionForPhase extends the schedule guard to the game's phase.
// A PLAYOFF row remains editable while the event is in PLAYOFFS.
func scheduleConditionForPhase(expectedVersion int, phase games.GamePhase) expression.ConditionBuilder {
	if phase == games.GamePhaseQualifying {
		return eventQualifyingScheduleCondition(expectedVersion)
	}
	return expression.Name("Version").Equal(expression.Value(expectedVersion)).
		And(expression.Name("Phase").Equal(expression.Value(string(events.EventPhasePlayoffs))))
}

// eventRosterCondition guards participation writes: the event Version must
// match and the event must still be in a roster-editable phase. Once the phase
// is PLAYOFFS the qualifying field is frozen.
func eventRosterCondition(expectedVersion int) expression.ConditionBuilder {
	editable := expression.Name("Phase").AttributeNotExists().
		Or(expression.Name("Phase").Equal(expression.Value(string(events.EventPhaseSetup)))).
		Or(expression.Name("Phase").Equal(expression.Value(string(events.EventPhaseQualifying))))
	return expression.Name("Version").Equal(expression.Value(expectedVersion)).And(editable)
}

// eventPhase reads the current phase for advisory conflict classification
// after a condition has already failed; the write remains the authority.
func (d *DB) eventPhase(ctx context.Context, eventID uuid.UUID) (events.EventPhase, bool) {
	event, err := d.GetEvent(ctx, eventID)
	if err != nil {
		return "", false
	}
	return event.Phase.NormalizeDefault(), true
}

// qualifyingConflict maps a failed schedule condition to the qualifying lock
// when the event has moved to PLAYOFFS, otherwise to the caller's fallback.
func (d *DB) qualifyingConflict(ctx context.Context, eventID uuid.UUID, cause error, fallback error) error {
	if phase, ok := d.eventPhase(ctx, eventID); ok && phase == events.EventPhasePlayoffs {
		return games.NewQualifyingLockedError(fmt.Sprintf("Event %q qualifying field is locked by a playoff bracket", eventID), cause)
	}
	return fallback
}

// scheduleWriteConflict classifies a failed schedule-guard condition.
func (d *DB) scheduleWriteConflict(ctx context.Context, eventID uuid.UUID, phase games.GamePhase, cause error, fallback error) error {
	if phase == games.GamePhaseQualifying {
		return d.qualifyingConflict(ctx, eventID, cause, fallback)
	}
	return fallback
}

// resultWriteConflict classifies a failed event condition on a result write:
// finalization and a phase change are both conflicts, but only the former is
// the permanent lock.
func (d *DB) resultWriteConflict(ctx context.Context, eventID uuid.UUID, cause error) error {
	if phase, ok := d.eventPhase(ctx, eventID); ok && phase == events.EventPhaseFinalized {
		return games.NewEventFinalizedError(fmt.Sprintf("Event %q is FINALIZED", eventID), cause)
	}
	return games.NewVersionConflictError(fmt.Sprintf("Event %q phase changed concurrently", eventID), cause)
}

func (d *DB) conditionCheckEventSchedule(eventID uuid.UUID, expectedVersion int) types.TransactWriteItem {
	cond := exprMustBuild(expression.NewBuilder().WithCondition(eventQualifyingScheduleCondition(expectedVersion)))
	return types.TransactWriteItem{
		ConditionCheck: &types.ConditionCheck{
			TableName: aws.String(d.tableName),
			Key: map[string]types.AttributeValue{
				"PK": &types.AttributeValueMemberS{Value: eventPK(eventID)},
				"SK": &types.AttributeValueMemberS{Value: eventSK(eventID)},
			},
			ConditionExpression:       cond.Condition(),
			ExpressionAttributeNames:  cond.Names(),
			ExpressionAttributeValues: cond.Values(),
		},
	}
}

func (d *DB) eventScheduleUpdate(eventID uuid.UUID, condition expression.ConditionBuilder, update string, values map[string]types.AttributeValue) types.TransactWriteItem {
	cond := exprMustBuild(expression.NewBuilder().WithCondition(condition))
	for k, v := range cond.Values() {
		values[k] = v
	}
	return types.TransactWriteItem{
		Update: &types.Update{
			TableName: aws.String(d.tableName),
			Key: map[string]types.AttributeValue{
				"PK": &types.AttributeValueMemberS{Value: eventPK(eventID)},
				"SK": &types.AttributeValueMemberS{Value: eventSK(eventID)},
			},
			UpdateExpression:          aws.String(update),
			ConditionExpression:       cond.Condition(),
			ExpressionAttributeNames:  cond.Names(),
			ExpressionAttributeValues: values,
		},
	}
}

func deletableGameCondition(version int) expression.ConditionBuilder {
	deletable := expression.Name("Status").Equal(expression.Value(string(games.GameStatusScheduled))).
		Or(expression.Name("Status").Equal(expression.Value(string(games.GameStatusBye)))).
		Or(expression.Name("Status").Equal(expression.Value(string(games.GameStatusCancelled))))
	return expression.Name("Version").Equal(expression.Value(version)).And(deletable)
}

func cancellationFailed(reasons []types.CancellationReason, index int) bool {
	return index < len(reasons) && reasons[index].Code != nil && *reasons[index].Code == "ConditionalCheckFailed"
}

// cancellationConflict reports a row lost either its condition or the
// transaction race. Both mean the caller's read is stale.
func cancellationConflict(reasons []types.CancellationReason, index int) bool {
	if index >= len(reasons) || reasons[index].Code == nil {
		return false
	}
	switch *reasons[index].Code {
	case "ConditionalCheckFailed", "TransactionConflict":
		return true
	default:
		return false
	}
}

func (d *DB) writeGameTransaction(ctx context.Context, items []types.TransactWriteItem) error {
	_, err := d.dynamoClient.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: items})
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return games.NewTimeoutError("game transaction timed out")
	}
	return games.NewFailedToWriteError("Failed TransactWriteItems call", err)
}

// CreateGames writes a generated schedule in chunked transactions. Puts are
// conditional on (attribute_not_exists(Status) OR Status = SCHEDULED), so a
// preserved result row blocks its slot instead of being overwritten, while a
// leftover unplayed row from an earlier partial replace can be replaced. Each
// chunk also ConditionChecks the EVENT item at epochVersion, so a concurrent
// schedule writer that bumps the event Version between chunks stops the batch
// there. Chunks are atomic individually, not as a group: a failure stops at
// that chunk and earlier chunks stay written. The caller aborts; a later
// replace sweeps the unplayed leftovers and preserves results.
func (d *DB) CreateGames(ctx context.Context, eventID uuid.UUID, epochVersion int, gameList []games.Game) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if len(gameList) == 0 {
		return nil
	}

	// Validate the whole schedule before the first transaction: a malformed
	// row must never leave earlier chunks written.
	for _, game := range gameList {
		if err := game.Validate(); err != nil {
			return err
		}
	}

	putCondition := exprMustBuild(expression.NewBuilder().WithCondition(
		expression.Name("Status").AttributeNotExists().
			Or(expression.Name("Status").Equal(expression.Value(string(games.GameStatusScheduled)))),
	))

	pending := make([]types.TransactWriteItem, 0, gameWriteChunk)
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		items := make([]types.TransactWriteItem, 0, len(pending)+1)
		items = append(items, d.conditionCheckEventSchedule(eventID, epochVersion))
		items = append(items, pending...)
		if err := d.writeGameTransaction(ctx, items); err != nil {
			var canceled *types.TransactionCanceledException
			if errors.As(err, &canceled) {
				reasons := canceled.CancellationReasons
				if cancellationFailed(reasons, 0) {
					return games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err)
				}
				return games.NewSlotOccupiedError("A game slot is held by a recorded result or a concurrent game", err)
			}
			return err
		}
		pending = pending[:0]
		return nil
	}

	for _, game := range gameList {
		item, err := attributevalue.MarshalMap(newGameDynamo(game))
		if err != nil {
			return games.NewFailedToTranslateToDBModelError("Failed to convert Game to gameDynamo", err)
		}
		pending = append(pending, types.TransactWriteItem{
			Put: &types.Put{
				TableName:                 aws.String(d.tableName),
				Item:                      item,
				ConditionExpression:       putCondition.Condition(),
				ExpressionAttributeNames:  putCondition.Names(),
				ExpressionAttributeValues: putCondition.Values(),
			},
		})
		if len(pending) == gameWriteChunk {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

// DeleteGames deletes the named unplayed games in chunked transactions. The
// rows are resolved from a pre-delete read and every delete is conditional on
// that row's Version and on it still being SCHEDULED/BYE/CANCELLED, so a
// result recorded after the read fails the transaction instead of being
// destroyed. A target row that already holds a result at pre-read time is
// refused before any chunk runs. Chunks are atomic individually, not as a
// group: a failure stops at that chunk and earlier chunks stay deleted. That
// partial state is recoverable: the surviving rows are all still listed and a
// later replace sweeps the unplayed leftovers (a result is never part of a
// delete set).
func (d *DB) DeleteGames(ctx context.Context, eventID uuid.UUID, epochVersion int, gameNos []int) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if len(gameNos) == 0 {
		return nil
	}

	items, err := d.queryGamesForEvent(ctx, eventID, false)
	if err != nil {
		return err
	}

	target := make(map[int]struct{}, len(gameNos))
	for _, gameNo := range gameNos {
		target[gameNo] = struct{}{}
	}

	for _, item := range items {
		if _, ok := target[item.GameNo]; !ok {
			continue
		}
		if !games.GameStatus(item.Status).Deletable() {
			return games.NewVersionConflictError(fmt.Sprintf("Game %d holds a result and cannot be deleted", item.GameNo), nil)
		}
	}

	pending := make([]types.TransactWriteItem, 0, gameWriteChunk)
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		items := make([]types.TransactWriteItem, 0, len(pending)+1)
		items = append(items, d.conditionCheckEventSchedule(eventID, epochVersion))
		items = append(items, pending...)
		if err := d.writeGameTransaction(ctx, items); err != nil {
			var canceled *types.TransactionCanceledException
			if errors.As(err, &canceled) {
				reasons := canceled.CancellationReasons
				if cancellationFailed(reasons, 0) {
					return games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err)
				}
				return games.NewVersionConflictError("A game in the delete set changed concurrently (a result may have landed)", err)
			}
			return err
		}
		pending = pending[:0]
		return nil
	}

	for _, item := range items {
		if _, ok := target[item.GameNo]; !ok {
			continue
		}
		cond := exprMustBuild(expression.NewBuilder().WithCondition(deletableGameCondition(item.Version)))
		pending = append(pending, types.TransactWriteItem{
			Delete: &types.Delete{
				TableName: aws.String(d.tableName),
				Key: map[string]types.AttributeValue{
					"PK": &types.AttributeValueMemberS{Value: item.PK},
					"SK": &types.AttributeValueMemberS{Value: item.SK},
				},
				ConditionExpression:       cond.Condition(),
				ExpressionAttributeNames:  cond.Names(),
				ExpressionAttributeValues: cond.Values(),
			},
		})
		if len(pending) == gameWriteChunk {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

// BeginScheduleWrite is the epoch grant for a multi-step schedule write. The
// successful event update is the single authorization to proceed: another
// schedule writer can only pass by bumping Version again, which invalidates
// every later epoch-conditioned step of this write. It writes no games.
func (d *DB) BeginScheduleWrite(ctx context.Context, eventID uuid.UUID, expectedVersion int) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	update := "SET ScheduleGeneration = if_not_exists(ScheduleGeneration, :zero) + :one, Version = Version + :one"
	item := d.eventScheduleUpdate(eventID, scheduleConditionForPhase(expectedVersion, games.GamePhaseQualifying), update, map[string]types.AttributeValue{
		":zero": &types.AttributeValueMemberN{Value: "0"},
		":one":  &types.AttributeValueMemberN{Value: "1"},
	})

	if err := d.writeGameTransaction(ctx, []types.TransactWriteItem{item}); err != nil {
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			return 0, d.qualifyingConflict(ctx, eventID, err,
				games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err))
		}
		return 0, err
	}
	return expectedVersion + 1, nil
}

// ReserveGameNumbers advances the event's LastGameNo high-water mark in the
// same transaction as the Version CAS. The high-water mark never moves
// backwards, so deleted game numbers are never reissued. It returns the new
// event Version.
func (d *DB) ReserveGameNumbers(ctx context.Context, eventID uuid.UUID, expectedVersion int, lastGameNo int) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	condition := eventQualifyingScheduleCondition(expectedVersion).
		And(expression.Name("LastGameNo").AttributeNotExists().
			Or(expression.Name("LastGameNo").LessThanEqual(expression.Value(lastGameNo))))
	update := "SET LastGameNo = :lastGameNo, Version = Version + :one"
	item := d.eventScheduleUpdate(eventID, condition, update, map[string]types.AttributeValue{
		":one":        &types.AttributeValueMemberN{Value: "1"},
		":lastGameNo": &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", lastGameNo)},
	})

	if err := d.writeGameTransaction(ctx, []types.TransactWriteItem{item}); err != nil {
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			return 0, games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err)
		}
		return 0, err
	}
	return expectedVersion + 1, nil
}

// CreateScheduledGame folds the schedule guard and the row write into one
// transaction: the event update (Version CAS, QUALIFYING phase,
// ScheduleGeneration +1, LastGameNo = the minted number) and the conditional
// put happen together or not at all. A concurrent schedule writer that
// committed first leaves the Version stale, so the whole transaction fails
// rather than minting a duplicate gameNo. The put requires an empty slot.
func (d *DB) CreateScheduledGame(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	if err := game.Validate(); err != nil {
		return err
	}
	item, err := attributevalue.MarshalMap(newGameDynamo(game))
	if err != nil {
		return games.NewFailedToTranslateToDBModelError("Failed to convert Game to gameDynamo", err)
	}

	condition := scheduleConditionForPhase(expectedVersion, game.Phase).
		And(expression.Name("LastGameNo").AttributeNotExists().
			Or(expression.Name("LastGameNo").LessThan(expression.Value(game.GameNo))))
	update := "SET ScheduleGeneration = if_not_exists(ScheduleGeneration, :zero) + :one, Version = Version + :one, LastGameNo = :gameNo"
	eventItem := d.eventScheduleUpdate(eventID, condition, update, map[string]types.AttributeValue{
		":zero":   &types.AttributeValueMemberN{Value: "0"},
		":one":    &types.AttributeValueMemberN{Value: "1"},
		":gameNo": &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", game.GameNo)},
	})

	putCondition := exprMustBuild(expression.NewBuilder().WithCondition(
		expression.Name("PK").AttributeNotExists(),
	))
	gameItem := types.TransactWriteItem{
		Put: &types.Put{
			TableName:                 aws.String(d.tableName),
			Item:                      item,
			ConditionExpression:       putCondition.Condition(),
			ExpressionAttributeNames:  putCondition.Names(),
			ExpressionAttributeValues: putCondition.Values(),
		},
	}

	if err := d.writeGameTransaction(ctx, []types.TransactWriteItem{eventItem, gameItem}); err != nil {
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			reasons := canceled.CancellationReasons
			if cancellationFailed(reasons, 0) {
				return d.scheduleWriteConflict(ctx, eventID, game.Phase, err,
					games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err))
			}
			return games.NewSlotOccupiedError(fmt.Sprintf("Game slot round %d seq %d is already occupied", game.Round, game.Seq), err)
		}
		return err
	}
	return nil
}

// DeleteScheduledGame folds the schedule guard and the row delete into one
// transaction. The delete is conditional on the row's stored Version and on
// it still being SCHEDULED/BYE/CANCELLED, so a result recorded after the read
// makes the whole transaction fail.
func (d *DB) DeleteScheduledGame(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	if !game.Status.Deletable() {
		return games.NewVersionConflictError(fmt.Sprintf("Game %d holds a result and cannot be deleted", game.GameNo), nil)
	}

	update := "SET ScheduleGeneration = if_not_exists(ScheduleGeneration, :zero) + :one, Version = Version + :one"
	eventItem := d.eventScheduleUpdate(eventID, scheduleConditionForPhase(expectedVersion, game.Phase), update, map[string]types.AttributeValue{
		":zero": &types.AttributeValueMemberN{Value: "0"},
		":one":  &types.AttributeValueMemberN{Value: "1"},
	})

	cond := exprMustBuild(expression.NewBuilder().WithCondition(deletableGameCondition(game.Version)))
	gameItem := types.TransactWriteItem{
		Delete: &types.Delete{
			TableName: aws.String(d.tableName),
			Key: map[string]types.AttributeValue{
				"PK": &types.AttributeValueMemberS{Value: gamePK(game.EventID)},
				"SK": &types.AttributeValueMemberS{Value: gameSK(game.Phase, game.Round, game.Seq)},
			},
			ConditionExpression:       cond.Condition(),
			ExpressionAttributeNames:  cond.Names(),
			ExpressionAttributeValues: cond.Values(),
		},
	}

	if err := d.writeGameTransaction(ctx, []types.TransactWriteItem{eventItem, gameItem}); err != nil {
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			reasons := canceled.CancellationReasons
			if cancellationFailed(reasons, 0) {
				return d.scheduleWriteConflict(ctx, eventID, game.Phase, err,
					games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err))
			}
			return games.NewVersionConflictError(fmt.Sprintf("Game %d changed concurrently (a result may have landed)", game.GameNo), err)
		}
		return err
	}
	return nil
}

// UpdateGameScheduleChecked folds the schedule guard and the schedule edit
// into one transaction. A non-moving PLAYOFF edit is a narrow metadata update:
// only StartTime, Notes, MatchFormat, and the row Version can change, so a
// caller cannot rebuild bracket sides or feeder links through this port. A
// qualifying edit writes the full row because round/seq and sides are editable
// there, but its conditions still require an unplayed SCHEDULED row with the
// same identity and stored version.
func (d *DB) UpdateGameScheduleChecked(ctx context.Context, eventID uuid.UUID, expectedVersion int, stored, updated games.Game) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	if stored.EventID != eventID {
		return games.NewInvalidScheduleError("schedule update event does not match the game event", nil)
	}
	if err := games.ValidateScheduleUpdate(stored, updated); err != nil {
		return err
	}
	if err := updated.Validate(); err != nil {
		return err
	}

	update := "SET ScheduleGeneration = if_not_exists(ScheduleGeneration, :zero) + :one, Version = Version + :one"
	eventItem := d.eventScheduleUpdate(eventID, scheduleConditionForPhase(expectedVersion, stored.Phase), update, map[string]types.AttributeValue{
		":zero": &types.AttributeValueMemberN{Value: "0"},
		":one":  &types.AttributeValueMemberN{Value: "1"},
	})

	moving := gameSK(stored.Phase, stored.Round, stored.Seq) != gameSK(updated.Phase, updated.Round, updated.Seq)
	if stored.Phase == games.GamePhasePlayoff {
		// ValidateScheduleUpdate guarantees a playoff update is non-moving.
		return d.updatePlayoffScheduleMetadata(ctx, eventID, eventItem, stored, updated)
	}

	item, err := attributevalue.MarshalMap(newGameDynamo(updated))
	if err != nil {
		return games.NewFailedToTranslateToDBModelError("Failed to convert Game to gameDynamo", err)
	}

	transactItems := []types.TransactWriteItem{eventItem}
	putIndex := 1
	if moving {
		moveFrom := exprMustBuild(expression.NewBuilder().WithCondition(
			expression.Name("Version").Equal(expression.Value(stored.Version)).
				And(expression.Name("GameNo").Equal(expression.Value(stored.GameNo))).
				And(expression.Name("Status").Equal(expression.Value(string(games.GameStatusScheduled))))))
		transactItems = append(transactItems, types.TransactWriteItem{
			Delete: &types.Delete{
				TableName: aws.String(d.tableName),
				Key: map[string]types.AttributeValue{
					"PK": &types.AttributeValueMemberS{Value: gamePK(stored.EventID)},
					"SK": &types.AttributeValueMemberS{Value: gameSK(stored.Phase, stored.Round, stored.Seq)},
				},
				ConditionExpression:       moveFrom.Condition(),
				ExpressionAttributeNames:  moveFrom.Names(),
				ExpressionAttributeValues: moveFrom.Values(),
			},
		})
		putIndex = 2
	}

	putCondition := exprMustBuild(expression.NewBuilder().
		WithCondition(existingEntityVersionConditional(updated.Version).
			And(expression.Name("GameNo").Equal(expression.Value(updated.GameNo))).
			And(expression.Name("Status").Equal(expression.Value(string(games.GameStatusScheduled))))))
	if moving {
		// The destination must be free; the old row is removed in the same
		// transaction, so it cannot block its own replacement.
		putCondition = exprMustBuild(expression.NewBuilder().
			WithCondition(expression.Name("PK").AttributeNotExists()))
	}
	transactItems = append(transactItems, types.TransactWriteItem{
		Put: &types.Put{
			TableName:                 aws.String(d.tableName),
			Item:                      item,
			ConditionExpression:       putCondition.Condition(),
			ExpressionAttributeNames:  putCondition.Names(),
			ExpressionAttributeValues: putCondition.Values(),
		},
	})

	if err := d.writeGameTransaction(ctx, transactItems); err != nil {
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			reasons := canceled.CancellationReasons
			if cancellationFailed(reasons, 0) {
				return d.scheduleWriteConflict(ctx, eventID, stored.Phase, err,
					games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err))
			}
			if cancellationFailed(reasons, putIndex) {
				if moving {
					return games.NewSlotOccupiedError(fmt.Sprintf("Round %d seq %d is already occupied", updated.Round, updated.Seq), err)
				}
				return games.NewVersionConflictError(fmt.Sprintf("Game %d changed concurrently or is no longer SCHEDULED", updated.GameNo), err)
			}
			return games.NewVersionConflictError(fmt.Sprintf("Game %d changed concurrently", updated.GameNo), err)
		}
		return err
	}
	return nil
}

// updatePlayoffScheduleMetadata writes only the metadata fields a bracket row
// owns: start time, notes, match format, and the row version. Identity, sides,
// round/seq, and feeder links are never part of the update expression.
func (d *DB) updatePlayoffScheduleMetadata(ctx context.Context, eventID uuid.UUID, eventItem types.TransactWriteItem, stored, updated games.Game) error {
	setParts := []string{"#version = :newVersion"}
	removeParts := []string{}
	attributeNames := map[string]string{
		"#version":               "Version",
		"#startTime":             "StartTime",
		"#notes":                 "Notes",
		"#matchTargetScore":      "MatchTargetScore",
		"#matchTimeLimitSeconds": "MatchTimeLimitSeconds",
		"#matchFormatNotes":      "MatchFormatNotes",
		"#storedVersion":         "Version",
		"#gameNo":                "GameNo",
		"#status":                "Status",
		"#phase":                 "Phase",
		"#round":                 "Round",
		"#seq":                   "Seq",
	}
	values := map[string]types.AttributeValue{
		":storedVersion": &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", stored.Version)},
		":newVersion":    &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", updated.Version)},
		":gameNo":        &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", stored.GameNo)},
		":scheduled":     &types.AttributeValueMemberS{Value: string(games.GameStatusScheduled)},
		":playoff":       &types.AttributeValueMemberS{Value: string(games.GamePhasePlayoff)},
		":round":         &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", stored.Round)},
		":seq":           &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", stored.Seq)},
	}

	setOptionalTime := func(name, valueName string, value *time.Time) {
		if value == nil {
			removeParts = append(removeParts, name)
			return
		}
		values[valueName] = &types.AttributeValueMemberS{Value: value.UTC().Format(time.RFC3339Nano)}
		setParts = append(setParts, name+" = "+valueName)
	}
	setOptionalString := func(name, valueName string, value *string) {
		if value == nil {
			removeParts = append(removeParts, name)
			return
		}
		values[valueName] = &types.AttributeValueMemberS{Value: *value}
		setParts = append(setParts, name+" = "+valueName)
	}
	setOptionalInt := func(name, valueName string, value *int) {
		if value == nil {
			removeParts = append(removeParts, name)
			return
		}
		values[valueName] = &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", *value)}
		setParts = append(setParts, name+" = "+valueName)
	}

	setOptionalTime("#startTime", ":startTime", updated.StartTime)
	setOptionalString("#notes", ":notes", updated.Notes)
	if updated.MatchFormat == nil {
		removeParts = append(removeParts, "#matchTargetScore", "#matchTimeLimitSeconds", "#matchFormatNotes")
	} else {
		setOptionalInt("#matchTargetScore", ":matchTargetScore", updated.MatchFormat.TargetScore)
		setOptionalInt("#matchTimeLimitSeconds", ":matchTimeLimitSeconds", updated.MatchFormat.TimeLimitSeconds)
		setOptionalString("#matchFormatNotes", ":matchFormatNotes", updated.MatchFormat.Notes)
	}

	updateExpression := "SET " + strings.Join(setParts, ", ")
	if len(removeParts) > 0 {
		updateExpression += " REMOVE " + strings.Join(removeParts, ", ")
	}

	conditionExpression := "#storedVersion = :storedVersion AND #gameNo = :gameNo AND #status = :scheduled AND #phase = :playoff AND #round = :round AND #seq = :seq"

	gameItem := types.TransactWriteItem{
		Update: &types.Update{
			TableName: aws.String(d.tableName),
			Key: map[string]types.AttributeValue{
				"PK": &types.AttributeValueMemberS{Value: gamePK(stored.EventID)},
				"SK": &types.AttributeValueMemberS{Value: gameSK(stored.Phase, stored.Round, stored.Seq)},
			},
			UpdateExpression:          aws.String(updateExpression),
			ConditionExpression:       aws.String(conditionExpression),
			ExpressionAttributeNames:  attributeNames,
			ExpressionAttributeValues: values,
		},
	}

	if err := d.writeGameTransaction(ctx, []types.TransactWriteItem{eventItem, gameItem}); err != nil {
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			reasons := canceled.CancellationReasons
			if cancellationFailed(reasons, 0) {
				return d.scheduleWriteConflict(ctx, eventID, stored.Phase, err,
					games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err))
			}
			return games.NewVersionConflictError(fmt.Sprintf("Game %d changed concurrently or is no longer SCHEDULED", updated.GameNo), err)
		}
		return err
	}
	return nil
}

// UpdateGameResultAdvancing writes a result plus every downstream slot fill
// and the optional champion write in one transaction:
//
//   - the EVENT row is guarded not FINALIZED (a ConditionCheck, or the
//     champion Update's condition when one is present),
//   - the result row is a conditional put (Version + GameNo, as in
//     UpdateGameChecked),
//   - each target row is a conditional put of the caller's fresh read with its
//     slot filled and its Version bumped,
//   - a champion Set/Clear is an EVENT-row update in the same transaction.
//
// A downstream row that changed after the caller's read fails its Version
// condition, so the whole transaction (result included) rolls back. That is
// deliberate: advancing on top of a stale target would clobber an admin edit.
func (d *DB) UpdateGameResultAdvancing(ctx context.Context, eventID uuid.UUID, game games.Game, advances []games.ResultAdvancement, champion games.ChampionChange) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	if champion.Set != nil && champion.Clear {
		return games.NewInvalidGameResultError("champion change cannot both set and clear", nil)
	}

	dynamoItem := newGameDynamo(game)
	item, err := attributevalue.MarshalMap(dynamoItem)
	if err != nil {
		return games.NewFailedToTranslateToDBModelError("Failed to convert Game to gameDynamo", err)
	}

	putExpr := exprMustBuild(expression.NewBuilder().
		WithCondition(existingEntityVersionConditional(dynamoItem.Version).
			And(expression.Name("GameNo").Equal(expression.Value(dynamoItem.GameNo)))))

	// Every result write bumps the EVENT Version in the same transaction and
	// requires the event to still be in PLAYOFFS. A concurrent finalize's
	// read-then-Put must fail if a result landed after finalize read the
	// games. DynamoDB allows at most one operation per row, so the EVENT
	// action is a single Update carrying the phase condition plus the optional
	// champion change. It is always index 0; the result put is index 1 and
	// target puts start at index 2.
	eventCondition := expression.Name("PK").AttributeExists().
		And(expression.Name("Phase").Equal(expression.Value(string(events.EventPhasePlayoffs))))
	values := map[string]types.AttributeValue{
		":one": &types.AttributeValueMemberN{Value: "1"},
	}
	update := "SET Version = Version + :one"
	if champion.Set != nil {
		update = "SET ChampionTeamID = :champion, Version = Version + :one"
		values[":champion"] = &types.AttributeValueMemberS{Value: champion.Set.String()}
	} else if champion.Clear {
		update = "REMOVE ChampionTeamID ADD Version :one"
	}
	transactItems := make([]types.TransactWriteItem, 0, len(advances)+2)
	transactItems = append(transactItems, d.eventScheduleUpdate(eventID, eventCondition, update, values))

	transactItems = append(transactItems, types.TransactWriteItem{
		Put: &types.Put{
			TableName:                 aws.String(d.tableName),
			Item:                      item,
			ConditionExpression:       putExpr.Condition(),
			ExpressionAttributeNames:  putExpr.Names(),
			ExpressionAttributeValues: putExpr.Values(),
		},
	})

	// Target puts start at index 2. Their indexes are computed from the item
	// list so the cancellation mapping never hardcodes past the first two.
	targetStart := len(transactItems)
	for _, advance := range advances {
		target := advance.Target
		// The caller keeps the target's fresh-read Version; the write bumps
		// it, and existingEntityVersionConditional expects the new version.
		target.Version = advance.TargetVersion + 1
		targetItem, err := attributevalue.MarshalMap(newGameDynamo(target))
		if err != nil {
			return games.NewFailedToTranslateToDBModelError("Failed to convert target Game to gameDynamo", err)
		}
		targetExpr := exprMustBuild(expression.NewBuilder().
			WithCondition(existingEntityVersionConditional(target.Version).
				And(expression.Name("GameNo").Equal(expression.Value(target.GameNo)))))
		transactItems = append(transactItems, types.TransactWriteItem{
			Put: &types.Put{
				TableName:                 aws.String(d.tableName),
				Item:                      targetItem,
				ConditionExpression:       targetExpr.Condition(),
				ExpressionAttributeNames:  targetExpr.Names(),
				ExpressionAttributeValues: targetExpr.Values(),
			},
		})
	}

	_, err = d.dynamoClient.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: transactItems,
	})
	if err != nil {
		var transactionFailedErr *types.TransactionCanceledException
		if errors.As(err, &transactionFailedErr) {
			reasons := transactionFailedErr.CancellationReasons
			if cancellationFailed(reasons, 0) {
				return d.resultWriteConflict(ctx, eventID, err)
			}
			if cancellationConflict(reasons, 1) {
				return games.NewVersionConflictError(fmt.Sprintf("Game %d changed concurrently", game.GameNo), err)
			}
			for i := targetStart; i < targetStart+len(advances); i++ {
				if cancellationConflict(reasons, i) {
					return games.NewVersionConflictError("A downstream game changed concurrently; refetch and retry", err)
				}
			}
			return games.NewFailedToWriteError("Game result transaction failed", err)
		} else if errors.Is(err, context.DeadlineExceeded) {
			return games.NewTimeoutError("UpdateGameResultAdvancing timed out")
		}
		return games.NewFailedToWriteError("Failed TransactWriteItems call", err)
	}

	return nil
}

func (d *DB) UpdateGameChecked(ctx context.Context, eventID uuid.UUID, game games.Game) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	dynamoItem := newGameDynamo(game)
	item, err := attributevalue.MarshalMap(dynamoItem)
	if err != nil {
		return games.NewFailedToTranslateToDBModelError("Failed to convert Game to gameDynamo", err)
	}

	// Bump the event Version in the same transaction as the game write. That
	// makes a concurrent finalize's read-then-Put fail if a result changed
	// after finalize read the games, and keeps the phase barrier
	// structural. Result writes do not need to CAS on the event Version
	// themselves: two simultaneous results may both succeed, but each bumps
	// the event and therefore invalidates any in-flight finalize.
	// The phase condition freezes qualifying writes once a bracket exists.
	eventCondition := expression.Name("PK").AttributeExists().
		And(expression.Name("Phase").Equal(expression.Value(string(events.EventPhaseQualifying))))
	eventItem := d.eventScheduleUpdate(eventID, eventCondition, "SET Version = Version + :one", map[string]types.AttributeValue{
		":one": &types.AttributeValueMemberN{Value: "1"},
	})

	// A result never changes the row's (phase, round, seq) key, so this is a
	// plain conditional put. The row Version condition rejects a concurrent
	// result edit; and the GameNo equality rejects a row regenerated at the
	// same slot, which is a different game that happens to carry the same
	// Version. Schedule edits (which may move the key) go through
	// UpdateGameScheduleChecked.
	putExpr := exprMustBuild(expression.NewBuilder().
		WithCondition(existingEntityVersionConditional(dynamoItem.Version).
			And(expression.Name("GameNo").Equal(expression.Value(dynamoItem.GameNo)))))
	transactItems := []types.TransactWriteItem{
		eventItem,
		{
			Put: &types.Put{
				TableName:                 aws.String(d.tableName),
				Item:                      item,
				ConditionExpression:       putExpr.Condition(),
				ExpressionAttributeNames:  putExpr.Names(),
				ExpressionAttributeValues: putExpr.Values(),
			},
		},
	}

	_, err = d.dynamoClient.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: transactItems,
	})
	if err != nil {
		var transactionFailedErr *types.TransactionCanceledException
		if errors.As(err, &transactionFailedErr) {
			reasons := transactionFailedErr.CancellationReasons
			// Index 0 is the event precondition (phase or version); index 1
			// is the game version condition.
			if cancellationFailed(reasons, 0) {
				return d.qualifyingConflict(ctx, eventID, err,
					d.resultWriteConflict(ctx, eventID, err))
			}
			if cancellationFailed(reasons, 1) {
				return games.NewVersionConflictError(fmt.Sprintf("Game %d changed concurrently", game.GameNo), err)
			}
			return games.NewFailedToWriteError("Game checked-update transaction failed", err)
		} else if errors.Is(err, context.DeadlineExceeded) {
			return games.NewTimeoutError("UpdateGameChecked timed out")
		} else {
			return games.NewFailedToWriteError("Failed TransactWriteItems call", err)
		}
	}

	return nil
}

// UpdateGameFormatChecked rewrites only the display match format. It is still
// an event-scoped mutation: the event Version and the game's required phase
// are checked atomically, and the event Version advances with the row write.
// The row condition rejects a stale read or a row regenerated at the same
// slot.
func (d *DB) UpdateGameFormatChecked(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	if game.EventID != eventID {
		return games.NewInvalidScheduleError("game event does not match the requested event", nil)
	}
	if err := game.Validate(); err != nil {
		return err
	}

	item, err := attributevalue.MarshalMap(newGameDynamo(game))
	if err != nil {
		return games.NewFailedToTranslateToDBModelError("Failed to convert Game to gameDynamo", err)
	}

	eventItem := d.eventScheduleUpdate(eventID, scheduleConditionForPhase(expectedVersion, game.Phase),
		"SET Version = Version + :one", map[string]types.AttributeValue{
			":one": &types.AttributeValueMemberN{Value: "1"},
		})

	putExpr := exprMustBuild(expression.NewBuilder().
		WithCondition(existingEntityVersionConditional(game.Version).
			And(expression.Name("GameNo").Equal(expression.Value(game.GameNo)))))

	_, err = d.dynamoClient.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: []types.TransactWriteItem{
			eventItem,
			{
				Put: &types.Put{
					TableName:                 aws.String(d.tableName),
					Item:                      item,
					ConditionExpression:       putExpr.Condition(),
					ExpressionAttributeNames:  putExpr.Names(),
					ExpressionAttributeValues: putExpr.Values(),
				},
			},
		},
	})
	if err != nil {
		var transactionFailedErr *types.TransactionCanceledException
		if errors.As(err, &transactionFailedErr) {
			reasons := transactionFailedErr.CancellationReasons
			if cancellationFailed(reasons, 0) {
				if phase, ok := d.eventPhase(ctx, eventID); ok && phase == events.EventPhaseFinalized {
					return games.NewEventFinalizedError(fmt.Sprintf("Event %q is FINALIZED", eventID), err)
				}
				return d.scheduleWriteConflict(ctx, eventID, game.Phase, err,
					games.NewVersionConflictError(fmt.Sprintf("Event %q phase changed concurrently", eventID), err))
			}
			if cancellationFailed(reasons, 1) {
				return games.NewVersionConflictError(fmt.Sprintf("Game %d changed concurrently", game.GameNo), err)
			}
			return games.NewFailedToWriteError("Game format transaction failed", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return games.NewTimeoutError("UpdateGameFormatChecked timed out")
		}
		return games.NewFailedToWriteError("Failed TransactWriteItems call", err)
	}

	return nil
}
