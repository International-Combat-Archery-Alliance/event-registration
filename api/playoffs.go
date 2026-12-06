package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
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
	// the event must be running.
	if time.Now().Before(event.RegistrationCloseTime) {
		return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
			Code:    Conflict,
			Message: "Registration is still open",
		}, nil
	}
	phase := event.Phase.NormalizeDefault()
	if phase != events.EventPhaseQualifying && phase != events.EventPhasePlayoffs {
		return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
			Code:    Conflict,
			Message: "Event must be QUALIFYING or PLAYOFFS to generate",
		}, nil
	}

	if request.Body == nil || request.Body.Type != SINGLEELIMINATION {
		return PostEventsV1EventIdPlayoffsGenerate400JSONResponse{
			Code:    InvalidBody,
			Message: "Only SINGLE_ELIMINATION is supported",
		}, nil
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

	if event.PlayoffFieldSize == nil {
		return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
			Code:    Conflict,
			Message: "Playoff field size must be set before generating the bracket",
		}, nil
	}
	fieldSize := *event.PlayoffFieldSize

	// The seed snapshot is an authoritative write input: read every game and
	// participation page strongly consistently so a result or roster commit
	// reflected in the event version can never be missing from the snapshot.
	existing, err := a.db.ListGamesForEventConsistent(ctx, event.ID)
	if err != nil {
		return a.playoffGenerateErrorResponse(span, logger, err), nil
	}
	if qualifyingUnresolved(existing) {
		return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
			Code:    Conflict,
			Message: "Resolve all qualifying games before generating the playoff bracket",
		}, nil
	}
	if playoffHasResult(existing) {
		return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
			Code:    Conflict,
			Message: "Playoff bracket has live or recorded results; finish or retract them before regenerating",
		}, nil
	}

	participations, err := a.db.ListParticipationsForEventConsistent(ctx, event.ID)
	if err != nil {
		return a.playoffGenerateErrorResponse(span, logger, err), nil
	}

	participantIDs := make([]uuid.UUID, 0, len(participations))
	for _, p := range participations {
		participantIDs = append(participantIDs, p.TeamID)
	}
	names, err := a.strictTeamNames(ctx, participantIDs)
	if err != nil {
		return a.playoffGenerateErrorResponse(span, logger, err), nil
	}

	order, err := tiebreakOrderForEvent(event)
	if err != nil {
		return a.playoffGenerateErrorResponse(span, logger, err), nil
	}
	standings := games.ComputeStandings(existing, games.StandingTeams(participations), names, order)
	rankedStanding, ranked := rankedQualifying(standings)
	seeds, err := games.TrimPlayoffSeeds(ranked, fieldSize)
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

	next := nextGameNo(event.LastGameNo)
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

	snapshot := games.BracketSnapshot{
		EventID:    event.ID,
		Version:    event.Version + 1,
		Qualifying: rankedStanding,
		Seeds:      make([]games.BracketSeed, 0, len(seeds)),
	}
	for i, teamID := range seeds {
		snapshot.Seeds = append(snapshot.Seeds, games.BracketSeed{
			TeamID:         teamID,
			Seed:           i + 1,
			QualifyingRank: ranked[i].QualifyingRank,
		})
	}

	if err := a.db.ReplaceBracket(ctx, event.ID, event.Version, phase, snapshot, lastGameNo, bracket); err != nil {
		return a.playoffGenerateErrorResponse(span, logger, err), nil
	}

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

	event, found, err := a.loadEventConsistent(ctx, request.EventId)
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
	finalized := event.Phase.NormalizeDefault() == events.EventPhaseFinalized
	if champion == nil && !finalized {
		if winner, ok := games.Champion(playoff); ok {
			champion = &winner
		}
	}

	names := a.teamNames(ctx, teamIDsInGames(playoff))

	placement := make([]PlayoffPlacement, 0)
	if finalized {
		// Official placement comes only from the frozen final record once the
		// event is FINALIZED; bracket rows and the seed snapshot are no longer
		// authoritative for placement.
		if len(playoff) > 0 {
			final, ok, err := a.db.GetFinalStandings(ctx, request.EventId)
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
				logger.Error("Failed to fetch final standings for bracket", "error", err)

				return GetEventsV1EventIdBracket500JSONResponse{
					Code:    InternalError,
					Message: "Failed to get bracket",
				}, nil
			}
			if !ok {
				span.SetStatus(codes.Error, "finalized event has no final standings snapshot")
				logger.Error("Finalized event has no final standings snapshot", "event-id", request.EventId.String())

				return GetEventsV1EventIdBracket500JSONResponse{
					Code:    InternalError,
					Message: "Failed to get bracket",
				}, nil
			}
			placement = finalStandingsPlacements(final)
		}
	} else if len(playoff) > 0 && games.BracketResolved(playoff) {
		snapshot, ok, err := a.db.GetBracketSnapshot(ctx, request.EventId)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error("Failed to fetch bracket snapshot", "error", err)

			return GetEventsV1EventIdBracket500JSONResponse{
				Code:    InternalError,
				Message: "Failed to get bracket",
			}, nil
		}
		if ok {
			ranked := snapshotRanked(snapshot)
			places, err := games.ComputePlacement(playoff, ranked)
			if err != nil {
				// A structurally valid bracket whose placement cannot be
				// derived is a data condition, not an outage: serve the
				// bracket with an empty placement and keep the read available.
				logger.Warn("Failed to compute bracket placement; serving empty placement", "error", err)
			} else {
				placement = playoffPlacements(places, snapshot)
			}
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

	// A projection is a live-qualifying view. Before qualifying or after the
	// bracket/final record exists it is not meaningful.
	if event.Phase.NormalizeDefault() != events.EventPhaseQualifying {
		return GetEventsV1EventIdBracketProjection200JSONResponse{
			Games:     []Game{},
			Placement: []PlayoffPlacement{},
		}, nil
	}
	if event.PlayoffFieldSize == nil {
		return GetEventsV1EventIdBracketProjection409JSONResponse{
			Code:    Conflict,
			Message: "Playoff field size must be set before projecting the bracket",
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

	participantIDs := make([]uuid.UUID, 0, len(participations))
	for _, p := range participations {
		participantIDs = append(participantIDs, p.TeamID)
	}
	names, err := a.strictTeamNames(ctx, participantIDs)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to read competitive team names for projection", "error", err)

		return GetEventsV1EventIdBracketProjection500JSONResponse{
			Code:    InternalError,
			Message: "Failed to project bracket",
		}, nil
	}

	seeds, err := games.ComputeProjectedSeeds(
		stored,
		games.StandingTeams(participations),
		names,
		event.Tiebreakers,
		*event.PlayoffFieldSize,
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

// rankedQualifying splits standings into the complete ranked list (used by the
// frozen snapshot) and the ID/rank form placement needs.
func rankedQualifying(standings []games.TeamStanding) ([]games.TeamStanding, []games.RankedTeam) {
	rankedStanding := make([]games.TeamStanding, 0, len(standings))
	ranked := make([]games.RankedTeam, 0, len(standings))
	for _, standing := range standings {
		if standing.DNS {
			continue
		}
		rankedStanding = append(rankedStanding, standing)
		ranked = append(ranked, games.RankedTeam{
			TeamID:         standing.TeamID,
			QualifyingRank: standing.QualifyingRank,
		})
	}
	return rankedStanding, ranked
}

func snapshotRanked(snapshot games.BracketSnapshot) []games.RankedTeam {
	ranked := make([]games.RankedTeam, 0, len(snapshot.Qualifying))
	for _, standing := range snapshot.Qualifying {
		if standing.DNS {
			continue
		}
		ranked = append(ranked, games.RankedTeam{
			TeamID:         standing.TeamID,
			QualifyingRank: standing.QualifyingRank,
		})
	}
	return ranked
}

// finalStandingsPlacements turns the frozen official record into bracket
// placement rows. DNS/unplaced entries carry no placement and are omitted.
func finalStandingsPlacements(final games.FinalStandings) []PlayoffPlacement {
	out := make([]PlayoffPlacement, 0, len(final.Entries))
	for _, entry := range final.Entries {
		if entry.Placement == nil {
			continue
		}
		placement := PlayoffPlacement{
			TeamId:    entry.TeamID,
			Placement: *entry.Placement,
		}
		if entry.TeamName != "" {
			name := entry.TeamName
			placement.TeamName = &name
		}
		rank := entry.QualifyingRank
		placement.QualifyingRank = &rank
		out = append(out, placement)
	}
	return out
}

func playoffPlacements(places []games.TeamPlacement, snapshot games.BracketSnapshot) []PlayoffPlacement {
	rankByTeam := make(map[uuid.UUID]int, len(snapshot.Qualifying))
	names := make(map[uuid.UUID]string, len(snapshot.Qualifying))
	for _, standing := range snapshot.Qualifying {
		rankByTeam[standing.TeamID] = standing.QualifyingRank
		names[standing.TeamID] = standing.TeamName
	}

	out := make([]PlayoffPlacement, 0, len(places))
	for _, p := range places {
		placement := PlayoffPlacement{
			TeamId:    p.TeamID,
			Placement: p.Placement,
		}
		if name, ok := names[p.TeamID]; ok && name != "" {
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

// playoffResultPlan validates the reverse-order correction protocol against
// the current bracket, then delegates the advancement plan to games.
func (a *API) playoffResultPlan(ctx context.Context, stored, updated games.Game) ([]games.ResultAdvancement, games.ChampionChange, error) {
	bracket, err := a.db.ListGamesForEvent(ctx, updated.EventID)
	if err != nil {
		return nil, games.ChampionChange{}, err
	}
	if err := games.ValidatePlayoffResultChange(bracket, stored, updated); err != nil {
		return nil, games.ChampionChange{}, err
	}
	return games.PlanResultWrite(bracket, updated)
}

func (a *API) playoffGenerateErrorResponse(span trace.Span, logger *slog.Logger, err error) PostEventsV1EventIdPlayoffsGenerateResponseObject {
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
