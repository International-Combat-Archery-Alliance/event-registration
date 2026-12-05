package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	maxPlayoffTeams   = 16
	minPlayoffTeams   = 3
	playoffLockedText = "Qualifying games are locked once a playoff bracket exists"
)

// PostEventsV1EventIdPlayoffsGenerate generates (or replaces) the event's
// single-elimination bracket from the qualified standings.
func (a *API) PostEventsV1EventIdPlayoffsGenerate(ctx context.Context, request PostEventsV1EventIdPlayoffsGenerateRequestObject) (PostEventsV1EventIdPlayoffsGenerateResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "PostEventsV1EventIdPlayoffsGenerate")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	event, found, err := a.loadEvent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch event for playoff generate", "error", err)

		return PostEventsV1EventIdPlayoffsGenerate500JSONResponse{
			Code:    InternalError,
			Message: "Failed to generate playoff bracket",
		}, nil
	}
	if !found {
		return PostEventsV1EventIdPlayoffsGenerate404JSONResponse{
			Code:    NotFound,
			Message: "Event not found",
		}, nil
	}

	// Mirror the qualifying generate gates: registration must be closed and
	// the event live before a bracket can be generated.
	if time.Now().Before(event.RegistrationCloseTime) {
		return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
			Code:    Conflict,
			Message: "Registration is still open",
		}, nil
	}
	if event.Status.NormalizeDefault() != events.EventStatusInProgress {
		return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
			Code:    Conflict,
			Message: "Event must be IN_PROGRESS to generate",
		}, nil
	}

	if request.Body == nil || request.Body.Type != SINGLEELIMINATION {
		return PostEventsV1EventIdPlayoffsGenerate400JSONResponse{
			Code:    InvalidBody,
			Message: "Only SINGLE_ELIMINATION is supported",
		}, nil
	}

	existing, err := a.db.ListGamesForEvent(ctx, request.EventId)
	if err != nil {
		return a.playoffGenerateErrorResponse(span, logger, err), nil
	}

	// A recorded or live playoff game is authoritative: replacing the bracket
	// would orphan the result. CANCELLED and BYE rows are not results and are
	// swept by the generation below.
	if playoffHasResult(existing) {
		return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
			Code:    Conflict,
			Message: "Playoff bracket has results; generation refused",
		}, nil
	}

	ranked, err := a.rankedQualifying(ctx, event, existing)
	if err != nil {
		return a.playoffGenerateErrorResponse(span, logger, err), nil
	}

	seeds := make([]uuid.UUID, len(ranked))
	for i, team := range ranked {
		seeds[i] = team.TeamID
	}

	if request.Body.NumTeams != nil {
		n := *request.Body.NumTeams
		if n < minPlayoffTeams || n > maxPlayoffTeams {
			return PostEventsV1EventIdPlayoffsGenerate400JSONResponse{
				Code:    InvalidBody,
				Message: fmt.Sprintf("numTeams must be between %d and %d", minPlayoffTeams, maxPlayoffTeams),
			}, nil
		}
		if n > len(seeds) {
			return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
				Code:    Conflict,
				Message: fmt.Sprintf("Requested %d teams but only %d are qualified", n, len(seeds)),
			}, nil
		}
		seeds = seeds[:n]
	}
	if len(seeds) < minPlayoffTeams {
		return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
			Code:    Conflict,
			Message: "Not enough qualified teams",
		}, nil
	}

	bracket, err := games.GenerateSingleElimination(event.ID, seeds)
	if err != nil {
		return a.playoffGenerateErrorResponse(span, logger, err), nil
	}

	next := nextGameNo(event.LastGameNo, existing)
	if next+len(bracket)-1 > 9999 {
		return PostEventsV1EventIdPlayoffsGenerate400JSONResponse{
			Code:    InvalidBody,
			Message: "No game numbers remain (max 9999)",
		}, nil
	}
	for i := range bracket {
		bracket[i].GameNo = next + i
	}
	lastGameNo := next + len(bracket) - 1

	epoch, err := a.db.BeginScheduleWrite(ctx, event.ID, event.Version)
	if err != nil {
		return a.playoffGenerateErrorResponse(span, logger, err), nil
	}

	deleteNumbers := playoffGameNumbers(existing)
	if len(deleteNumbers) > 0 {
		if err := a.db.DeleteGames(ctx, event.ID, epoch, deleteNumbers); err != nil {
			return a.playoffGenerateErrorResponse(span, logger, err), nil
		}
	}

	if len(bracket) > 0 {
		epoch, err = a.db.ReserveGameNumbers(ctx, event.ID, epoch, lastGameNo)
		if err != nil {
			return a.playoffGenerateErrorResponse(span, logger, err), nil
		}
		if err := a.db.CreateGames(ctx, event.ID, epoch, bracket); err != nil {
			return a.playoffGenerateErrorResponse(span, logger, err), nil
		}
	}

	names := a.teamNames(ctx, teamIDsInGames(bracket))
	resp := make([]Game, 0, len(bracket))
	for _, g := range bracket {
		conv, err := gameToApiGame(g, names)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error("Failed to convert game", "error", err)

			return PostEventsV1EventIdPlayoffsGenerate500JSONResponse{
				Code:    InternalError,
				Message: "Failed to generate playoff bracket",
			}, nil
		}
		resp = append(resp, conv)
	}

	return PostEventsV1EventIdPlayoffsGenerate200JSONResponse{Games: resp}, nil
}

// GetEventsV1EventIdBracket returns the public playoff bracket, its champion,
// and bracket-adjusted placement once every game is resolved.
func (a *API) GetEventsV1EventIdBracket(ctx context.Context, request GetEventsV1EventIdBracketRequestObject) (GetEventsV1EventIdBracketResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "GetEventsV1EventIdBracket")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	event, found, err := a.loadEvent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch event for bracket", "error", err)

		return GetEventsV1EventIdBracket500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get bracket",
		}, nil
	}
	if !found {
		return GetEventsV1EventIdBracket404JSONResponse{
			Code:    NotFound,
			Message: "Event not found",
		}, nil
	}

	stored, err := a.db.ListGamesForEvent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch games for bracket", "error", err)

		return GetEventsV1EventIdBracket500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get bracket",
		}, nil
	}

	playoff := make([]games.Game, 0, len(stored))
	for _, g := range stored {
		if g.Phase == games.GamePhasePlayoff {
			playoff = append(playoff, g)
		}
	}
	sort.SliceStable(playoff, func(i, j int) bool {
		if playoff[i].Round != playoff[j].Round {
			return playoff[i].Round < playoff[j].Round
		}
		return playoff[i].Seq < playoff[j].Seq
	})

	champion := event.ChampionTeamID
	if champion == nil {
		// Belt-and-braces for rows written before the event mirror existed:
		// the bracket itself is still authoritative.
		if winner, ok := games.Champion(playoff); ok {
			champion = &winner
		}
	}

	placement := make([]PlayoffPlacement, 0)
	var ranked []games.RankedTeam
	if len(playoff) > 0 && allPlayoffResolved(playoff) {
		ranked, err = a.rankedQualifying(ctx, event, stored)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error("Failed to derive playoff rank list", "error", err)

			return GetEventsV1EventIdBracket500JSONResponse{
				Code:    InternalError,
				Message: "Failed to get bracket",
			}, nil
		}
		places, err := games.ComputePlacement(playoff, ranked)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error("Failed to compute bracket placement", "error", err)

			return GetEventsV1EventIdBracket500JSONResponse{
				Code:    InternalError,
				Message: "Failed to get bracket",
			}, nil
		}
		placement = a.playoffPlacements(ctx, places, ranked)
	}

	teamIDs := teamIDsInGames(playoff)
	for _, p := range placement {
		teamIDs = appendUniqueUUID(teamIDs, p.TeamId)
	}
	names := a.teamNames(ctx, teamIDs)

	respGames := make([]Game, 0, len(playoff))
	for _, g := range playoff {
		conv, err := gameToApiGame(g, names)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error("Failed to convert game", "error", err)

			return GetEventsV1EventIdBracket500JSONResponse{
				Code:    InternalError,
				Message: "Failed to get bracket",
			}, nil
		}
		respGames = append(respGames, conv)
	}

	return GetEventsV1EventIdBracket200JSONResponse{
		Games:          respGames,
		ChampionTeamId: champion,
		Placement:      placement,
	}, nil
}

// rankedQualifying derives the same standings order the public standings
// endpoint exposes and drops DNS rows, so playoff seeding and placement share
// one authority.
func (a *API) rankedQualifying(ctx context.Context, event events.Event, allGames []games.Game) ([]games.RankedTeam, error) {
	order, err := tiebreakOrderForEvent(event)
	if err != nil {
		return nil, err
	}

	participations, err := a.db.ListParticipationsForEvent(ctx, event.ID)
	if err != nil {
		return nil, err
	}

	standingTeams := make([]games.StandingTeam, 0, len(participations))
	participantIDs := make([]uuid.UUID, 0, len(participations))
	for _, p := range participations {
		standingTeams = append(standingTeams, games.StandingTeam{TeamID: p.TeamID, Status: p.Status})
		participantIDs = append(participantIDs, p.TeamID)
	}

	names := a.teamNames(ctx, participantIDs)
	standings := games.ComputeStandings(allGames, standingTeams, names, order)

	ranked := make([]games.RankedTeam, 0, len(standings))
	for _, s := range standings {
		if s.DNS {
			continue
		}
		ranked = append(ranked, games.RankedTeam{
			TeamID:         s.TeamID,
			QualifyingRank: s.QualifyingRank,
		})
	}
	return ranked, nil
}

func (a *API) playoffPlacements(ctx context.Context, places []games.TeamPlacement, ranked []games.RankedTeam) []PlayoffPlacement {
	rankByTeam := make(map[uuid.UUID]int, len(ranked))
	for _, team := range ranked {
		rankByTeam[team.TeamID] = team.QualifyingRank
	}

	ids := make([]uuid.UUID, 0, len(places))
	for _, p := range places {
		ids = append(ids, p.TeamID)
	}
	names := a.teamNames(ctx, ids)

	out := make([]PlayoffPlacement, 0, len(places))
	for _, p := range places {
		placement := PlayoffPlacement{
			TeamId:    p.TeamID,
			Placement: p.Placement,
		}
		if name, ok := names[p.TeamID.String()]; ok {
			placement.TeamName = &name
		}
		if rank, ok := rankByTeam[p.TeamID]; ok {
			rank := rank
			placement.QualifyingRank = &rank
		}
		out = append(out, placement)
	}
	return out
}

// hasPlayoffBracket reports whether any PLAYOFF row exists. Bracket partitions
// are tiny, so a filtered list is the simplest authority.
func (a *API) hasPlayoffBracket(ctx context.Context, eventID uuid.UUID) (bool, error) {
	stored, err := a.db.ListGamesForEvent(ctx, eventID)
	if err != nil {
		return false, err
	}
	return containsPlayoffGame(stored), nil
}

func containsPlayoffGame(stored []games.Game) bool {
	for _, g := range stored {
		if g.Phase == games.GamePhasePlayoff {
			return true
		}
	}
	return false
}

func playoffHasResult(stored []games.Game) bool {
	for _, g := range stored {
		if g.Phase != games.GamePhasePlayoff {
			continue
		}
		switch g.Status {
		case games.GameStatusCompleted, games.GameStatusForfeit,
			games.GameStatusDoubleForfeit, games.GameStatusInProgress:
			return true
		}
	}
	return false
}

func playoffGameNumbers(stored []games.Game) []int {
	var out []int
	for _, g := range stored {
		if g.Phase == games.GamePhasePlayoff {
			out = append(out, g.GameNo)
		}
	}
	return out
}

func allPlayoffResolved(playoff []games.Game) bool {
	for _, g := range playoff {
		switch g.Status {
		case games.GameStatusCompleted, games.GameStatusForfeit,
			games.GameStatusDoubleForfeit, games.GameStatusBye:
		default:
			return false
		}
	}
	return true
}

// playoffAdvancements turns a resolved playoff result into the slot fills the
// storage layer applies in the same transaction. A destination slot already
// held by a real team is left alone: an admin override (or an identical fill
// that already landed) is authoritative per RFC-0003 §5. IN_PROGRESS and other
// non-resolving statuses produce no fills.
func (a *API) playoffAdvancements(ctx context.Context, updated games.Game) ([]games.ResultAdvancement, games.ChampionChange, error) {
	fills := games.Advancements(updated)

	var advances []games.ResultAdvancement
	if len(fills) > 0 {
		stored, err := a.db.ListGamesForEvent(ctx, updated.EventID)
		if err != nil {
			return nil, games.ChampionChange{}, err
		}
		byID := make(map[uuid.UUID]games.Game, len(stored))
		for _, g := range stored {
			byID[g.ID] = g
		}

		for _, fill := range fills {
			target, ok := byID[fill.TargetID]
			if !ok {
				return nil, games.ChampionChange{}, fmt.Errorf("playoff advancement target %s not found", fill.TargetID)
			}
			side := sideForSlot(target, fill.Slot)
			if side.Real() || side.IsBye {
				continue
			}

			teamID := fill.TeamID
			switch fill.Slot {
			case games.GameSlotA:
				target.SideA = games.Side{TeamID: &teamID}
			case games.GameSlotB:
				target.SideB = games.Side{TeamID: &teamID}
			default:
				return nil, games.ChampionChange{}, fmt.Errorf("invalid playoff advancement slot %q", fill.Slot)
			}

			advances = append(advances, games.ResultAdvancement{
				Advancement:   fill,
				Target:        target,
				TargetVersion: target.Version,
			})
		}
	}

	var champion games.ChampionChange
	if games.IsFinal(updated) {
		switch updated.Status {
		case games.GameStatusCompleted, games.GameStatusForfeit:
			if winner, ok := games.Winner(updated); ok {
				champion.Set = &winner
			}
		case games.GameStatusScheduled, games.GameStatusInProgress,
			games.GameStatusCancelled, games.GameStatusDoubleForfeit:
			champion.Clear = true
		}
	}
	return advances, champion, nil
}

func sideForSlot(g games.Game, slot games.GameSlot) games.Side {
	switch slot {
	case games.GameSlotA:
		return g.SideA
	case games.GameSlotB:
		return g.SideB
	default:
		return games.Side{}
	}
}

func appendUniqueUUID(ids []uuid.UUID, id uuid.UUID) []uuid.UUID {
	for _, existing := range ids {
		if existing == id {
			return ids
		}
	}
	return append(ids, id)
}

func (a *API) playoffGenerateErrorResponse(span trace.Span, logger *slog.Logger, err error) PostEventsV1EventIdPlayoffsGenerateResponseObject {
	var conflict *conflictError
	if errors.As(err, &conflict) {
		if conflict.badRequest {
			return PostEventsV1EventIdPlayoffsGenerate400JSONResponse{
				Code:    InvalidBody,
				Message: conflict.msg,
			}
		}
		return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
			Code:    Conflict,
			Message: conflict.msg,
		}
	}

	var gameErr *games.Error
	if errors.As(err, &gameErr) {
		switch gameErr.Reason {
		case games.REASON_EVENT_FINALIZED:
			return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
				Code:    Conflict,
				Message: "Event is FINALIZED; schedule locked",
			}
		case games.REASON_VERSION_CONFLICT:
			return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
				Code:    Conflict,
				Message: "Concurrent schedule change; refetch and retry",
			}
		case games.REASON_SLOT_OCCUPIED:
			return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
				Code:    Conflict,
				Message: "A game slot is held by a recorded result or a concurrent game; retry the replace",
			}
		case games.REASON_INVALID_TIEBREAKER, games.REASON_TIMEOUT, games.REASON_FAILED_TO_WRITE,
			games.REASON_FAILED_TO_FETCH, games.REASON_FAILED_TO_TRANSLATE_TO_DB_MODEL:
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error("Failed to generate playoff bracket", "error", err)

			return PostEventsV1EventIdPlayoffsGenerate500JSONResponse{
				Code:    InternalError,
				Message: "Failed to generate playoff bracket",
			}
		default:
			return PostEventsV1EventIdPlayoffsGenerate400JSONResponse{
				Code:    InvalidBody,
				Message: gameErr.Message,
			}
		}
	}

	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
	logger.Error("Failed to generate playoff bracket", "error", err)

	return PostEventsV1EventIdPlayoffsGenerate500JSONResponse{
		Code:    InternalError,
		Message: "Failed to generate playoff bracket",
	}
}
