package dynamo

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/slices"
	"github.com/Rhymond/go-money"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/expression"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"
)

var locationCache sync.Map

var _ events.Repository = &DB{}

type eventDynamo struct {
	PK                       string
	SK                       string
	GSI1PK                   string
	GSI1SK                   string
	GSI2PK                   string `dynamodbav:",omitempty"`
	GSI2SK                   string `dynamodbav:",omitempty"`
	ID                       string
	Version                  int
	Name                     string
	EventLocation            events.Location
	TimeZone                 *string
	StartTime                time.Time
	EndTime                  time.Time
	RegistrationCloseTime    time.Time
	RegistrationOpenTime     *time.Time
	RegistrationOptions      []eventRegistrationOptionDynamo
	AllowedTeamSizeRange     events.Range
	NumTeams                 int
	NumRosteredPlayers       int
	NumTotalPlayers          int
	RulesDocLink             *string
	ImageName                *string
	Media                    []eventMediaItemDynamo `dynamodbav:"Media,omitempty"`
	MailingListGroupID       *string
	Phase                    string `dynamodbav:",omitempty"`
	ActiveQualifyingRevision int
	PendingQualifyingWrite   *pendingQualifyingWriteDynamo `dynamodbav:",omitempty"`
	LastGameNo               int
	Tiebreakers              []string
	ChampionTeamID           *string
	PlayoffFieldSize         *int `dynamodbav:",omitempty"`
	CircuitID                *string
	CircuitPointsOverride    map[string]int `dynamodbav:",omitempty"`
}

type pendingQualifyingWriteDynamo struct {
	JobID         string
	BaseRevision  int
	NewRevision   int
	NewLastGameNo int
}

type eventMediaItemDynamo struct {
	ID          string
	Type        events.EventMediaType
	Source      string
	Title       *string                       `dynamodbav:",omitempty"`
	Description *string                       `dynamodbav:",omitempty"`
	DisplayMode *events.EventMediaDisplayMode `dynamodbav:",omitempty"`
	Icon        *events.EventMediaIcon        `dynamodbav:",omitempty"`
}

type eventRegistrationOptionDynamo struct {
	RegistrationType events.RegistrationType
	PriceAmount      int64
	PriceCurrency    string
}

const eventEntityName = "EVENT"

func eventPK(id uuid.UUID) string {
	return fmt.Sprintf("%s#%s", eventEntityName, id)
}

func eventSK(id uuid.UUID) string {
	return fmt.Sprintf("%s#%s", eventEntityName, id)
}

func nullableTimeToUTC(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	utc := t.UTC()
	return &utc
}

func nullableTimeInZone(t *time.Time, loc *time.Location) *time.Time {
	if t == nil {
		return nil
	}
	inZone := t.In(loc)
	return &inZone
}

func newEventDynamo(event events.Event) eventDynamo {
	var timeZoneStr *string
	if event.TimeZone != nil {
		tzStr := event.TimeZone.String()
		timeZoneStr = &tzStr
	}

	var media []eventMediaItemDynamo
	if len(event.Media) > 0 {
		media = slices.Map(event.Media, eventMediaItemToDynamo)
	}

	var circuitPointsOverride map[string]int
	if event.CircuitPointsOverride != nil {
		circuitPointsOverride = defaultPointsToDynamo(*event.CircuitPointsOverride)
	}

	var gsi2PK, gsi2SK string
	if event.CircuitID != nil {
		gsi2PK = circuitPK(*event.CircuitID)
		gsi2SK = fmt.Sprintf("%s#%s#%s", eventEntityName, event.StartTime.UTC().Format(time.RFC3339), event.ID)
	}

	return eventDynamo{
		PK:            eventPK(event.ID),
		SK:            eventSK(event.ID),
		GSI1PK:        eventEntityName,
		GSI1SK:        fmt.Sprintf("%s#%s#%s", eventEntityName, event.StartTime, event.ID),
		GSI2PK:        gsi2PK,
		GSI2SK:        gsi2SK,
		ID:            event.ID.String(),
		Version:       event.Version,
		Name:          event.Name,
		EventLocation: event.EventLocation,
		TimeZone:      timeZoneStr,
		// Store timestamps in the db as UTC
		StartTime:             event.StartTime.UTC(),
		EndTime:               event.EndTime.UTC(),
		RegistrationCloseTime: event.RegistrationCloseTime.UTC(),
		RegistrationOpenTime:  nullableTimeToUTC(event.RegistrationOpenTime),
		RegistrationOptions: slices.Map(event.RegistrationOptions, func(o events.EventRegistrationOption) eventRegistrationOptionDynamo {
			return eventRegOptionToDynamo(o)
		}),
		AllowedTeamSizeRange:     event.AllowedTeamSizeRange,
		NumTeams:                 event.NumTeams,
		NumRosteredPlayers:       event.NumRosteredPlayers,
		NumTotalPlayers:          event.NumTotalPlayers,
		RulesDocLink:             event.RulesDocLink,
		ImageName:                event.ImageName,
		Media:                    media,
		MailingListGroupID:       event.MailingListGroupID,
		Phase:                    string(event.Phase.NormalizeDefault()),
		ActiveQualifyingRevision: event.ActiveQualifyingRevision,
		// Pending is dedicated write state installed only by
		// BeginQualifyingWrite's update. A full event-row Put always
		// represents an accepted active mutation, so it must never carry a
		// pending record forward: omitting it removes the attribute.
		PendingQualifyingWrite: nil,
		LastGameNo:             event.LastGameNo,
		Tiebreakers:            tiebreakersToDynamo(event.Tiebreakers),
		ChampionTeamID:         uuidPtrToStringPtr(event.ChampionTeamID),
		PlayoffFieldSize:       event.PlayoffFieldSize,
		CircuitID:              uuidPtrToStringPtr(event.CircuitID),
		CircuitPointsOverride:  circuitPointsOverride,
	}
}

func pendingQualifyingWriteFromDynamo(item *pendingQualifyingWriteDynamo) (*games.PendingQualifyingWrite, error) {
	if item == nil {
		return nil, nil
	}
	jobID, err := uuid.Parse(item.JobID)
	if err != nil {
		return nil, err
	}
	return &games.PendingQualifyingWrite{
		JobID:         jobID,
		BaseRevision:  item.BaseRevision,
		NewRevision:   item.NewRevision,
		NewLastGameNo: item.NewLastGameNo,
	}, nil
}

func tiebreakersToDynamo(order games.TiebreakOrder) []string {
	if len(order) == 0 {
		return nil
	}
	out := make([]string, len(order))
	for i, tb := range order {
		out[i] = string(tb)
	}
	return out
}

func tiebreakersFromDynamo(values []string) games.TiebreakOrder {
	if len(values) == 0 {
		return nil
	}
	out := make(games.TiebreakOrder, len(values))
	for i, v := range values {
		out[i] = games.Tiebreaker(v)
	}
	return out
}

func loadLocation(name string) *time.Location {
	if cached, ok := locationCache.Load(name); ok {
		return cached.(*time.Location)
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		loc = time.UTC
	}
	locationCache.Store(name, loc)
	return loc
}

func eventFromEventDynamo(event eventDynamo) events.Event {
	var timeZone *time.Location
	if event.TimeZone != nil {
		timeZone = loadLocation(*event.TimeZone)
	} else {
		timeZone = time.UTC
	}

	var championTeamID *uuid.UUID
	if event.ChampionTeamID != nil {
		id := uuid.MustParse(*event.ChampionTeamID)
		championTeamID = &id
	}

	circuitID, err := stringPtrToUUIDPtr(event.CircuitID)
	if err != nil {
		panic(fmt.Sprintf("failed to unmarshal circuit ID from DB: %s", err))
	}

	var circuitPointsOverride *circuits.PointsPerPosition
	if event.CircuitPointsOverride != nil {
		points, err := defaultPointsFromDynamo(event.CircuitPointsOverride)
		if err != nil {
			panic(fmt.Sprintf("failed to unmarshal circuit points override from DB: %s", err))
		}
		circuitPointsOverride = &points
	}

	pending, err := pendingQualifyingWriteFromDynamo(event.PendingQualifyingWrite)
	if err != nil {
		panic(fmt.Sprintf("failed to unmarshal pending qualifying write from DB: %s", err))
	}

	return events.Event{
		ID:            uuid.MustParse(event.ID),
		Version:       event.Version,
		Name:          event.Name,
		EventLocation: event.EventLocation,
		TimeZone:      timeZone,
		// All timestamps set in the timezone
		StartTime:             event.StartTime.In(timeZone),
		EndTime:               event.EndTime.In(timeZone),
		RegistrationCloseTime: event.RegistrationCloseTime.In(timeZone),
		RegistrationOpenTime:  nullableTimeInZone(event.RegistrationOpenTime, timeZone),
		RegistrationOptions: slices.Map(event.RegistrationOptions, func(o eventRegistrationOptionDynamo) events.EventRegistrationOption {
			return dynamoEventRegOptionToEventRegOption(o)
		}),
		AllowedTeamSizeRange: event.AllowedTeamSizeRange,
		NumTeams:             event.NumTeams,
		NumRosteredPlayers:   event.NumRosteredPlayers,
		NumTotalPlayers:      event.NumTotalPlayers,
		RulesDocLink:         event.RulesDocLink,
		ImageName:            event.ImageName,
		Media:                slices.Map(event.Media, eventMediaItemFromDynamo),
		MailingListGroupID:   event.MailingListGroupID,
		// Pre-phase rows have no Phase attribute; interpret them as SETUP.
		Phase:                    events.EventPhase(event.Phase).NormalizeDefault(),
		ActiveQualifyingRevision: event.ActiveQualifyingRevision,
		PendingQualifyingWrite:   pending,
		LastGameNo:               event.LastGameNo,
		Tiebreakers:              tiebreakersFromDynamo(event.Tiebreakers),
		ChampionTeamID:           championTeamID,
		PlayoffFieldSize:         event.PlayoffFieldSize,
		CircuitID:                circuitID,
		CircuitPointsOverride:    circuitPointsOverride,
	}
}

func eventMediaItemToDynamo(item events.EventMediaItem) eventMediaItemDynamo {
	return eventMediaItemDynamo{
		ID:          item.ID.String(),
		Type:        item.Type,
		Source:      item.Source,
		Title:       item.Title,
		Description: item.Description,
		DisplayMode: item.DisplayMode,
		Icon:        item.Icon,
	}
}

func eventMediaItemFromDynamo(item eventMediaItemDynamo) events.EventMediaItem {
	return events.EventMediaItem{
		ID:          uuid.MustParse(item.ID),
		Type:        item.Type,
		Source:      item.Source,
		Title:       item.Title,
		Description: item.Description,
		DisplayMode: item.DisplayMode,
		Icon:        item.Icon,
	}
}

func eventRegOptionToDynamo(opt events.EventRegistrationOption) eventRegistrationOptionDynamo {
	return eventRegistrationOptionDynamo{
		RegistrationType: opt.RegType,
		PriceAmount:      opt.Price.Amount(),
		PriceCurrency:    opt.Price.Currency().Code,
	}
}

func dynamoEventRegOptionToEventRegOption(opt eventRegistrationOptionDynamo) events.EventRegistrationOption {
	return events.EventRegistrationOption{
		RegType: opt.RegistrationType,
		Price:   money.New(opt.PriceAmount, opt.PriceCurrency),
	}
}

func (d *DB) GetEvent(ctx context.Context, id uuid.UUID) (events.Event, error) {
	return d.getEvent(ctx, id, false)
}

func (d *DB) GetEventConsistent(ctx context.Context, id uuid.UUID) (events.Event, error) {
	return d.getEvent(ctx, id, true)
}

func (d *DB) getEvent(ctx context.Context, id uuid.UUID, consistent bool) (events.Event, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	resp, err := d.dynamoClient.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      aws.String(d.tableName),
		ConsistentRead: aws.Bool(consistent),
		Key: map[string]types.AttributeValue{
			"PK": &types.AttributeValueMemberS{Value: eventPK(id)},
			"SK": &types.AttributeValueMemberS{Value: eventSK(id)},
		},
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return events.Event{}, events.NewTimeoutError("GetEvent timed out")
		}
		return events.Event{}, events.NewFailedToFetchError(fmt.Sprintf("Failed to fetch event with ID %q", id), err)
	}

	if len(resp.Item) == 0 {
		return events.Event{}, events.NewEventDoesNotExistsError(fmt.Sprintf("Event with ID %q not found", id), nil)
	}

	var event eventDynamo
	err = attributevalue.UnmarshalMap(resp.Item, &event)
	if err != nil {
		panic(fmt.Sprintf("failed to unmarshal event from DB: %s", err))
	}
	return eventFromEventDynamo(event), nil
}

func (d *DB) CreateEvent(ctx context.Context, event events.Event) error {
	ctx, cancel := context.WithTimeoutCause(ctx, time.Second, events.NewTimeoutError("CreateEvent to DB took too long"))
	defer cancel()

	dynamoItem := newEventDynamo(event)

	item, err := attributevalue.MarshalMap(dynamoItem)
	if err != nil {
		return events.NewFailedToTranslateToDBModelError("Failed to convert Event to eventDynamo", err)
	}

	expr := exprMustBuild(expression.NewBuilder().
		WithCondition(newEntityVersionConditional(dynamoItem.Version)))

	items := []types.TransactWriteItem{
		{
			Put: &types.Put{
				TableName:                 aws.String(d.tableName),
				Item:                      item,
				ConditionExpression:       expr.Condition(),
				ExpressionAttributeNames:  expr.Names(),
				ExpressionAttributeValues: expr.Values(),
			},
		},
	}

	// A direct FINALIZED create is the backfill path. There is no history to
	// derive, so it writes an explicit empty snapshot in the same
	// transaction: official reads then have a frozen record and never fall
	// back to mutable recomputation.
	if event.RequiresFinalStandings() {
		snapshotItem, err := attributevalue.MarshalMap(newFinalStandingsDynamo(games.FinalStandings{EventID: event.ID}))
		if err != nil {
			return events.NewFailedToTranslateToDBModelError("Failed to convert final standings to DynamoDB", err)
		}
		snapshotCondition := exprMustBuild(expression.NewBuilder().WithCondition(
			expression.Name("PK").AttributeNotExists(),
		))
		items = append(items, types.TransactWriteItem{
			Put: &types.Put{
				TableName:                 aws.String(d.tableName),
				Item:                      snapshotItem,
				ConditionExpression:       snapshotCondition.Condition(),
				ExpressionAttributeNames:  snapshotCondition.Names(),
				ExpressionAttributeValues: snapshotCondition.Values(),
			},
		})
	}

	_, err = d.dynamoClient.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		TransactItems: items,
	})
	if err != nil {
		var condCheckFailedErr *types.TransactionCanceledException
		if errors.As(err, &condCheckFailedErr) {
			return events.NewEventAlreadyExistsError(fmt.Sprintf("Event with ID %q already exists", event.ID), err)
		} else if errors.Is(err, context.DeadlineExceeded) {
			return events.NewTimeoutError("CreateEvent timed out")
		} else {
			return events.NewFailedToWriteError("Failed TransactWriteItems call", err)
		}
	}

	return nil
}

func (d *DB) GetEvents(ctx context.Context, limit int32, cursor *string) (events.GetEventsResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	keyCond := expression.Key("GSI1PK").Equal(expression.Value(eventEntityName)).
		And(expression.Key("GSI1SK").BeginsWith(eventEntityName))

	expr, err := expression.NewBuilder().WithKeyCondition(keyCond).Build()
	if err != nil {
		panic(fmt.Sprintf("failed to build dynamo key expression: %s", err))
	}

	var startKey map[string]types.AttributeValue
	if cursor != nil {
		startKey, err = cursorToLastEval(*cursor)
		if err != nil {
			return events.GetEventsResponse{}, events.NewInvalidCursorError("Invalid cursor", err)
		}
	}

	result, err := d.dynamoClient.Query(ctx, &dynamodb.QueryInput{
		IndexName:                 aws.String(gsi1),
		TableName:                 aws.String(d.tableName),
		KeyConditionExpression:    expr.KeyCondition(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
		// Want to sort newest event first
		ScanIndexForward: aws.Bool(false),
		// Fetch 1 more than limit to check if there is another page or not
		Limit:             aws.Int32(limit + 1),
		ExclusiveStartKey: startKey,
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return events.GetEventsResponse{}, events.NewTimeoutError("GetEvents timed out")
		}
		return events.GetEventsResponse{}, events.NewFailedToFetchError("Failed to fetch events from dynamo", err)
	}

	var dynamoItems []eventDynamo
	err = attributevalue.UnmarshalListOfMaps(result.Items, &dynamoItems)
	if err != nil {
		panic(fmt.Sprintf("failed to unmarshal dynamo events: %s", err))
	}

	hasNextPage := len(dynamoItems) > int(limit)

	var newCursor *string
	if hasNextPage && len(result.LastEvaluatedKey) > 0 {
		// Can't use LastEvalKey directly because we grabbed an extra item to check for next page
		lastItemGivenToUser := result.Items[len(result.Items)-2]
		lastItemKey := getKeyFromItem(result.LastEvaluatedKey, lastItemGivenToUser)
		c, err := lastEvalKeyToCursor(lastItemKey)
		if err != nil {
			panic(fmt.Sprintf("failed to make cursor from lastEvalKey: %s", err))
		}
		newCursor = &c
	}

	return events.GetEventsResponse{
		Data: slices.Map(dynamoItems, func(v eventDynamo) events.Event {
			return eventFromEventDynamo(v)
		})[:min(int(limit), len(dynamoItems))],
		Cursor:      newCursor,
		HasNextPage: hasNextPage,
	}, nil
}

// ListEventsForCircuit returns the events in a circuit via GSI2, which is
// always eventually consistent, so there is no ReadConsistency parameter.
func (d *DB) ListEventsForCircuit(ctx context.Context, circuitID uuid.UUID) ([]events.Event, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	keyCond := expression.Key("GSI2PK").Equal(expression.Value(circuitPK(circuitID)))
	expr, err := expression.NewBuilder().WithKeyCondition(keyCond).Build()
	if err != nil {
		return nil, events.NewFailedToFetchError("Failed to build circuit events query", err)
	}

	result, err := d.dynamoClient.Query(ctx, &dynamodb.QueryInput{
		IndexName:                 aws.String(gsi2),
		TableName:                 aws.String(d.tableName),
		KeyConditionExpression:    expr.KeyCondition(),
		ExpressionAttributeNames:  expr.Names(),
		ExpressionAttributeValues: expr.Values(),
		ScanIndexForward:          aws.Bool(true),
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, events.NewTimeoutError("ListEventsForCircuit timed out")
		}
		return nil, events.NewFailedToFetchError(fmt.Sprintf("Failed to fetch events for circuit with ID %q", circuitID), err)
	}

	var dynamoItems []eventDynamo
	if err := attributevalue.UnmarshalListOfMaps(result.Items, &dynamoItems); err != nil {
		panic(fmt.Sprintf("failed to unmarshal dynamo events: %s", err))
	}

	return slices.Map(dynamoItems, eventFromEventDynamo), nil
}

func (d *DB) UpdateEvent(ctx context.Context, event events.Event) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()

	dynamoItem := newEventDynamo(event)

	item, err := attributevalue.MarshalMap(dynamoItem)
	if err != nil {
		return events.NewFailedToTranslateToDBModelError("Failed to convert Event to eventDynamo", err)
	}

	expr := exprMustBuild(expression.NewBuilder().
		WithCondition(existingEntityVersionConditional(dynamoItem.Version)))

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
			// The handler reads the event first, so a failed condition here is
			// a concurrent write (including a schedule-generation bump), not a
			// missing row: report a conflict so the client refetches.
			return events.NewVersionConflictError(fmt.Sprintf("Event with ID %q changed concurrently", event.ID), err)
		} else if errors.Is(err, context.DeadlineExceeded) {
			return events.NewTimeoutError("UpdateEvent timed out")
		} else {
			return events.NewFailedToWriteError("Failed PutItem call", err)
		}
	}

	return nil
}
