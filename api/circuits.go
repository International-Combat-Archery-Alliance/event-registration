package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/ptr"
	"go.opentelemetry.io/otel/codes"
)

func (a *API) GetEventsV1Circuits(ctx context.Context, request GetEventsV1CircuitsRequestObject) (GetEventsV1CircuitsResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "GetEventsV1Circuits")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	result, err := a.db.ListCircuits(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to list circuits", "error", err)

		return GetEventsV1Circuits500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get circuits",
		}, nil
	}

	respCircuits := make([]Circuit, 0, len(result))
	for _, circuit := range result {
		respCircuit, err := circuitToApiCircuit(circuit, false)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error("Failed to convert circuit into api type", "error", err)

			return GetEventsV1Circuits500JSONResponse{
				Code:    InternalError,
				Message: "Failed to get circuits",
			}, nil
		}
		respCircuits = append(respCircuits, respCircuit)
	}

	return GetEventsV1Circuits200JSONResponse{Circuits: respCircuits}, nil
}

func (a *API) PostEventsV1Circuits(ctx context.Context, request PostEventsV1CircuitsRequestObject) (PostEventsV1CircuitsResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "PostEventsV1Circuits")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	defaultPoints, err := apiCircuitPointsToDomain(request.Body.DefaultPoints)
	if err != nil {
		logger.Error("Invalid circuit default points", slog.String("error", err.Error()))
		return PostEventsV1Circuits400JSONResponse{
			Code:    InvalidBody,
			Message: "Invalid circuit body",
		}, nil
	}

	circuit := circuits.Circuit{
		Name:          request.Body.Name,
		StartDate:     request.Body.StartDate,
		EndDate:       request.Body.EndDate,
		DefaultPoints: defaultPoints,
	}
	if request.Body.Description != nil {
		circuit.Description = *request.Body.Description
	}
	if request.Body.Status != nil {
		status, err := apiStatusToCircuitStatus(*request.Body.Status)
		if err != nil {
			logger.Error("Invalid circuit status", slog.String("error", err.Error()))
			return PostEventsV1Circuits400JSONResponse{
				Code:    InvalidBody,
				Message: "Invalid circuit body",
			}, nil
		}
		circuit.Status = status
	}

	created, err := circuits.CreateCircuit(ctx, a.db, circuit)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to create a circuit", "error", err)

		mapped := mapCircuitError(err, "Failed to create the circuit")
		if mapped.Status == http.StatusBadRequest {
			return PostEventsV1Circuits400JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		}
		return PostEventsV1Circuits500JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
	}

	respCircuit, err := circuitToApiCircuit(created, false)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to convert circuit into api type", "error", err)

		return PostEventsV1Circuits500JSONResponse{
			Code:    InternalError,
			Message: "Failed to create the circuit",
		}, nil
	}

	logger.Info("created new circuit", slog.String("circuit-id", created.ID.String()))

	return PostEventsV1Circuits200JSONResponse(respCircuit), nil
}

func (a *API) GetEventsV1CircuitsByIdCircuitId(ctx context.Context, request GetEventsV1CircuitsByIdCircuitIdRequestObject) (GetEventsV1CircuitsByIdCircuitIdResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "GetEventsV1CircuitsByIdCircuitId")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	circuit, err := a.db.GetCircuit(ctx, request.CircuitId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch a circuit", "error", err)

		mapped := mapCircuitError(err, "Failed to get circuit")
		if mapped.Status == http.StatusNotFound {
			return GetEventsV1CircuitsByIdCircuitId404JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		}
		return GetEventsV1CircuitsByIdCircuitId500JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
	}

	respCircuit, err := circuitToApiCircuit(circuit, true)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to convert circuit into api type", "error", err)

		return GetEventsV1CircuitsByIdCircuitId500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get circuit",
		}, nil
	}
	return GetEventsV1CircuitsByIdCircuitId200JSONResponse{Circuit: respCircuit}, nil
}

func (a *API) PatchEventsV1CircuitsByIdCircuitId(ctx context.Context, request PatchEventsV1CircuitsByIdCircuitIdRequestObject) (PatchEventsV1CircuitsByIdCircuitIdResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "PatchEventsV1CircuitsByIdCircuitId")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	update := circuits.CircuitUpdate{
		Version:     request.Body.Version,
		Name:        request.Body.Name,
		Description: request.Body.Description,
		StartDate:   request.Body.StartDate,
		EndDate:     request.Body.EndDate,
	}
	if request.Body.Status != nil {
		status, err := apiStatusToCircuitStatus(*request.Body.Status)
		if err != nil {
			logger.Error("Invalid circuit status", slog.String("error", err.Error()))
			return PatchEventsV1CircuitsByIdCircuitId400JSONResponse{
				Code:    InvalidBody,
				Message: "Invalid circuit body",
			}, nil
		}
		update.Status = &status
	}
	if request.Body.DefaultPoints != nil {
		points, err := apiCircuitPointsToDomain(*request.Body.DefaultPoints)
		if err != nil {
			logger.Error("Invalid circuit default points", slog.String("error", err.Error()))
			return PatchEventsV1CircuitsByIdCircuitId400JSONResponse{
				Code:    InvalidBody,
				Message: "Invalid circuit body",
			}, nil
		}
		update.DefaultPoints = &points
	}

	saved, err := circuits.UpdateCircuit(ctx, a.db, request.CircuitId, update)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to update circuit", "error", err)

		mapped := mapCircuitError(err, "Failed to update the circuit")
		switch mapped.Status {
		case http.StatusBadRequest:
			return PatchEventsV1CircuitsByIdCircuitId400JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		case http.StatusNotFound:
			return PatchEventsV1CircuitsByIdCircuitId404JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		case http.StatusConflict:
			return PatchEventsV1CircuitsByIdCircuitId409JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		default:
			return PatchEventsV1CircuitsByIdCircuitId500JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		}
	}

	respCircuit, err := circuitToApiCircuit(saved, true)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to convert circuit into api type", "error", err)

		return PatchEventsV1CircuitsByIdCircuitId500JSONResponse{
			Code:    InternalError,
			Message: "Failed to update the circuit",
		}, nil
	}
	return PatchEventsV1CircuitsByIdCircuitId200JSONResponse(respCircuit), nil
}

func (a *API) PostEventsV1CircuitsByIdCircuitIdEvents(ctx context.Context, request PostEventsV1CircuitsByIdCircuitIdEventsRequestObject) (PostEventsV1CircuitsByIdCircuitIdEventsResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "PostEventsV1CircuitsByIdCircuitIdEvents")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var pointsOverride *circuits.PointsPerPosition
	if request.Body.PointsOverride != nil {
		override, err := apiCircuitPointsToDomain(*request.Body.PointsOverride)
		if err != nil {
			logger.Error("Invalid member points override", slog.String("error", err.Error()))
			return PostEventsV1CircuitsByIdCircuitIdEvents400JSONResponse{
				Code:    InvalidBody,
				Message: "Invalid member body",
			}, nil
		}
		pointsOverride = &override
	}

	updated, err := circuits.AddMemberEvent(ctx, a.db, request.CircuitId, request.Body.EventId, pointsOverride)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to add a circuit member event", "error", err)

		mapped := mapCircuitError(err, "Failed to add the circuit member event")
		switch mapped.Status {
		case http.StatusBadRequest:
			return PostEventsV1CircuitsByIdCircuitIdEvents400JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		case http.StatusNotFound:
			return PostEventsV1CircuitsByIdCircuitIdEvents404JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		case http.StatusConflict:
			return PostEventsV1CircuitsByIdCircuitIdEvents409JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		default:
			return PostEventsV1CircuitsByIdCircuitIdEvents500JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		}
	}

	respCircuit, err := circuitToApiCircuit(updated, true)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to convert circuit into api type", "error", err)

		return PostEventsV1CircuitsByIdCircuitIdEvents500JSONResponse{
			Code:    InternalError,
			Message: "Failed to add the circuit member event",
		}, nil
	}
	return PostEventsV1CircuitsByIdCircuitIdEvents200JSONResponse(respCircuit), nil
}

func (a *API) PatchEventsV1CircuitsByIdCircuitIdEventsEventId(ctx context.Context, request PatchEventsV1CircuitsByIdCircuitIdEventsEventIdRequestObject) (PatchEventsV1CircuitsByIdCircuitIdEventsEventIdResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "PatchEventsV1CircuitsByIdCircuitIdEventsEventId")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var pointsOverride *circuits.PointsPerPosition
	if request.Body.PointsOverride != nil {
		override, err := apiCircuitPointsToDomain(*request.Body.PointsOverride)
		if err != nil {
			logger.Error("Invalid member points override", slog.String("error", err.Error()))
			return PatchEventsV1CircuitsByIdCircuitIdEventsEventId400JSONResponse{
				Code:    InvalidBody,
				Message: "Invalid member body",
			}, nil
		}
		pointsOverride = &override
	}

	updated, err := circuits.UpdateMemberEvent(ctx, a.db, request.CircuitId, request.EventId, request.Body.OrderIndex, pointsOverride)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to update a circuit member event", "error", err)

		mapped := mapCircuitError(err, "Failed to update the circuit member event")
		switch mapped.Status {
		case http.StatusBadRequest:
			return PatchEventsV1CircuitsByIdCircuitIdEventsEventId400JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		case http.StatusNotFound:
			return PatchEventsV1CircuitsByIdCircuitIdEventsEventId404JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		case http.StatusConflict:
			return PatchEventsV1CircuitsByIdCircuitIdEventsEventId409JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		default:
			return PatchEventsV1CircuitsByIdCircuitIdEventsEventId500JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		}
	}

	respCircuit, err := circuitToApiCircuit(updated, true)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to convert circuit into api type", "error", err)

		return PatchEventsV1CircuitsByIdCircuitIdEventsEventId500JSONResponse{
			Code:    InternalError,
			Message: "Failed to update the circuit member event",
		}, nil
	}
	return PatchEventsV1CircuitsByIdCircuitIdEventsEventId200JSONResponse(respCircuit), nil
}

func (a *API) DeleteEventsV1CircuitsByIdCircuitIdEventsEventId(ctx context.Context, request DeleteEventsV1CircuitsByIdCircuitIdEventsEventIdRequestObject) (DeleteEventsV1CircuitsByIdCircuitIdEventsEventIdResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "DeleteEventsV1CircuitsByIdCircuitIdEventsEventId")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	updated, err := circuits.RemoveMemberEvent(ctx, a.db, request.CircuitId, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to remove a circuit member event", "error", err)

		mapped := mapCircuitError(err, "Failed to remove the circuit member event")
		switch mapped.Status {
		case http.StatusNotFound:
			return DeleteEventsV1CircuitsByIdCircuitIdEventsEventId404JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		case http.StatusConflict:
			return DeleteEventsV1CircuitsByIdCircuitIdEventsEventId409JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		default:
			return DeleteEventsV1CircuitsByIdCircuitIdEventsEventId500JSONResponse{Code: mapped.Code, Message: mapped.Message}, nil
		}
	}

	respCircuit, err := circuitToApiCircuit(updated, true)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to convert circuit into api type", "error", err)

		return DeleteEventsV1CircuitsByIdCircuitIdEventsEventId500JSONResponse{
			Code:    InternalError,
			Message: "Failed to remove the circuit member event",
		}, nil
	}
	return DeleteEventsV1CircuitsByIdCircuitIdEventsEventId200JSONResponse(respCircuit), nil
}

type circuitHTTPError struct {
	Status  int
	Code    ErrorCode
	Message string
}

func mapCircuitError(err error, fallbackMessage string) circuitHTTPError {
	var circuitErr *circuits.Error
	if errors.As(err, &circuitErr) {
		switch circuitErr.Reason {
		case circuits.REASON_CIRCUIT_DOES_NOT_EXIST, circuits.REASON_MEMBER_EVENT_DOES_NOT_EXIST:
			return circuitHTTPError{http.StatusNotFound, NotFound, circuitErr.Message}
		case circuits.REASON_VERSION_CONFLICT:
			return circuitHTTPError{http.StatusConflict, Conflict, "Circuit changed concurrently; refetch and retry"}
		case circuits.REASON_MEMBER_EVENT_ALREADY_EXISTS:
			return circuitHTTPError{http.StatusConflict, Conflict, "Event is already a member of this circuit"}
		case circuits.REASON_EVENT_ALREADY_IN_CIRCUIT:
			return circuitHTTPError{http.StatusConflict, Conflict, circuitErr.Message}
		case circuits.REASON_INVALID_CIRCUIT:
			return circuitHTTPError{http.StatusBadRequest, InvalidBody, circuitErr.Message}
		}
	}
	return circuitHTTPError{http.StatusInternalServerError, InternalError, fallbackMessage}
}

func circuitToApiCircuit(circuit circuits.Circuit, includeMembers bool) (Circuit, error) {
	status, err := circuitStatusToApiStatus(circuit.Status)
	if err != nil {
		return Circuit{}, err
	}

	apiCircuit := Circuit{
		Id:            &circuit.ID,
		Version:       &circuit.Version,
		Name:          circuit.Name,
		StartDate:     circuit.StartDate,
		EndDate:       circuit.EndDate,
		Status:        status,
		DefaultPoints: circuitPointsToApi(circuit.DefaultPoints),
	}
	if circuit.Description != "" {
		apiCircuit.Description = ptr.String(circuit.Description)
	}
	if includeMembers {
		members := make([]CircuitMemberEvent, 0, len(circuit.Members))
		for _, member := range circuit.Members {
			apiMember := CircuitMemberEvent{
				EventId:    member.EventID,
				OrderIndex: member.OrderIndex,
			}
			if member.PointsOverride != nil {
				override := circuitPointsToApi(*member.PointsOverride)
				apiMember.PointsOverride = &override
			}
			members = append(members, apiMember)
		}
		apiCircuit.Events = &members
	}
	return apiCircuit, nil
}

func circuitPointsToApi(points circuits.PointsPerPosition) CircuitPoints {
	out := make(CircuitPoints, len(points))
	for placement, value := range points {
		out[strconv.Itoa(placement)] = value
	}
	return out
}

func apiCircuitPointsToDomain(points CircuitPoints) (circuits.PointsPerPosition, error) {
	out := make(circuits.PointsPerPosition, len(points))
	for key, value := range points {
		placement, err := strconv.Atoi(key)
		if err != nil {
			return nil, fmt.Errorf("invalid placement %q: %w", key, err)
		}
		out[placement] = value
	}
	return out, nil
}

func circuitStatusToApiStatus(status circuits.CircuitStatus) (CircuitStatus, error) {
	switch status {
	case circuits.CircuitStatusPlanned:
		return CircuitStatusPLANNED, nil
	case circuits.CircuitStatusActive:
		return CircuitStatusACTIVE, nil
	case circuits.CircuitStatusCompleted:
		return CircuitStatusCOMPLETED, nil
	default:
		return CircuitStatus(""), fmt.Errorf("unknown circuit status: %q", string(status))
	}
}

func apiStatusToCircuitStatus(status CircuitStatus) (circuits.CircuitStatus, error) {
	switch status {
	case CircuitStatusPLANNED:
		return circuits.CircuitStatusPlanned, nil
	case CircuitStatusACTIVE:
		return circuits.CircuitStatusActive, nil
	case CircuitStatusCOMPLETED:
		return circuits.CircuitStatusCompleted, nil
	default:
		return circuits.CircuitStatus(""), fmt.Errorf("unknown circuit status: %q", string(status))
	}
}
