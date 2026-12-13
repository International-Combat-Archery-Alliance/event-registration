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

// gameDynamo carries no GSI1PK/GSI1SK: only EVENT masters, TEAM masters, and
// CIRCUIT items (master/membership/contribution) carry GSI attributes
// (RFC-0001/0002 GSI rule). The struct shape makes poisoning the GSI1
// events-list query impossible.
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

// gamePK places a qualifying row in its revision-scoped partition so staged
// revisions never share an access path with active reads. PLAYOFF rows live in
// one revision-independent partition.
func gamePK(eventID uuid.UUID, phase games.GamePhase, revision int) string {
	if phase == games.GamePhasePlayoff {
		return fmt.Sprintf("%s#%s#P", gameEntityName, eventID)
	}
	return fmt.Sprintf("%s#%s#Q#%d", gameEntityName, eventID, revision)
}

func gameSK(phase games.GamePhase, round, seq int) string {
	return fmt.Sprintf("%s#%s#%02d#%02d", gameEntityName, phase, round, seq)
}

func newGameDynamo(game games.Game) gameDynamo {
	return gameDynamo{
		PK:                    gamePK(game.EventID, game.Phase, game.Revision),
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

func gameFromGameDynamo(item gameDynamo, revision int) (games.Game, error) {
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
		Revision:          revision,
	}, nil
}

// queryGamePartition reads one bounded revision partition end to end. Game SKs
// carry phase/round/seq, not the game UUID, so ID lookups filter in code;
// partitions stay small (a 16-team round robin is 120 games).
func (d *DB) queryGamePartition(ctx context.Context, pk string, consistent bool) ([]gameDynamo, error) {
	var items []gameDynamo
	var startKey map[string]types.AttributeValue

	for {
		out, err := d.dynamoClient.Query(ctx, &dynamodb.QueryInput{
			TableName:              aws.String(d.tableName),
			ConsistentRead:         aws.Bool(consistent),
			KeyConditionExpression: aws.String("PK = :pk"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":pk": &types.AttributeValueMemberS{Value: pk},
			},
			ExclusiveStartKey: startKey,
		})
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, games.NewTimeoutError("ListGamesForEvent timed out")
			}
			return nil, games.NewFailedToFetchError("Failed to fetch games", err)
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

// queryGamesForActiveRevision reads exactly the revision named by the caller
// plus every PLAYOFF row. The caller must read the event (and thus the active
// revision) first, so a commit cannot mix two revisions in one logical read.
func (d *DB) queryGamesForActiveRevision(ctx context.Context, eventID uuid.UUID, revision int, consistent bool) ([]gameDynamo, error) {
	qualifying, err := d.queryGamePartition(ctx, gamePK(eventID, games.GamePhaseQualifying, revision), consistent)
	if err != nil {
		return nil, err
	}
	playoff, err := d.queryGamePartition(ctx, gamePK(eventID, games.GamePhasePlayoff, 0), consistent)
	if err != nil {
		return nil, err
	}
	return append(qualifying, playoff...), nil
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

	event, err := d.getEvent(ctx, eventID, false)
	if err != nil {
		var eventErr *events.Error
		if errors.As(err, &eventErr) && eventErr.Reason == events.REASON_EVENT_DOES_NOT_EXIST {
			return games.Game{}, games.NewGameDoesNotExistError(fmt.Sprintf("Game %d not found for event %q", gameNo, eventID), err)
		}
		return games.Game{}, err
	}

	items, err := d.queryGamesForActiveRevision(ctx, eventID, event.ActiveQualifyingRevision, false)
	if err != nil {
		return games.Game{}, err
	}

	for _, item := range items {
		if item.GameNo == gameNo {
			revision := 0
			if item.Phase == string(games.GamePhaseQualifying) {
				revision = event.ActiveQualifyingRevision
			}
			game, err := gameFromGameDynamo(item, revision)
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

	// Read the event (and therefore the active revision) before its snapshot.
	event, err := d.getEvent(ctx, eventID, consistent)
	if err != nil {
		return nil, err
	}

	items, err := d.queryGamesForActiveRevision(ctx, eventID, event.ActiveQualifyingRevision, consistent)
	if err != nil {
		return nil, err
	}

	// 'P' < 'Q' lexically, so PLAYOFF sort keys precede QUALIFYING ones;
	// the schedule always reads QUALIFYING first.
	orderGamesQualifyingFirst(items)

	result := make([]games.Game, 0, len(items))
	for _, item := range items {
		revision := 0
		if item.Phase == string(games.GamePhaseQualifying) {
			revision = event.ActiveQualifyingRevision
		}
		game, err := gameFromGameDynamo(item, revision)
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

// activeQualifyingRevisionCondition treats a missing attribute as revision
// zero, the backwards-compatible interpretation of events written before the
// revision write model existed.
func activeQualifyingRevisionCondition(revision int) expression.ConditionBuilder {
	name := expression.Name("ActiveQualifyingRevision")
	if revision == 0 {
		return name.AttributeNotExists().Or(name.Equal(expression.Value(0)))
	}
	return name.Equal(expression.Value(revision))
}

// eventQualifyingScheduleCondition is the structural write barrier for a
// qualifying schedule mutation: the caller's event Version must still be
// current, the event must still be QUALIFYING, and it must still be based on
// the row revision the caller read. Once the phase moves to PLAYOFFS the
// qualifying field is frozen.
func eventQualifyingScheduleCondition(expectedVersion int, revision int) expression.ConditionBuilder {
	return expression.Name("Version").Equal(expression.Value(expectedVersion)).
		And(expression.Name("Phase").Equal(expression.Value(string(events.EventPhaseQualifying)))).
		And(activeQualifyingRevisionCondition(revision))
}

// scheduleConditionForPhase extends the schedule guard to the game's phase.
// A PLAYOFF row remains editable while the event is in PLAYOFFS.
func scheduleConditionForPhase(expectedVersion int, phase games.GamePhase, revision int) expression.ConditionBuilder {
	if phase == games.GamePhaseQualifying {
		return eventQualifyingScheduleCondition(expectedVersion, revision)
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

func (d *DB) conditionCheckEvent(eventID uuid.UUID, condition expression.ConditionBuilder) types.TransactWriteItem {
	cond := exprMustBuild(expression.NewBuilder().WithCondition(condition))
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

// eventMutationUpdate is the single owner of the event-write concurrency
// protocol: every accepted competitive write bumps the event Version and (by
// default) clears any pending qualifying generation. The finalize/result race
// depends on this bump, so it must not be re-typed per write method.
func eventMutationUpdate(extraSet, extraRemove []string, keepPending bool) string {
	set := append([]string{}, extraSet...)
	set = append(set, "Version = Version + :one")
	remove := append([]string{}, extraRemove...)
	if !keepPending {
		remove = append(remove, "PendingQualifyingWrite")
	}
	parts := []string{"SET " + strings.Join(set, ", ")}
	if len(remove) > 0 {
		parts = append(parts, "REMOVE "+strings.Join(remove, ", "))
	}
	return strings.Join(parts, " ")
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

// cancellationConflictBetween reports whether any action in [first, last) lost
// its condition or the transaction race.
func cancellationConflictBetween(reasons []types.CancellationReason, first, last int) bool {
	for index := first; index < last; index++ {
		if cancellationConflict(reasons, index) {
			return true
		}
	}
	return false
}

type scheduleUpdateCancellation int

const (
	scheduleUpdateCancellationUnknown scheduleUpdateCancellation = iota
	scheduleUpdateCancellationEvent
	scheduleUpdateCancellationSource
	scheduleUpdateCancellationDestinationOccupied
	scheduleUpdateCancellationDestinationRaced
)

// classifyScheduleUpdateCancellation maps the transaction action indices of a
// schedule edit to the caller's error meaning. A moving edit is event, delete
// source, put destination; a non-moving edit is event, put source.
func classifyScheduleUpdateCancellation(reasons []types.CancellationReason, moving bool) scheduleUpdateCancellation {
	if cancellationConflict(reasons, 0) {
		return scheduleUpdateCancellationEvent
	}
	if moving {
		if cancellationConflict(reasons, 1) {
			return scheduleUpdateCancellationSource
		}
		if cancellationFailed(reasons, 2) {
			return scheduleUpdateCancellationDestinationOccupied
		}
		if cancellationConflict(reasons, 2) {
			return scheduleUpdateCancellationDestinationRaced
		}
		return scheduleUpdateCancellationUnknown
	}
	if cancellationConflict(reasons, 1) {
		return scheduleUpdateCancellationSource
	}
	return scheduleUpdateCancellationUnknown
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

func pendingQualifyingWriteAttribute(pending games.PendingQualifyingWrite) types.AttributeValue {
	return &types.AttributeValueMemberM{Value: map[string]types.AttributeValue{
		"JobID":         &types.AttributeValueMemberS{Value: pending.JobID.String()},
		"BaseRevision":  &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", pending.BaseRevision)},
		"NewRevision":   &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", pending.NewRevision)},
		"NewLastGameNo": &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", pending.NewLastGameNo)},
	}}
}

func pendingQualifyingWriteCondition(pending games.PendingQualifyingWrite) expression.ConditionBuilder {
	return expression.Name("PendingQualifyingWrite.JobID").Equal(expression.Value(pending.JobID.String())).
		And(expression.Name("PendingQualifyingWrite.BaseRevision").Equal(expression.Value(pending.BaseRevision))).
		And(expression.Name("PendingQualifyingWrite.NewRevision").Equal(expression.Value(pending.NewRevision))).
		And(expression.Name("PendingQualifyingWrite.NewLastGameNo").Equal(expression.Value(pending.NewLastGameNo)))
}

// BeginQualifyingWrite installs the pending generation. The event Version CAS
// plus the active-revision condition make the grant exclusive, while the
// active schedule and LastGameNo are left untouched so a failure before
// commit is invisible to readers.
func (d *DB) BeginQualifyingWrite(ctx context.Context, eventID uuid.UUID, expectedVersion int, pending games.PendingQualifyingWrite) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	if err := pending.Validate(expectedVersion); err != nil {
		return err
	}

	condition := expression.Name("Version").Equal(expression.Value(expectedVersion)).
		And(expression.Name("Phase").Equal(expression.Value(string(events.EventPhaseQualifying)))).
		And(activeQualifyingRevisionCondition(pending.BaseRevision))
	update := eventMutationUpdate([]string{"PendingQualifyingWrite = :pending"}, nil, true)
	item := d.eventScheduleUpdate(eventID, condition, update, map[string]types.AttributeValue{
		":pending": pendingQualifyingWriteAttribute(pending),
		":one":     &types.AttributeValueMemberN{Value: "1"},
	})

	if err := d.writeGameTransaction(ctx, []types.TransactWriteItem{item}); err != nil {
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			return d.qualifyingConflict(ctx, eventID, err,
				games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err))
		}
		return err
	}
	return nil
}

// StageQualifyingGames writes the complete target revision in chunks. The
// staged rows are hidden from every active read because their partition key
// carries NewRevision. Each chunk carries one ConditionCheck binding it to the
// same pending job, so a superseded generation cannot stage another row.
func (d *DB) StageQualifyingGames(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, gameList []games.Game) error {
	return d.stageQualifyingGames(ctx, eventID, pending, gameList, gameWriteChunk, nil)
}

func (d *DB) stageQualifyingGames(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite, gameList []games.Game, chunkSize int, beforeChunk func(int) error) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if len(gameList) == 0 {
		return nil
	}
	if chunkSize < 1 || chunkSize > gameWriteChunk {
		chunkSize = gameWriteChunk
	}

	// Validate the whole target before the first transaction: a malformed row
	// must never leave earlier chunks staged.
	if err := games.ValidateQualifyingStage(eventID, gameList); err != nil {
		return err
	}

	condition := pendingQualifyingWriteCondition(pending).
		And(activeQualifyingRevisionCondition(pending.BaseRevision)).
		And(expression.Name("Phase").Equal(expression.Value(string(events.EventPhaseQualifying))))
	eventItem := d.conditionCheckEvent(eventID, condition)
	putCondition := exprMustBuild(expression.NewBuilder().WithCondition(
		expression.Name("PK").AttributeNotExists(),
	))

	pendingItems := make([]types.TransactWriteItem, 0, chunkSize)
	chunkIndex := 0
	flush := func() error {
		if len(pendingItems) == 0 {
			return nil
		}
		if beforeChunk != nil {
			if err := beforeChunk(chunkIndex); err != nil {
				return err
			}
		}
		items := make([]types.TransactWriteItem, 0, len(pendingItems)+1)
		items = append(items, eventItem)
		items = append(items, pendingItems...)
		if err := d.writeGameTransaction(ctx, items); err != nil {
			var canceled *types.TransactionCanceledException
			if errors.As(err, &canceled) {
				if cancellationConflict(canceled.CancellationReasons, 0) {
					return games.NewVersionConflictError(
						fmt.Sprintf("Qualifying generation %q was superseded", pending.JobID), err)
				}
				if cancellationConflictBetween(canceled.CancellationReasons, 1, len(items)) {
					return games.NewVersionConflictError("A staged game slot changed concurrently", err)
				}
				return games.NewFailedToWriteError("Qualifying generation stage transaction failed", err)
			}
			return err
		}
		pendingItems = pendingItems[:0]
		chunkIndex++
		return nil
	}

	for _, game := range gameList {
		game.Revision = pending.NewRevision
		item, err := attributevalue.MarshalMap(newGameDynamo(game))
		if err != nil {
			return games.NewFailedToTranslateToDBModelError("Failed to convert Game to gameDynamo", err)
		}
		pendingItems = append(pendingItems, types.TransactWriteItem{
			Put: &types.Put{
				TableName:                 aws.String(d.tableName),
				Item:                      item,
				ConditionExpression:       putCondition.Condition(),
				ExpressionAttributeNames:  putCondition.Names(),
				ExpressionAttributeValues: putCondition.Values(),
			},
		})
		if len(pendingItems) == chunkSize {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

// CommitQualifyingWrite is the single visible transition: it verifies the
// exact pending job and base revision, checks the high-water mark cannot move
// backwards, activates NewRevision, clears the pending record, and bumps the
// event Version all in one transaction.
func (d *DB) CommitQualifyingWrite(ctx context.Context, eventID uuid.UUID, pending games.PendingQualifyingWrite) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	condition := pendingQualifyingWriteCondition(pending).
		And(activeQualifyingRevisionCondition(pending.BaseRevision)).
		And(expression.Name("Phase").Equal(expression.Value(string(events.EventPhaseQualifying)))).
		And(expression.Name("LastGameNo").AttributeNotExists().
			Or(expression.Name("LastGameNo").LessThanEqual(expression.Value(pending.NewLastGameNo))))
	update := eventMutationUpdate(
		[]string{"ActiveQualifyingRevision = :newRevision", "LastGameNo = :newLastGameNo"}, nil, false)
	item := d.eventScheduleUpdate(eventID, condition, update, map[string]types.AttributeValue{
		":newRevision":   &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", pending.NewRevision)},
		":newLastGameNo": &types.AttributeValueMemberN{Value: fmt.Sprintf("%d", pending.NewLastGameNo)},
		":one":           &types.AttributeValueMemberN{Value: "1"},
	})

	if err := d.writeGameTransaction(ctx, []types.TransactWriteItem{item}); err != nil {
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			return d.qualifyingConflict(ctx, eventID, err,
				games.NewVersionConflictError(fmt.Sprintf("Qualifying generation %q is stale or was superseded", pending.JobID), err))
		}
		return err
	}
	return nil
}

// CreateScheduledGame folds the schedule guard and the row write into one
// transaction: the event update (Version CAS, QUALIFYING phase, active
// revision, pending clear, LastGameNo = the minted number) and the conditional
// put happen together or not at all. A concurrent schedule writer that
// committed first leaves the Version stale, so the whole transaction fails
// rather than minting a duplicate gameNo. The put requires an empty slot.
func (d *DB) CreateScheduledGame(ctx context.Context, eventID uuid.UUID, expectedVersion int, game games.Game) error {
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

	condition := scheduleConditionForPhase(expectedVersion, game.Phase, game.Revision).
		And(expression.Name("LastGameNo").AttributeNotExists().
			Or(expression.Name("LastGameNo").LessThan(expression.Value(game.GameNo))))
	update := eventMutationUpdate([]string{"LastGameNo = :gameNo"}, nil, false)
	eventItem := d.eventScheduleUpdate(eventID, condition, update, map[string]types.AttributeValue{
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
			if cancellationConflict(reasons, 0) {
				return d.scheduleWriteConflict(ctx, eventID, game.Phase, err,
					games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err))
			}
			if cancellationFailed(reasons, 1) {
				return games.NewSlotOccupiedError(fmt.Sprintf("Game slot round %d seq %d is already occupied", game.Round, game.Seq), err)
			}
			if cancellationConflict(reasons, 1) {
				return games.NewVersionConflictError("Game slot changed concurrently; refetch and retry", err)
			}
			return games.NewFailedToWriteError("Game create transaction failed", err)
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

	if game.EventID != eventID {
		return games.NewInvalidScheduleError("game event does not match the requested event", nil)
	}
	if !game.Status.Deletable() {
		return games.NewVersionConflictError(fmt.Sprintf("Game %d holds a result and cannot be deleted", game.GameNo), nil)
	}

	update := eventMutationUpdate(nil, nil, false)
	eventItem := d.eventScheduleUpdate(eventID, scheduleConditionForPhase(expectedVersion, game.Phase, game.Revision), update, map[string]types.AttributeValue{
		":one": &types.AttributeValueMemberN{Value: "1"},
	})

	cond := exprMustBuild(expression.NewBuilder().WithCondition(deletableGameCondition(game.Version)))
	gameItem := types.TransactWriteItem{
		Delete: &types.Delete{
			TableName: aws.String(d.tableName),
			Key: map[string]types.AttributeValue{
				"PK": &types.AttributeValueMemberS{Value: gamePK(game.EventID, game.Phase, game.Revision)},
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
			if cancellationConflict(reasons, 0) {
				return d.scheduleWriteConflict(ctx, eventID, game.Phase, err,
					games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err))
			}
			if cancellationConflict(reasons, 1) {
				return games.NewVersionConflictError(fmt.Sprintf("Game %d changed concurrently (a result may have landed)", game.GameNo), err)
			}
			return games.NewFailedToWriteError("Game delete transaction failed", err)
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

	update := eventMutationUpdate(nil, nil, false)
	eventItem := d.eventScheduleUpdate(eventID, scheduleConditionForPhase(expectedVersion, stored.Phase, stored.Revision), update, map[string]types.AttributeValue{
		":one": &types.AttributeValueMemberN{Value: "1"},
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
	if moving {
		moveFrom := exprMustBuild(expression.NewBuilder().WithCondition(
			expression.Name("Version").Equal(expression.Value(stored.Version)).
				And(expression.Name("GameNo").Equal(expression.Value(stored.GameNo))).
				And(expression.Name("Status").Equal(expression.Value(string(games.GameStatusScheduled))))))
		transactItems = append(transactItems, types.TransactWriteItem{
			Delete: &types.Delete{
				TableName: aws.String(d.tableName),
				Key: map[string]types.AttributeValue{
					"PK": &types.AttributeValueMemberS{Value: gamePK(stored.EventID, stored.Phase, stored.Revision)},
					"SK": &types.AttributeValueMemberS{Value: gameSK(stored.Phase, stored.Round, stored.Seq)},
				},
				ConditionExpression:       moveFrom.Condition(),
				ExpressionAttributeNames:  moveFrom.Names(),
				ExpressionAttributeValues: moveFrom.Values(),
			},
		})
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
			switch classifyScheduleUpdateCancellation(canceled.CancellationReasons, moving) {
			case scheduleUpdateCancellationEvent:
				return d.scheduleWriteConflict(ctx, eventID, stored.Phase, err,
					games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err))
			case scheduleUpdateCancellationSource:
				return games.NewVersionConflictError(fmt.Sprintf("Game %d changed concurrently or is no longer SCHEDULED", updated.GameNo), err)
			case scheduleUpdateCancellationDestinationOccupied:
				return games.NewSlotOccupiedError(fmt.Sprintf("Round %d seq %d is already occupied", updated.Round, updated.Seq), err)
			case scheduleUpdateCancellationDestinationRaced:
				return games.NewVersionConflictError("Game slot changed concurrently; refetch and retry", err)
			default:
				return games.NewFailedToWriteError("Game schedule transaction failed", err)
			}
		}
		return err
	}
	return nil
}

// OverridePlayoffSidesChecked applies the admin side override to a SCHEDULED
// bracket row. The event phase/version guard is the same as a schedule write;
// the row condition additionally pins the row Version, GameNo, phase, and
// SCHEDULED state so a concurrent result or regeneration loses.
func (d *DB) OverridePlayoffSidesChecked(ctx context.Context, eventID uuid.UUID, expectedVersion int, stored, updated games.Game) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	if stored.EventID != eventID {
		return games.NewInvalidScheduleError("playoff side override event does not match the game event", nil)
	}
	if err := games.ValidatePlayoffSideOverride(stored, updated); err != nil {
		return err
	}
	if err := updated.Validate(); err != nil {
		return err
	}

	item, err := attributevalue.MarshalMap(newGameDynamo(updated))
	if err != nil {
		return games.NewFailedToTranslateToDBModelError("Failed to convert Game to gameDynamo", err)
	}

	eventItem := d.eventScheduleUpdate(
		eventID,
		scheduleConditionForPhase(expectedVersion, games.GamePhasePlayoff, stored.Revision),
		eventMutationUpdate(nil, nil, false),
		map[string]types.AttributeValue{
			":one": &types.AttributeValueMemberN{Value: "1"},
		},
	)

	putExpr := exprMustBuild(expression.NewBuilder().WithCondition(
		existingEntityVersionConditional(updated.Version).
			And(expression.Name("GameNo").Equal(expression.Value(updated.GameNo))).
			And(expression.Name("Status").Equal(expression.Value(string(games.GameStatusScheduled)))).
			And(expression.Name("Phase").Equal(expression.Value(string(games.GamePhasePlayoff)))),
	))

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

	if err := d.writeGameTransaction(ctx, transactItems); err != nil {
		var canceled *types.TransactionCanceledException
		if errors.As(err, &canceled) {
			reasons := canceled.CancellationReasons
			if cancellationConflict(reasons, 0) {
				return d.scheduleWriteConflict(ctx, eventID, stored.Phase, err,
					games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err))
			}
			if cancellationFailed(reasons, 1) {
				return games.NewVersionConflictError(fmt.Sprintf("Game %d changed concurrently or is no longer SCHEDULED", updated.GameNo), err)
			}
			return games.NewFailedToWriteError("Playoff side override transaction failed", err)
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
				"PK": &types.AttributeValueMemberS{Value: gamePK(stored.EventID, stored.Phase, stored.Revision)},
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
			if cancellationConflict(reasons, 0) {
				return d.scheduleWriteConflict(ctx, eventID, stored.Phase, err,
					games.NewVersionConflictError(fmt.Sprintf("Event %q schedule changed concurrently", eventID), err))
			}
			if cancellationConflict(reasons, 1) {
				return games.NewVersionConflictError(fmt.Sprintf("Game %d changed concurrently or is no longer SCHEDULED", updated.GameNo), err)
			}
			return games.NewFailedToWriteError("Playoff schedule metadata transaction failed", err)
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
	if game.EventID != eventID {
		return games.NewInvalidScheduleError("game event does not match the requested event", nil)
	}

	dynamoItem := newGameDynamo(game)
	item, err := attributevalue.MarshalMap(dynamoItem)
	if err != nil {
		return games.NewFailedToTranslateToDBModelError("Failed to convert Game to gameDynamo", err)
	}

	putExpr := exprMustBuild(expression.NewBuilder().
		WithCondition(existingEntityVersionConditional(dynamoItem.Version).
			And(expression.Name("GameNo").Equal(expression.Value(dynamoItem.GameNo)))))

	// Every result write bumps the EVENT Version in the same transaction,
	// requires the event to still be in PLAYOFFS, and clears any pending
	// generation. A concurrent finalize's read-then-Put must fail if a result
	// landed after finalize read the games. DynamoDB allows at most one
	// operation per row, so the EVENT action is a single Update carrying the
	// phase condition plus the optional champion change. It is always index 0;
	// the result put is index 1 and target puts start at index 2.
	eventCondition := expression.Name("PK").AttributeExists().
		And(expression.Name("Phase").Equal(expression.Value(string(events.EventPhasePlayoffs))))
	values := map[string]types.AttributeValue{
		":one": &types.AttributeValueMemberN{Value: "1"},
	}
	update := eventMutationUpdate(nil, nil, false)
	if champion.Set != nil {
		update = eventMutationUpdate([]string{"ChampionTeamID = :champion"}, nil, false)
		values[":champion"] = &types.AttributeValueMemberS{Value: champion.Set.String()}
	} else if champion.Clear {
		update = eventMutationUpdate(nil, []string{"ChampionTeamID"}, false)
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
		if target.EventID != eventID {
			return games.NewInvalidScheduleError("result target belongs to a different event", nil)
		}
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
			if cancellationConflict(reasons, 0) {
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

	if game.EventID != eventID {
		return games.NewInvalidScheduleError("game event does not match the requested event", nil)
	}
	dynamoItem := newGameDynamo(game)
	item, err := attributevalue.MarshalMap(dynamoItem)
	if err != nil {
		return games.NewFailedToTranslateToDBModelError("Failed to convert Game to gameDynamo", err)
	}

	// Bump the event Version in the same transaction as the game write. That
	// makes a concurrent finalize's read-then-Put or generation commit fail if
	// a result changed after it read the games, and keeps the phase and
	// active-revision barriers structural. Result writes do not CAS on the
	// event Version themselves: two simultaneous results on different games
	// may both succeed, but each bumps the event and clears any pending
	// generation.
	eventCondition := expression.Name("PK").AttributeExists().
		And(expression.Name("Phase").Equal(expression.Value(string(events.EventPhaseQualifying)))).
		And(activeQualifyingRevisionCondition(game.Revision))
	eventItem := d.eventScheduleUpdate(eventID, eventCondition, eventMutationUpdate(nil, nil, false), map[string]types.AttributeValue{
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
			if cancellationConflict(reasons, 0) {
				return d.qualifyingConflict(ctx, eventID, err,
					d.resultWriteConflict(ctx, eventID, err))
			}
			if cancellationConflict(reasons, 1) {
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
// an event-scoped mutation: the event Version, active revision, and the game's
// required phase are checked atomically, the event Version advances with the
// row write, and any pending generation is cleared. The row condition rejects
// a stale read or a row regenerated at the same slot.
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

	eventItem := d.eventScheduleUpdate(eventID, scheduleConditionForPhase(expectedVersion, game.Phase, game.Revision),
		eventMutationUpdate(nil, nil, false), map[string]types.AttributeValue{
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
			if cancellationConflict(reasons, 0) {
				if phase, ok := d.eventPhase(ctx, eventID); ok && phase == events.EventPhaseFinalized {
					return games.NewEventFinalizedError(fmt.Sprintf("Event %q is FINALIZED", eventID), err)
				}
				return d.scheduleWriteConflict(ctx, eventID, game.Phase, err,
					games.NewVersionConflictError(fmt.Sprintf("Event %q phase changed concurrently", eventID), err))
			}
			if cancellationConflict(reasons, 1) {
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
