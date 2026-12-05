package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const playoffLockedText = "Qualifying games are locked once a playoff bracket exists"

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
	if request.Body.NumTeams != nil {
		n := *request.Body.NumTeams
		// OpenAPI bounds this over HTTP; handler callers also rely on the
		// domain response, so keep the check here.
		if n < games.MinPlayoffTeams || n > games.MaxPlayoffTeams {
			return PostEventsV1EventIdPlayoffsGenerate400JSONResponse{
				Code:    InvalidBody,
				Message: fmt.Sprintf("numTeams must be between %d and %d", games.MinPlayoffTeams, games.MaxPlayoffTeams),
			}, nil
		}
	}

	format := matchFormatFromApi(request.Body.MatchFormat)
	if format != nil {
		if err := format.Validate(); err != nil {
			return PostEventsV1EventIdPlayoffsGenerate400JSONResponse{
				Code:    InvalidBody,
				Message: domainErrorMessage(err),
			}, nil
		}
	}

	fieldSize := event.PlayoffFieldSize
	if request.Body.NumTeams != nil {
		fieldSize = request.Body.NumTeams
	}

	// Validate the field before taking the permanent bracket marker. A normal
	// refused generate (unresolved games, existing results, too few teams)
	// must not leave the event permanently locked.
	if err := a.validatePlayoffGenerate(ctx, event, fieldSize); err != nil {
		return a.playoffGenerateErrorResponse(span, logger, err), nil
	}

	// The bracket marker epoch is granted BEFORE the authoritative seed
	// snapshot. From this point on every qualifying write is structurally
	// refused, so the strongly-consistent read below is the final standings:
	// nothing can change the seeds between that read and the bracket write.
	granted, committed := false, false
	defer func() {
		if !granted || committed {
			return
		}
		rollbackCtx, cancel := context.WithTimeout(
			context.WithoutCancel(ctx),
			2*time.Second,
		)
		defer cancel()
		if rollbackErr := a.db.AbortPlayoffWrite(rollbackCtx, event.ID); rollbackErr != nil {
			logger.Error("Failed to clear the playoff marker after a generation failure", "error", rollbackErr)
		}
	}()

	epoch, err := a.db.BeginPlayoffWrite(ctx, event.ID, event.Version)
	if err != nil {
		return a.playoffGenerateErrorResponse(span, logger, err), nil
	}
	granted = true

	seeds, names, existing, err := a.loadPlayoffSeedSnapshot(ctx, event, fieldSize)
	if err != nil {
		return a.playoffGenerateErrorResponse(span, logger, err), nil
	}

	bracket, err := games.GenerateSingleElimination(event.ID, seeds)
	if err != nil {
		return a.playoffGenerateErrorResponse(span, logger, err), nil
	}
	for i := range bracket {
		bracket[i].MatchFormat = format
	}
	// Validate the generated graph before persisting it: a malformed graph
	// would poison every later result and bracket read.
	if err := games.ValidateBracket(bracket); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Generated an invalid playoff bracket", "error", err)

		return PostEventsV1EventIdPlayoffsGenerate500JSONResponse{
			Code:    InternalError,
			Message: "Failed to generate playoff bracket",
		}, nil
	}

	next := nextGameNo(event.LastGameNo, existing)
	if next+len(bracket)-1 > games.MaxGameNo {
		return PostEventsV1EventIdPlayoffsGenerate400JSONResponse{
			Code:    InvalidBody,
			Message: fmt.Sprintf("No game numbers remain (max %d)", games.MaxGameNo),
		}, nil
	}
	for i := range bracket {
		bracket[i].GameNo = next + i
	}
	lastGameNo := next + len(bracket) - 1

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
	committed = true

	// The names map fetched above already covers every bracket team, so the
	// response conversion reuses it.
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
		if winner, ok := games.Champion(playoff); ok {
			champion = &winner
		}
	}

	participations, err := a.db.ListParticipationsForEvent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch participations for bracket", "error", err)

		return GetEventsV1EventIdBracket500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get bracket",
		}, nil
	}

	// Every team this response can mention in one union: bracket participants
	// plus every qualifying participant. Names are fetched exactly once.
	teamIDs := teamIDsInGames(playoff)
	for _, p := range participations {
		teamIDs = appendUniqueUUID(teamIDs, p.TeamID)
	}
	names := a.teamNames(ctx, teamIDs)

	placement := make([]PlayoffPlacement, 0)
	var ranked []games.RankedTeam
	if len(playoff) > 0 && games.BracketResolved(playoff) {
		ranked, err = computeRankedQualifying(event, stored, participations, names)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error("Failed to derive playoff rank list", "error", err)

			return GetEventsV1EventIdBracket500JSONResponse{
				Code:    InternalError,
				Message: "Failed to get bracket",
			}, nil
		}
		applySeedFallback(playoff, ranked)
		places, err := games.ComputePlacement(playoff, ranked)
		if err != nil {
			// A structurally valid bracket whose placement cannot be derived
			// is a data condition, not an outage: serve the bracket with an
			// empty placement and keep the read available.
			logger.Warn("Failed to compute bracket placement; serving empty placement", "error", err)
		} else {
			placement = playoffPlacements(places, ranked, names)
		}
	}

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

func (a *API) GetEventsV1EventIdBracketProjection(ctx context.Context, request GetEventsV1EventIdBracketProjectionRequestObject) (GetEventsV1EventIdBracketProjectionResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "GetEventsV1EventIdBracketProjection")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	event, found, err := a.loadEvent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch event for bracket projection", "error", err)

		return GetEventsV1EventIdBracketProjection500JSONResponse{
			Code:    InternalError,
			Message: "Failed to project bracket",
		}, nil
	}
	if !found {
		return GetEventsV1EventIdBracketProjection404JSONResponse{
			Code:    NotFound,
			Message: "Event not found",
		}, nil
	}

	// A projection is a live-qualifying view. Before the event starts the
	// field is not meaningful, and after finalization the official bracket is
	// authoritative.
	if event.Status.NormalizeDefault() != events.EventStatusInProgress {
		return GetEventsV1EventIdBracketProjection200JSONResponse{
			Games:     []Game{},
			Placement: []PlayoffPlacement{},
		}, nil
	}

	stored, err := a.db.ListGamesForEvent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch games for bracket projection", "error", err)

		return GetEventsV1EventIdBracketProjection500JSONResponse{
			Code:    InternalError,
			Message: "Failed to project bracket",
		}, nil
	}

	participations, err := a.db.ListParticipationsForEvent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch participations for bracket projection", "error", err)

		return GetEventsV1EventIdBracketProjection500JSONResponse{
			Code:    InternalError,
			Message: "Failed to project bracket",
		}, nil
	}

	teamIDs := teamIDsInGames(stored)
	for _, p := range participations {
		teamIDs = appendUniqueUUID(teamIDs, p.TeamID)
	}
	names := a.teamNames(ctx, teamIDs)

	seeds, err := games.ComputeProjectedSeeds(
		stored,
		games.StandingTeams(participations),
		names,
		event.Tiebreakers,
		event.PlayoffFieldSize,
	)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to compute projected seeds", "error", err)

		return GetEventsV1EventIdBracketProjection500JSONResponse{
			Code:    InternalError,
			Message: "Failed to project bracket",
		}, nil
	}
	if len(seeds) < games.MinPlayoffTeams {
		return GetEventsV1EventIdBracketProjection200JSONResponse{
			Games:     []Game{},
			Placement: []PlayoffPlacement{},
		}, nil
	}

	bracket, err := games.GenerateSingleElimination(event.ID, seeds)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to generate projected bracket", "error", err)

		return GetEventsV1EventIdBracketProjection500JSONResponse{
			Code:    InternalError,
			Message: "Failed to project bracket",
		}, nil
	}
	// The generator does not mint GameNo; projection rows are read-only
	// display rows, but they still need stable positive numbers for keys and
	// the public Game schema.
	for i := range bracket {
		bracket[i].GameNo = i + 1
	}

	respGames := make([]Game, 0, len(bracket))
	for _, g := range bracket {
		conv, err := gameToApiGame(g, names)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error("Failed to convert projected game", "error", err)

			return GetEventsV1EventIdBracketProjection500JSONResponse{
				Code:    InternalError,
				Message: "Failed to project bracket",
			}, nil
		}
		respGames = append(respGames, conv)
	}

	return GetEventsV1EventIdBracketProjection200JSONResponse{
		Games:     respGames,
		Placement: []PlayoffPlacement{},
	}, nil
}

// validatePlayoffGenerate checks that generation would produce a valid field
// without taking the permanent bracket marker, so a normal refusal (unresolved
// games, existing results, too few teams) never locks the event.
func (a *API) validatePlayoffGenerate(ctx context.Context, event events.Event, fieldSize *int) error {
	existing, participations, err := a.readPlayoffSeedInputs(ctx, event.ID, false)
	if err != nil {
		return err
	}
	_, _, err = a.plannedPlayoffField(ctx, event, existing, participations, fieldSize)
	return err
}

// loadPlayoffSeedSnapshot is the authoritative post-grant read used for the
// bracket write: every qualifying write is refused once the marker exists, so
// this strongly-consistent snapshot cannot be raced.
func (a *API) loadPlayoffSeedSnapshot(ctx context.Context, event events.Event, fieldSize *int) ([]uuid.UUID, map[string]string, []games.Game, error) {
	existing, participations, err := a.readPlayoffSeedInputs(ctx, event.ID, true)
	if err != nil {
		return nil, nil, nil, err
	}
	seeds, names, err := a.plannedPlayoffField(ctx, event, existing, participations, fieldSize)
	if err != nil {
		return nil, nil, nil, err
	}
	return seeds, names, existing, nil
}

func (a *API) readPlayoffSeedInputs(ctx context.Context, eventID uuid.UUID, consistent bool) ([]games.Game, []teams.Participation, error) {
	if consistent {
		existing, err := a.db.ListGamesForEventConsistent(ctx, eventID)
		if err != nil {
			return nil, nil, err
		}
		participations, err := a.db.ListParticipationsForEventConsistent(ctx, eventID)
		if err != nil {
			return nil, nil, err
		}
		return existing, participations, nil
	}
	existing, err := a.db.ListGamesForEvent(ctx, eventID)
	if err != nil {
		return nil, nil, err
	}
	participations, err := a.db.ListParticipationsForEvent(ctx, eventID)
	if err != nil {
		return nil, nil, err
	}
	return existing, participations, nil
}

// plannedPlayoffField applies generation's eligibility rules and derives the
// seeded field from the fetched inputs.
func (a *API) plannedPlayoffField(ctx context.Context, event events.Event, existing []games.Game, participations []teams.Participation, fieldSize *int) ([]uuid.UUID, map[string]string, error) {
	if qualifyingUnresolved(existing) {
		return nil, nil, &conflictError{msg: "Resolve all qualifying games before generating the playoff bracket"}
	}
	if playoffHasResult(existing) {
		return nil, nil, &conflictError{msg: "Playoff bracket has results; generation refused"}
	}

	nameIDs := teamIDsInGames(existing)
	for _, p := range participations {
		nameIDs = appendUniqueUUID(nameIDs, p.TeamID)
	}
	names := a.teamNames(ctx, nameIDs)

	ranked, err := computeRankedQualifying(event, existing, participations, names)
	if err != nil {
		return nil, nil, err
	}
	seeds, err := games.TrimPlayoffSeeds(ranked, fieldSize)
	if err != nil {
		return nil, nil, err
	}
	return seeds, names, nil
}

// computeRankedQualifying is the adapter shared by generation and the bracket
// read: it validates the event's stored tiebreak order and delegates the
// ranking to games.
func computeRankedQualifying(event events.Event, allGames []games.Game, participations []teams.Participation, names map[string]string) ([]games.RankedTeam, error) {
	order, err := tiebreakOrderForEvent(event)
	if err != nil {
		return nil, err
	}
	return games.ComputeRankedQualifying(allGames, games.StandingTeams(participations), names, order), nil
}

// applySeedFallback fills missing seeds on stored brackets that predate the
// Side.Seed field. The final qualifying order is the seed order, so its rank
// is the right value for every bracket participant.
func applySeedFallback(bracket []games.Game, ranked []games.RankedTeam) {
	if len(ranked) == 0 {
		return
	}
	seeds := make(map[uuid.UUID]int, len(ranked))
	for _, team := range ranked {
		seeds[team.TeamID] = team.QualifyingRank
	}
	for i := range bracket {
		for _, side := range []*games.Side{&bracket[i].SideA, &bracket[i].SideB} {
			if side.TeamID == nil || side.Seed != nil {
				continue
			}
			if seed, ok := seeds[*side.TeamID]; ok && seed > 0 {
				s := seed
				side.Seed = &s
			}
		}
	}
}

func playoffPlacements(places []games.TeamPlacement, ranked []games.RankedTeam, names map[string]string) []PlayoffPlacement {
	rankByTeam := make(map[uuid.UUID]int, len(ranked))
	for _, team := range ranked {
		rankByTeam[team.TeamID] = team.QualifyingRank
	}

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

// qualifyingUnresolved reports whether any qualifying game is still pending.
// Seeding must wait: an IN_PROGRESS or SCHEDULED result would change the
// standings the bracket was derived from.
func qualifyingUnresolved(stored []games.Game) bool {
	for _, g := range stored {
		if g.Phase != games.GamePhaseQualifying {
			continue
		}
		switch g.Status {
		case games.GameStatusScheduled, games.GameStatusInProgress:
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

// playoffAdvancements reads the current bracket and delegates result-write
// planning to games.
func (a *API) playoffAdvancements(ctx context.Context, updated games.Game) ([]games.ResultAdvancement, games.ChampionChange, error) {
	stored, err := a.db.ListGamesForEvent(ctx, updated.EventID)
	if err != nil {
		return nil, games.ChampionChange{}, err
	}
	return games.PlanResultWrite(stored, updated)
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

	status, message := gameErrorStatusWithSlotMessage(err, generationSlotOccupiedMessage)
	if status == http.StatusInternalServerError {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to generate playoff bracket", "error", err)
		message = "Failed to generate playoff bracket"
	}
	switch status {
	case http.StatusBadRequest:
		return PostEventsV1EventIdPlayoffsGenerate400JSONResponse{Code: InvalidBody, Message: message}
	case http.StatusNotFound:
		return PostEventsV1EventIdPlayoffsGenerate404JSONResponse{Code: NotFound, Message: message}
	case http.StatusConflict:
		return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{Code: Conflict, Message: message}
	default:
		return PostEventsV1EventIdPlayoffsGenerate500JSONResponse{Code: InternalError, Message: message}
	}
}
