package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/ptr"
	"github.com/Rhymond/go-money"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/codes"
)

func (a *API) GetEventsV1(ctx context.Context, request GetEventsV1RequestObject) (GetEventsV1ResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "GetEventsV1")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	// guaranteed to be non-nil from openapi doc
	limit := int32(*request.Params.Limit)

	result, err := a.db.GetEvents(ctx, limit, request.Params.Cursor)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to get events from the DB", "error", err)

		var eventErr *events.Error
		if errors.As(err, &eventErr) {
			switch eventErr.Reason {
			case events.REASON_INVALID_CURSOR:
				return GetEventsV1400JSONResponse{
					Code:    InvalidCursor,
					Message: "Passed in cursor is invalid",
				}, nil
			}
		}
		return GetEventsV1500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get events",
		}, nil
	}

	respEvents := []Event{}
	for _, v := range result.Data {
		convEvent, err := eventToApiEvent(v)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error("Failed to convert event to api event", "error", err)

			return GetEventsV1500JSONResponse{
				Code:    InternalError,
				Message: "Failed to get events",
			}, nil
		}
		respEvents = append(respEvents, convEvent)
	}

	return GetEventsV1200JSONResponse{
		Data:        respEvents,
		Cursor:      result.Cursor,
		HasNextPage: result.HasNextPage,
	}, nil
}

func (a *API) PostEventsV1(ctx context.Context, request PostEventsV1RequestObject) (PostEventsV1ResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "PostEventsV1")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	id := uuid.New()
	request.Body.Id = &id
	request.Body.Version = ptr.Int(1)
	request.Body.SignUpStats = &SignUpStats{
		NumTeams:           0,
		NumRosteredPlayers: 0,
		NumTotalPlayers:    0,
	}
	if request.Body.Status == nil {
		// Status is optional in the spec; default server-side to SETUP.
		defaultStatus := EventStatusSETUP
		request.Body.Status = &defaultStatus
	}
	if *request.Body.Status == EventStatusPLAYOFFS {
		return PostEventsV1400JSONResponse{
			Code:    InvalidBody,
			Message: "An event cannot be created in PLAYOFFS; generate a bracket instead",
		}, nil
	}
	// Note: an explicit non-SETUP status on create is allowed for backfill.
	// Unknown values are rejected by apiEventToEvent below with a 400.
	// request.Body is guaranteed to be non-nil from openapi doc
	event, err := a.apiEventToEvent(*request.Body)
	if err != nil {
		span.RecordError(err)
		logger.Error("Failed to convert event into core type", "error", err)

		return PostEventsV1400JSONResponse{
			Code:    InvalidBody,
			Message: "Failed to create the event",
		}, nil
	}

	groupID, err := a.subscriberManager.CreateGroup(ctx, event.Name)
	if err != nil {
		span.RecordError(err)
		logger.Warn("Failed to create mailerlite group", slog.String("error", err.Error()))
	} else {
		event.MailingListGroupID = &groupID
	}

	err = a.db.CreateEvent(ctx, event)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to create an event", "error", err)

		return PostEventsV1500JSONResponse{
			Code:    InternalError,
			Message: "Failed to create the event",
		}, nil
	}

	logger.Info("created new event", slog.String("event-id", id.String()))

	request.Body.Media = eventMediaToApiMedia(event.Media)

	return PostEventsV1200JSONResponse(*request.Body), nil
}

func (a *API) GetEventsV1Id(ctx context.Context, request GetEventsV1IdRequestObject) (GetEventsV1IdResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "GetEventsV1Id")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	event, err := a.db.GetEvent(ctx, request.Id)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch an event", "error", err)

		var eventErr *events.Error
		if errors.As(err, &eventErr) {
			switch eventErr.Reason {
			case events.REASON_EVENT_DOES_NOT_EXIST:
				return GetEventsV1Id404JSONResponse{
					Code:    NotFound,
					Message: "Event does not exist",
				}, nil
			}
		}

		return GetEventsV1Id500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get event",
		}, nil
	}

	respEvent, err := eventToApiEvent(event)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to convert event into core type", "error", err)

		return GetEventsV1Id500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get event",
		}, nil
	}
	return GetEventsV1Id200JSONResponse{Event: respEvent}, nil
}

func (a *API) PatchEventsV1Id(ctx context.Context, request PatchEventsV1IdRequestObject) (PatchEventsV1IdResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "PatchEventsV1Id")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	// Need these for apiEventToEvent to work, they don't get used anyway though
	request.Body.Id = &request.Id
	request.Body.Version = ptr.Int(1)
	request.Body.SignUpStats = &SignUpStats{}

	event, err := a.apiEventToEvent(*request.Body)
	if err != nil {
		span.RecordError(err)
		logger.Error("Invalid event body", slog.String("error", err.Error()))
		return PatchEventsV1Id400JSONResponse{
			Code:    InvalidBody,
			Message: "Invalid event body",
		}, nil
	}
	updatedEvent, err := events.UpdateEvent(ctx, a.db, a.db, request.Id, event)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("failed to update event", slog.String("error", err.Error()))

		var eventErr *events.Error
		if errors.As(err, &eventErr) {
			switch eventErr.Reason {
			case events.REASON_EVENT_DOES_NOT_EXIST:
				return PatchEventsV1Id404JSONResponse{
					Code:    NotFound,
					Message: "Event not found",
				}, nil
			case events.REASON_INVALID_EVENT_PHASE, events.REASON_INVALID_PHASE_TRANSITION:
				return PatchEventsV1Id400JSONResponse{
					Code:    InvalidBody,
					Message: "Invalid event phase transition",
				}, nil
			case events.REASON_FINALIZE_PRECONDITION:
				return PatchEventsV1Id409JSONResponse{
					Code:    Conflict,
					Message: eventErr.Message,
				}, nil
			case events.REASON_VERSION_CONFLICT:
				return PatchEventsV1Id409JSONResponse{
					Code:    Conflict,
					Message: "Event changed concurrently; refetch and retry",
				}, nil
			}
		}

		return PatchEventsV1Id500JSONResponse{
			Code:    InternalError,
			Message: "Updating event failed",
		}, nil
	}

	apiUpdatedEvent, err := eventToApiEvent(updatedEvent)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("error when converting updating event back to api event", slog.String("error", err.Error()))

		return PatchEventsV1Id500JSONResponse{
			Code:    InternalError,
			Message: "Updating event failed",
		}, nil
	}

	return PatchEventsV1Id200JSONResponse{
		Event: apiUpdatedEvent,
	}, nil
}

func eventToApiEvent(event events.Event) (Event, error) {
	regOptions := []EventRegistrationOption{}
	for _, t := range event.RegistrationOptions {
		convT, err := registrationOptionToApiRegistrationOption(t)
		if err != nil {
			return Event{}, err
		}
		regOptions = append(regOptions, convT)
	}

	apiStatus, err := eventStatusToApiStatus(event.Phase.NormalizeDefault())
	if err != nil {
		return Event{}, err
	}

	var circuitPointsOverride *CircuitPoints
	if event.CircuitPointsOverride != nil {
		override := circuitPointsToApi(*event.CircuitPointsOverride)
		circuitPointsOverride = &override
	}

	return Event{
		Id:                    &event.ID,
		Version:               &event.Version,
		Name:                  event.Name,
		Location:              locationToApiLocation(event.EventLocation),
		TimeZone:              ptr.String(event.TimeZone.String()),
		StartTime:             event.StartTime,
		EndTime:               event.EndTime,
		RegistrationCloseTime: event.RegistrationCloseTime,
		RegistrationOpenTime:  event.RegistrationOpenTime,
		RegistrationOptions:   regOptions,
		AllowedTeamSizeRange: Range{
			Min: event.AllowedTeamSizeRange.Min,
			Max: event.AllowedTeamSizeRange.Max,
		},
		SignUpStats: &SignUpStats{
			NumTeams:           event.NumTeams,
			NumRosteredPlayers: event.NumRosteredPlayers,
			NumTotalPlayers:    event.NumTotalPlayers,
		},
		RulesDocLink:          event.RulesDocLink,
		ImageName:             event.ImageName,
		Media:                 eventMediaToApiMedia(event.Media),
		Status:                &apiStatus,
		Tiebreakers:           tiebreakersToApi(event.Tiebreakers),
		ChampionTeamId:        event.ChampionTeamID,
		PlayoffFieldSize:      event.PlayoffFieldSize,
		CircuitId:             event.CircuitID,
		CircuitPointsOverride: circuitPointsOverride,
	}, nil
}

func (a *API) apiEventToEvent(event Event) (events.Event, error) {
	media := apiMediaToEventMedia(event.Media)
	if err := events.ValidateMedia(media, a.env == LOCAL); err != nil {
		return events.Event{}, err
	}

	regOptions := []events.EventRegistrationOption{}
	for _, t := range event.RegistrationOptions {
		convT, err := apiRegistrationOptionToRegistrationOption(t)
		if err != nil {
			return events.Event{}, err
		}
		regOptions = append(regOptions, convT)
	}

	timezone := time.UTC
	if event.TimeZone != nil {
		var err error
		timezone, err = time.LoadLocation(*event.TimeZone)
		if err != nil {
			return events.Event{}, fmt.Errorf("invalid timezone %q: %w", *event.TimeZone, err)
		}
	}

	// Status is optional in the spec; empty means "preserve existing" on
	// update and "default to SETUP" on create (UpdateEvent handles both).
	var phase events.EventPhase
	if event.Status != nil {
		var err error
		phase, err = apiStatusToEventPhase(*event.Status)
		if err != nil {
			return events.Event{}, err
		}
	}

	tiebreakers, err := apiTiebreakersToDomain(event.Tiebreakers)
	if err != nil {
		return events.Event{}, err
	}

	if event.PlayoffFieldSize != nil {
		n := *event.PlayoffFieldSize
		// OpenAPI bounds this over HTTP; keep the domain check for callers
		// that build an event directly.
		if n < games.MinPlayoffTeams || n > games.MaxPlayoffTeams {
			return events.Event{}, fmt.Errorf("playoff field size must be between %d and %d", games.MinPlayoffTeams, games.MaxPlayoffTeams)
		}
	}

	var circuitPointsOverride *circuits.PointsPerPosition
	if event.CircuitPointsOverride != nil {
		override, err := apiCircuitPointsToDomain(*event.CircuitPointsOverride)
		if err != nil {
			return events.Event{}, err
		}
		circuitPointsOverride = &override
	}

	return events.Event{
		ID:                    *event.Id,
		Version:               *event.Version,
		Name:                  event.Name,
		EventLocation:         apiLocationToLocation(event.Location),
		TimeZone:              timezone,
		StartTime:             event.StartTime,
		EndTime:               event.EndTime,
		RegistrationCloseTime: event.RegistrationCloseTime,
		RegistrationOpenTime:  event.RegistrationOpenTime,
		RegistrationOptions:   regOptions,
		NumTotalPlayers:       event.SignUpStats.NumTotalPlayers,
		NumRosteredPlayers:    event.SignUpStats.NumRosteredPlayers,
		NumTeams:              event.SignUpStats.NumTeams,
		AllowedTeamSizeRange: events.Range{
			Min: event.AllowedTeamSizeRange.Min,
			Max: event.AllowedTeamSizeRange.Max,
		},
		RulesDocLink:          event.RulesDocLink,
		ImageName:             event.ImageName,
		Media:                 media,
		Phase:                 phase,
		Tiebreakers:           tiebreakers,
		PlayoffFieldSize:      event.PlayoffFieldSize,
		CircuitID:             event.CircuitId,
		CircuitPointsOverride: circuitPointsOverride,
	}, nil
}

// tiebreakersToApi round-trips the stored order; empty means "default" and is
// omitted from the response rather than echoed as a made-up list.
func tiebreakersToApi(order games.TiebreakOrder) *[]Tiebreaker {
	if len(order) == 0 {
		return nil
	}
	out := make([]Tiebreaker, len(order))
	for i, tb := range order {
		out[i] = Tiebreaker(string(tb))
	}
	return &out
}

// apiTiebreakersToDomain converts and validates the request enum. An absent
// or empty list is nil, which every consumer resolves to the D34 default.
func apiTiebreakersToDomain(values *[]Tiebreaker) (games.TiebreakOrder, error) {
	if values == nil || len(*values) == 0 {
		return nil, nil
	}
	out := make(games.TiebreakOrder, len(*values))
	for i, v := range *values {
		out[i] = games.Tiebreaker(string(v))
	}
	if err := out.Validate(); err != nil {
		return nil, err
	}
	return out, nil
}

func eventStatusToApiStatus(p events.EventPhase) (EventStatus, error) {
	switch p {
	case events.EventPhaseSetup:
		return EventStatusSETUP, nil
	case events.EventPhaseQualifying:
		return EventStatusQUALIFYING, nil
	case events.EventPhasePlayoffs:
		return EventStatusPLAYOFFS, nil
	case events.EventPhaseFinalized:
		return EventStatusFINALIZED, nil
	default:
		return EventStatus(""), fmt.Errorf("unknown event phase: %q", string(p))
	}
}

func apiStatusToEventPhase(s EventStatus) (events.EventPhase, error) {
	switch s {
	case EventStatusSETUP:
		return events.EventPhaseSetup, nil
	case EventStatusQUALIFYING:
		return events.EventPhaseQualifying, nil
	case EventStatusPLAYOFFS:
		return events.EventPhasePlayoffs, nil
	case EventStatusFINALIZED:
		return events.EventPhaseFinalized, nil
	default:
		return events.EventPhase(""), fmt.Errorf("unknown event phase: %q", string(s))
	}
}

func locationToApiLocation(location events.Location) Location {
	return Location{
		Name:    location.Name,
		Address: addressToApiAddress(location.LocAddress),
	}
}

func apiLocationToLocation(location Location) events.Location {
	return events.Location{
		Name:       location.Name,
		LocAddress: apiAddressToAddress(location.Address),
	}
}

func addressToApiAddress(address events.Address) Address {
	return Address{
		City:       address.City,
		Country:    address.Country,
		PostalCode: address.PostalCode,
		State:      address.State,
		Street:     address.Street,
	}
}

func apiAddressToAddress(address Address) events.Address {
	return events.Address{
		City:       address.City,
		Country:    address.Country,
		PostalCode: address.PostalCode,
		State:      address.State,
		Street:     address.Street,
	}
}

func registrationTypeToApiRegistrationType(t events.RegistrationType) (RegistrationType, error) {
	switch t {
	case events.BY_INDIVIDUAL:
		return ByIndividual, nil
	case events.BY_TEAM:
		return ByTeam, nil
	default:
		return RegistrationType(""), fmt.Errorf("unknown registration type: %s", t)
	}
}

func apiRegistrationTypeToRegistrationType(t RegistrationType) (events.RegistrationType, error) {
	switch t {
	case ByIndividual:
		return events.BY_INDIVIDUAL, nil
	case ByTeam:
		return events.BY_TEAM, nil
	default:
		return events.RegistrationType(0), fmt.Errorf("unknown registration type: %s", t)
	}
}

func apiRegistrationOptionToRegistrationOption(t EventRegistrationOption) (events.EventRegistrationOption, error) {
	regType, err := apiRegistrationTypeToRegistrationType(t.RegistrationType)
	if err != nil {
		return events.EventRegistrationOption{}, err
	}

	return events.EventRegistrationOption{
		RegType: regType,
		Price:   money.New(int64(t.Price.Amount), t.Price.Currency),
	}, nil
}

func registrationOptionToApiRegistrationOption(t events.EventRegistrationOption) (EventRegistrationOption, error) {
	regType, err := registrationTypeToApiRegistrationType(t.RegType)
	if err != nil {
		return EventRegistrationOption{}, err
	}

	return EventRegistrationOption{
		RegistrationType: regType,
		Price: Money{
			Amount:   int(t.Price.Amount()),
			Currency: t.Price.Currency().Code,
		},
	}, nil
}
