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
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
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
	if request.Body.NumTeams != nil {
		n := *request.Body.NumTeams
		if n < minPlayoffTeams || n > maxPlayoffTeams {
			return PostEventsV1EventIdPlayoffsGenerate400JSONResponse{
				Code:    InvalidBody,
				Message: fmt.Sprintf("numTeams must be between %d and %d", minPlayoffTeams, maxPlayoffTeams),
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
	if _, _, _, err := a.loadPlayoffSeedInputs(ctx, event, fieldSize, false); err != nil {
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

	seeds, names, existing, err := a.loadPlayoffSeedInputs(ctx, event, fieldSize, true)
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
	// The generator is unit-tested, but validate its output before storage:
	// a malformed graph would poison every later result and bracket read.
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
		// Belt-and-braces for rows written before the event mirror existed:
		// the bracket itself is still authoritative.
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

	seeds, err := computeProjectedSeeds(event, stored, participations, names, event.PlayoffFieldSize)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to compute projected seeds", "error", err)

		return GetEventsV1EventIdBracketProjection500JSONResponse{
			Code:    InternalError,
			Message: "Failed to project bracket",
		}, nil
	}
	if len(seeds) < minPlayoffTeams {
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

// loadPlayoffSeedInputs fetches the field, validates that the qualifying
// schedule is settled, and returns the trimmed seed list. The pre-grant call
// (consistent=false) exists so a normal refusal never takes the permanent
// bracket marker; the post-grant call (consistent=true) is the authoritative
// snapshot used for the bracket write.
func (a *API) loadPlayoffSeedInputs(ctx context.Context, event events.Event, fieldSize *int, consistent bool) ([]uuid.UUID, map[string]string, []games.Game, error) {
	var existing []games.Game
	var participations []teams.Participation
	var err error
	if consistent {
		existing, err = a.db.ListGamesForEventConsistent(ctx, event.ID)
		if err != nil {
			return nil, nil, nil, err
		}
		participations, err = a.db.ListParticipationsForEventConsistent(ctx, event.ID)
		if err != nil {
			return nil, nil, nil, err
		}
	} else {
		existing, err = a.db.ListGamesForEvent(ctx, event.ID)
		if err != nil {
			return nil, nil, nil, err
		}
		participations, err = a.db.ListParticipationsForEvent(ctx, event.ID)
		if err != nil {
			return nil, nil, nil, err
		}
	}

	if qualifyingUnresolved(existing) {
		return nil, nil, nil, &conflictError{msg: "Resolve all qualifying games before generating the playoff bracket"}
	}
	if playoffHasResult(existing) {
		return nil, nil, nil, &conflictError{msg: "Playoff bracket has results; generation refused"}
	}

	nameIDs := teamIDsInGames(existing)
	for _, p := range participations {
		nameIDs = appendUniqueUUID(nameIDs, p.TeamID)
	}
	names := a.teamNames(ctx, nameIDs)

	ranked, err := computeRankedQualifying(event, existing, participations, names)
	if err != nil {
		return nil, nil, nil, err
	}
	seeds, err := trimPlayoffSeeds(ranked, fieldSize)
	if err != nil {
		return nil, nil, nil, err
	}
	return seeds, names, existing, nil
}

func trimPlayoffSeeds(ranked []games.RankedTeam, fieldSize *int) ([]uuid.UUID, error) {
	seeds := make([]uuid.UUID, len(ranked))
	for i, team := range ranked {
		seeds[i] = team.TeamID
	}

	if fieldSize != nil {
		n := *fieldSize
		if n < minPlayoffTeams || n > maxPlayoffTeams {
			return nil, &conflictError{
				msg:        fmt.Sprintf("playoff field size must be between %d and %d", minPlayoffTeams, maxPlayoffTeams),
				badRequest: true,
			}
		}
		if n > len(seeds) {
			return nil, &conflictError{
				msg: fmt.Sprintf("Requested %d teams but only %d are qualified", n, len(seeds)),
			}
		}
		seeds = seeds[:n]
	} else if len(seeds) > maxPlayoffTeams {
		return nil, &conflictError{
			msg: fmt.Sprintf("More than %d teams qualified; set a playoff field size or specify numTeams between %d and %d", maxPlayoffTeams, minPlayoffTeams, maxPlayoffTeams),
		}
	}
	if len(seeds) < minPlayoffTeams {
		return nil, &conflictError{msg: "Not enough qualified teams"}
	}
	return seeds, nil
}

// computeProjectedSeeds orders the current qualifying standings for a live
// bracket projection. Only teams that have actually played a resolved
// qualifying game are eligible: a projection should reflect results, not the
// alphabetical order of an untouched field.
func computeProjectedSeeds(event events.Event, allGames []games.Game, participations []teams.Participation, names map[string]string, fieldSize *int) ([]uuid.UUID, error) {
	if fieldSize == nil || *fieldSize < minPlayoffTeams || *fieldSize > maxPlayoffTeams {
		return nil, nil
	}

	order, err := tiebreakOrderForEvent(event)
	if err != nil {
		return nil, err
	}

	standingTeams := make([]games.StandingTeam, 0, len(participations))
	for _, p := range participations {
		standingTeams = append(standingTeams, games.StandingTeam{TeamID: p.TeamID, Status: p.Status})
	}
	standings := games.ComputeStandings(allGames, standingTeams, names, order)

	seeds := make([]uuid.UUID, 0, len(standings))
	for _, s := range standings {
		if s.DNS || s.GP == 0 {
			continue
		}
		seeds = append(seeds, s.TeamID)
	}

	// Wait for enough teams to have played before showing a projected
	// bracket: a partial field would change shape on every result.
	if len(seeds) < *fieldSize {
		return nil, nil
	}
	return seeds[:*fieldSize], nil
}

// computeRankedQualifying is the pure authority shared by generation and the
// bracket read: it takes the participation list the caller already fetched and
// the team-name join it already built.
func computeRankedQualifying(event events.Event, allGames []games.Game, participations []teams.Participation, names map[string]string) ([]games.RankedTeam, error) {
	order, err := tiebreakOrderForEvent(event)
	if err != nil {
		return nil, err
	}

	standingTeams := make([]games.StandingTeam, 0, len(participations))
	for _, p := range participations {
		standingTeams = append(standingTeams, games.StandingTeam{TeamID: p.TeamID, Status: p.Status})
	}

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

// playoffAdvancements turns a playoff result into the downstream slot
// mutations the storage layer applies in the same transaction. The domain
// helper owns provenance: a corrected result overwrites only this game's own
// auto-fill, a retraction clears only this game's own auto-fill, and an admin
// override is never touched. For a clear change the Advancement keeps a zero
// TeamID; Target carries the desired (empty) side, and that is authoritative.
func (a *API) playoffAdvancements(ctx context.Context, updated games.Game) ([]games.ResultAdvancement, games.ChampionChange, error) {
	stored, err := a.db.ListGamesForEvent(ctx, updated.EventID)
	if err != nil {
		return nil, games.ChampionChange{}, err
	}
	byID := make(map[uuid.UUID]games.Game, len(stored))
	for _, g := range stored {
		byID[g.ID] = g
	}

	changes := games.ResolveSlotChanges(stored, updated)
	advances := make([]games.ResultAdvancement, 0, len(changes))
	for _, change := range changes {
		target, ok := byID[change.TargetID]
		if !ok {
			return nil, games.ChampionChange{}, fmt.Errorf("playoff advancement target %s not found", change.TargetID)
		}

		switch change.Slot {
		case games.GameSlotA:
			target.SideA = targetSide(updated.ID, change.TeamID, change.Seed)
		case games.GameSlotB:
			target.SideB = targetSide(updated.ID, change.TeamID, change.Seed)
		default:
			return nil, games.ChampionChange{}, fmt.Errorf("invalid playoff advancement slot %q", change.Slot)
		}

		advancement := games.Advancement{TargetID: change.TargetID, Slot: change.Slot, Seed: change.Seed}
		if change.TeamID != nil {
			advancement.TeamID = *change.TeamID
		}
		advances = append(advances, games.ResultAdvancement{
			Advancement:   advancement,
			Target:        target,
			TargetVersion: target.Version,
		})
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

// targetSide builds the side state for a slot change: a fill records the
// feeder as provenance and carries the original seed, a clear empties the side.
func targetSide(feederID uuid.UUID, teamID *uuid.UUID, seed *int) games.Side {
	if teamID == nil {
		return games.Side{}
	}
	feeder := feederID
	return games.Side{TeamID: teamID, Seed: seed, AdvancedFrom: &feeder}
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
		case games.REASON_QUALIFYING_LOCKED:
			return PostEventsV1EventIdPlayoffsGenerate409JSONResponse{
				Code:    Conflict,
				Message: playoffLockedText,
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
