package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

func (a *API) GetEventsV1EventIdGames(ctx context.Context, request GetEventsV1EventIdGamesRequestObject) (GetEventsV1EventIdGamesResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "GetEventsV1EventIdGames")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	if _, found, err := a.loadEvent(ctx, request.EventId); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch event for games", "error", err)

		return GetEventsV1EventIdGames500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get games",
		}, nil
	} else if !found {
		return GetEventsV1EventIdGames404JSONResponse{
			Code:    NotFound,
			Message: "Event not found",
		}, nil
	}

	stored, err := a.db.ListGamesForEvent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch games", "error", err)

		return GetEventsV1EventIdGames500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get games",
		}, nil
	}

	names := a.teamNames(ctx, teamIDsInGames(stored))

	resp := make([]Game, 0, len(stored))
	for _, g := range stored {
		conv, err := gameToApiGame(g, names)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error("Failed to convert game", "error", err)

			return GetEventsV1EventIdGames500JSONResponse{
				Code:    InternalError,
				Message: "Failed to get games",
			}, nil
		}
		resp = append(resp, conv)
	}

	return GetEventsV1EventIdGames200JSONResponse{Games: resp}, nil
}

func (a *API) GetEventsV1EventIdStandings(ctx context.Context, request GetEventsV1EventIdStandingsRequestObject) (GetEventsV1EventIdStandingsResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "GetEventsV1EventIdStandings")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	event, found, err := a.loadEventConsistent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch event for standings", "error", err)

		return GetEventsV1EventIdStandings500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get standings",
		}, nil
	}
	if !found {
		return GetEventsV1EventIdStandings404JSONResponse{
			Code:    NotFound,
			Message: "Event not found",
		}, nil
	}

	// A finalized event has one official record. Serve it verbatim: deriving
	// from current games, participations, bracket rows, or team names would
	// let later edits rewrite history.
	if event.Phase.NormalizeDefault() == events.EventPhaseFinalized {
		final, ok, err := a.db.GetFinalStandings(ctx, request.EventId)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error("Failed to fetch final standings", "error", err)

			return GetEventsV1EventIdStandings500JSONResponse{
				Code:    InternalError,
				Message: "Failed to get standings",
			}, nil
		}
		if !ok {
			span.SetStatus(codes.Error, "finalized event has no final standings snapshot")
			logger.Error("Finalized event has no final standings snapshot", "event-id", request.EventId.String())

			return GetEventsV1EventIdStandings500JSONResponse{
				Code:    InternalError,
				Message: "Failed to get standings",
			}, nil
		}

		resp := make([]Standing, 0, len(final.Entries))
		for _, entry := range final.Entries {
			name := entry.TeamName
			if name == "" {
				name = entry.TeamID.String()
			}
			resp = append(resp, Standing{
				TeamId:         entry.TeamID,
				TeamName:       name,
				Gp:             entry.GP,
				Wins:           entry.Wins,
				Draws:          entry.Draws,
				Losses:         entry.Losses,
				Pf:             entry.PF,
				Pa:             entry.PA,
				Net:            entry.Net,
				QualifyingRank: entry.QualifyingRank,
				Dns:            entry.DNS,
				Placement:      entry.Placement,
			})
		}

		return GetEventsV1EventIdStandings200JSONResponse{Standings: resp}, nil
	}
	order, err := tiebreakOrderForEvent(event)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Event carries an invalid tiebreak order", "error", err)

		return GetEventsV1EventIdStandings500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get standings",
		}, nil
	}

	participations, err := a.db.ListParticipationsForEvent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch participations", "error", err)

		return GetEventsV1EventIdStandings500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get standings",
		}, nil
	}

	// Every listed entry is fed to the derivation with its real status:
	// non-CONFIRMED teams must appear as DNS rather than vanish or (worse)
	// count as participants (RFC-0002 §5, D5).
	standingTeams := games.StandingTeams(participations)
	participantIDs := make([]uuid.UUID, 0, len(participations))
	for _, p := range participations {
		participantIDs = append(participantIDs, p.TeamID)
	}

	stored, err := a.db.ListGamesForEvent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch games for standings", "error", err)

		return GetEventsV1EventIdStandings500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get standings",
		}, nil
	}

	names, err := a.strictTeamNames(ctx, participantIDs)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to read competitive team names for standings", "error", err)

		return GetEventsV1EventIdStandings500JSONResponse{
			Code:    InternalError,
			Message: "Failed to get standings",
		}, nil
	}
	derived := games.ComputeStandings(stored, standingTeams, names, order)
	resp := make([]Standing, 0, len(derived))
	for _, s := range derived {
		resp = append(resp, Standing{
			TeamId:         s.TeamID,
			TeamName:       displayStandingName(s),
			Gp:             s.GP,
			Wins:           s.Wins,
			Draws:          s.Draws,
			Losses:         s.Losses,
			Pf:             s.PF,
			Pa:             s.PA,
			Net:            s.Net,
			QualifyingRank: s.QualifyingRank,
			Dns:            s.DNS,
		})
	}

	return GetEventsV1EventIdStandings200JSONResponse{Standings: resp}, nil
}

func displayStandingName(s games.TeamStanding) string {
	if s.TeamName != "" {
		return s.TeamName
	}
	return s.TeamID.String()
}

func (a *API) PostEventsV1EventIdGamesGenerate(ctx context.Context, request PostEventsV1EventIdGamesGenerateRequestObject) (PostEventsV1EventIdGamesGenerateResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "PostEventsV1EventIdGamesGenerate")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	event, found, err := a.loadEvent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch event for generate", "error", err)

		return PostEventsV1EventIdGamesGenerate500JSONResponse{
			Code:    InternalError,
			Message: "Failed to generate schedule",
		}, nil
	}
	if !found {
		return PostEventsV1EventIdGamesGenerate404JSONResponse{
			Code:    NotFound,
			Message: "Event not found",
		}, nil
	}

	if time.Now().Before(event.RegistrationCloseTime) {
		return PostEventsV1EventIdGamesGenerate409JSONResponse{
			Code:    Conflict,
			Message: "Registration is still open",
		}, nil
	}
	if event.Phase.NormalizeDefault() == events.EventPhaseFinalized {
		return PostEventsV1EventIdGamesGenerate409JSONResponse{
			Code:    Conflict,
			Message: "Event is FINALIZED; schedule locked",
		}, nil
	}
	if event.Phase.NormalizeDefault() == events.EventPhasePlayoffs {
		return PostEventsV1EventIdGamesGenerate409JSONResponse{
			Code:    Conflict,
			Message: playoffLockedText,
		}, nil
	}
	if event.Phase.NormalizeDefault() != events.EventPhaseQualifying {
		return PostEventsV1EventIdGamesGenerate409JSONResponse{
			Code:    Conflict,
			Message: "Event must be QUALIFYING to generate",
		}, nil
	}

	order, err := tiebreakOrderForEvent(event)
	if err != nil {
		return a.generateErrorResponse(span, logger, err), nil
	}

	// Generation inputs are authoritative write inputs: read them strongly
	// consistently after the event version, so a mutation reflected in the
	// version cannot be missing from the schedule we are about to stage.
	participations, err := a.db.ListParticipationsForEventConsistent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch participations for generate", "error", err)

		return PostEventsV1EventIdGamesGenerate500JSONResponse{
			Code:    InternalError,
			Message: "Failed to generate schedule",
		}, nil
	}

	confirmed := make([]uuid.UUID, 0, len(participations))
	for _, p := range participations {
		if p.Status == teams.ParticipationStatusConfirmed {
			confirmed = append(confirmed, p.TeamID)
		}
	}
	if len(confirmed) == 0 {
		return PostEventsV1EventIdGamesGenerate409JSONResponse{
			Code:    Conflict,
			Message: "No CONFIRMED teams to schedule",
		}, nil
	}

	existing, err := a.db.ListGamesForEventConsistent(ctx, request.EventId)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to fetch existing games", "error", err)

		return PostEventsV1EventIdGamesGenerate500JSONResponse{
			Code:    InternalError,
			Message: "Failed to generate schedule",
		}, nil
	}
	// Match format is display metadata applied only to the rows this request
	// generates. Preserved results and carried rounds keep the format they
	// were recorded with.
	format := matchFormatFromApi(request.Body.MatchFormat)
	if format != nil {
		if err := format.Validate(); err != nil {
			return PostEventsV1EventIdGamesGenerate400JSONResponse{
				Code:    InvalidBody,
				Message: domainErrorMessage(err),
			}, nil
		}
	}

	// Build (and therefore validate) the whole replacement schedule before
	// touching storage: a generator failure can never leave a half-built
	// revision behind.
	schedule, err := a.buildSchedule(ctx, event.ID, *request.Body, existing, confirmed, nextGameNo(event.LastGameNo), order, format)
	if err != nil {
		return a.generateErrorResponse(span, logger, err), nil
	}

	// The generation is staged under a new revision and becomes visible only
	// on commit. Validation needs no exclusivity, so the begin comes after
	// every cheap 409 and after buildSchedule: a refused generate does not
	// bump the event Version. The begin CAS serializes against the event
	// snapshot this handler validated; staging chunks are bound to the job,
	// and any accepted active mutation clears the pending record so a stale
	// job can neither stage nor commit.
	job := games.PendingQualifyingWrite{
		JobID:        uuid.New(),
		BaseRevision: event.ActiveQualifyingRevision,
		// Revisions come from the event-version namespace: begin increments
		// the version to this value, so no later generation can ever reuse an
		// abandoned revision's staged rows.
		NewRevision:   event.Version + 1,
		NewLastGameNo: lastGameNoFor(schedule.games, event.LastGameNo),
	}
	if err := a.db.BeginQualifyingWrite(ctx, event.ID, event.Version, job); err != nil {
		return a.generateErrorResponse(span, logger, err), nil
	}
	if err := a.db.StageQualifyingGames(ctx, event.ID, job, schedule.games); err != nil {
		return a.generateErrorResponse(span, logger, err), nil
	}
	if err := a.db.CommitQualifyingWrite(ctx, event.ID, job); err != nil {
		return a.generateErrorResponse(span, logger, err), nil
	}
	for i := range schedule.games {
		schedule.games[i].Revision = job.NewRevision
	}

	// The response is the event's new active schedule, not just a diff. The
	// target revision is self-contained: it includes preserved results and
	// any carried Swiss rounds.
	all := scheduleOrder(schedule.games)

	names := a.teamNames(ctx, teamIDsInGames(all))

	resp := make([]Game, 0, len(all))
	for _, g := range all {
		conv, err := gameToApiGame(g, names)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			logger.Error("Failed to convert game", "error", err)

			return PostEventsV1EventIdGamesGenerate500JSONResponse{
				Code:    InternalError,
				Message: "Failed to generate schedule",
			}, nil
		}
		resp = append(resp, conv)
	}

	return PostEventsV1EventIdGamesGenerate200JSONResponse{Games: resp}, nil
}

// generatedSchedule is the fully validated next active revision: the complete
// set of QUALIFYING rows that will be staged under the new revision. It is
// self-contained, so preserved results and carried Swiss rounds are included
// as rows rather than left behind in the old revision.
type generatedSchedule struct {
	games []games.Game
}

// scheduleOrder returns games in schedule order: QUALIFYING before PLAYOFF,
// then round, then seq.
func scheduleOrder(in []games.Game) []games.Game {
	out := append([]games.Game(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Phase != out[j].Phase {
			return out[i].Phase == games.GamePhaseQualifying
		}
		if out[i].Round != out[j].Round {
			return out[i].Round < out[j].Round
		}
		return out[i].Seq < out[j].Seq
	})
	return out
}

func (a *API) buildSchedule(ctx context.Context, eventID uuid.UUID, body GenerateRequest, existing []games.Game, confirmed []uuid.UUID, next int, order games.TiebreakOrder, format *games.MatchFormat) (generatedSchedule, error) {
	switch body.Format {
	case ROUNDROBIN:
		if body.Round != nil {
			return generatedSchedule{}, errRoundAppliesToSwissOnly
		}
		return buildRoundRobin(eventID, body, existing, confirmed, next, format)
	case SWISS:
		if body.Mirror != nil && *body.Mirror {
			return generatedSchedule{}, errMirrorAppliesToRoundRobinOnly
		}
		names, err := a.strictTeamNames(ctx, confirmed)
		if err != nil {
			return generatedSchedule{}, err
		}
		return buildSwiss(ctx, eventID, body, existing, confirmed, names, next, order, format)
	default:
		return generatedSchedule{}, errUnknownFormat
	}
}

var (
	errRoundAppliesToSwissOnly       = &conflictError{msg: "Round applies to Swiss only", badRequest: true}
	errMirrorAppliesToRoundRobinOnly = &conflictError{msg: "Mirror applies to round robin only", badRequest: true}
	errUnknownFormat                 = &conflictError{msg: "Unknown format", badRequest: true}
)

// buildRoundRobin regenerates the whole qualifying schedule. Recorded
// results are never dropped: a generated game whose slot holds the same
// pairing is preserved as-is, and the preserved row is staged into the new
// revision. A different pairing at that slot means the regenerated field
// disagrees with what was played, so the request is refused (the admin can
// retract the result first).
func buildRoundRobin(eventID uuid.UUID, body GenerateRequest, existing []games.Game, confirmed []uuid.UUID, next int, format *games.MatchFormat) (generatedSchedule, error) {
	if len(existing) > 0 && !replaceRequested(body) {
		return generatedSchedule{}, &conflictError{msg: "Games already exist; pass replace to regenerate"}
	}
	if replaceRequested(body) {
		if err := rejectLiveQualifyingGames(existing, nil); err != nil {
			return generatedSchedule{}, err
		}
	}

	mirror := body.Mirror != nil && *body.Mirror
	generated, err := games.GenerateRoundRobin(eventID, confirmed, mirror)
	if err != nil {
		return generatedSchedule{}, err
	}
	generated, preserved, err := preserveRecordedResults(generated, existing, nil)
	if err != nil {
		return generatedSchedule{}, err
	}
	minted, err := mintGameNos(generated, next)
	if err != nil {
		return generatedSchedule{}, err
	}
	applyMatchFormat(minted, format)

	// The new revision must contain the preserved results too: after commit
	// the old active revision is no longer visible.
	target := make([]games.Game, 0, len(minted)+len(preserved))
	target = append(target, minted...)
	target = append(target, preserved...)
	return generatedSchedule{games: target}, nil
}

func buildSwiss(ctx context.Context, eventID uuid.UUID, body GenerateRequest, existing []games.Game, confirmed []uuid.UUID, names map[string]string, next int, order games.TiebreakOrder, format *games.MatchFormat) (generatedSchedule, error) {
	max := maxRound(existing)
	round := max + 1
	if body.Round != nil {
		round = *body.Round
	}
	if replaceRequested(body) {
		if err := rejectLiveQualifyingGames(existing, &round); err != nil {
			return generatedSchedule{}, err
		}
	}

	prior := qualifyingGames(existing)
	if replaceRequested(body) {
		prior = qualifyingGamesWithoutRound(existing, round)
	} else if body.Round != nil && round != max+1 {
		if round <= max {
			return generatedSchedule{}, &conflictError{msg: "Swiss round already generated"}
		}
		return generatedSchedule{}, &conflictError{msg: fmt.Sprintf("Swiss rounds must be generated in order; next round is %d", max+1)}
	}

	generated, err := games.GenerateSwissRound(ctx, eventID, confirmed, names, prior, round, order)
	if err != nil {
		return generatedSchedule{}, err
	}
	// Recorded results in the regenerated round are part of the round, not
	// input to its pairing (only prior rounds feed standings): keep a result
	// whose slot still holds the same pairing, refuse a mismatch, and carry
	// any recorded result at a non-generated slot in this round forward.
	generated, preserved, err := preserveRecordedResults(generated, existing, &round)
	if err != nil {
		return generatedSchedule{}, err
	}
	minted, err := mintGameNos(generated, next)
	if err != nil {
		return generatedSchedule{}, err
	}
	applyMatchFormat(minted, format)

	// The target revision carries every qualifying row that must remain
	// visible (prior rounds, or the rounds around a replaced one) plus the
	// preserved results and the newly minted rows.
	target := make([]games.Game, 0, len(prior)+len(minted)+len(preserved))
	target = append(target, prior...)
	target = append(target, minted...)
	target = append(target, preserved...)
	return generatedSchedule{games: target}, nil
}

// lastGameNoFor returns the monotonic high-water mark the commit installs:
// the previous mark, or the largest game number in the target revision if it
// already carries higher preserved numbers.
func lastGameNoFor(target []games.Game, previous int) int {
	last := previous
	for _, g := range target {
		if g.GameNo > last {
			last = g.GameNo
		}
	}
	return last
}

// applyMatchFormat sets the requested display format on newly minted rows.
// Carried Swiss rounds and preserved results are not touched: their recorded
// format belongs to the existing row, not to this request.
func applyMatchFormat(list []games.Game, format *games.MatchFormat) {
	for i := range list {
		list[i].MatchFormat = format
	}
}

func (a *API) generateErrorResponse(span trace.Span, logger *slog.Logger, err error) PostEventsV1EventIdGamesGenerateResponseObject {
	var conflict *conflictError
	if errors.As(err, &conflict) {
		if conflict.badRequest {
			return PostEventsV1EventIdGamesGenerate400JSONResponse{
				Code:    InvalidBody,
				Message: conflict.msg,
			}
		}
		return PostEventsV1EventIdGamesGenerate409JSONResponse{
			Code:    Conflict,
			Message: conflict.msg,
		}
	}

	status, message := gameErrorStatusWithSlotMessage(err, generationSlotOccupiedMessage)
	if status == http.StatusInternalServerError {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to generate schedule", "error", err)
		message = "Failed to generate schedule"
	}
	switch status {
	case http.StatusBadRequest:
		return PostEventsV1EventIdGamesGenerate400JSONResponse{Code: InvalidBody, Message: message}
	case http.StatusNotFound:
		return PostEventsV1EventIdGamesGenerate404JSONResponse{Code: NotFound, Message: message}
	case http.StatusConflict:
		return PostEventsV1EventIdGamesGenerate409JSONResponse{Code: Conflict, Message: message}
	default:
		return PostEventsV1EventIdGamesGenerate500JSONResponse{Code: InternalError, Message: message}
	}
}

type conflictError struct {
	msg        string
	badRequest bool
}

func (e *conflictError) Error() string {
	return e.msg
}

func replaceRequested(body GenerateRequest) bool {
	return body.Replace != nil && *body.Replace
}

// nextGameNo is the next game number to mint: one past the event's LastGameNo
// high-water mark. Mints are exact because LastGameNo never moves backwards.
func nextGameNo(lastGameNo int) int {
	return lastGameNo + 1
}

func mintGameNos(generated []games.Game, next int) ([]games.Game, error) {
	out := make([]games.Game, 0, len(generated))
	for _, g := range generated {
		if next > games.MaxGameNo {
			return nil, games.NewInvalidScheduleError(fmt.Sprintf("no game numbers remain (max %d)", games.MaxGameNo), nil)
		}
		g.GameNo = next
		next++
		out = append(out, g)
	}
	return out, nil
}

// rejectLiveQualifyingGames is the regeneration preflight: a replace must not
// supersede the active revision while a game is being played. A nil round
// scans every QUALIFYING game (round robin); a round limits the scan to that
// Swiss round. It runs before BeginQualifyingWrite and before any staging.
func rejectLiveQualifyingGames(existing []games.Game, round *int) error {
	for _, g := range existing {
		if g.Phase != games.GamePhaseQualifying {
			continue
		}
		if round != nil && g.Round != *round {
			continue
		}
		if g.Status == games.GameStatusInProgress {
			return &conflictError{msg: fmt.Sprintf(
				"Game %d is still live; finish or retract it before regenerating", g.GameNo)}
		}
	}
	return nil
}

// qualifyingGames returns the active QUALIFYING rows a new revision must
// carry forward. PLAYOFF rows live outside the revision and are never part of
// a qualifying target.
func qualifyingGames(existing []games.Game) []games.Game {
	out := make([]games.Game, 0, len(existing))
	for _, g := range existing {
		if g.Phase == games.GamePhaseQualifying {
			out = append(out, g)
		}
	}
	return out
}

func qualifyingGamesWithoutRound(existing []games.Game, round int) []games.Game {
	out := make([]games.Game, 0, len(existing))
	for _, g := range existing {
		if g.Phase == games.GamePhaseQualifying && g.Round != round {
			out = append(out, g)
		}
	}
	return out
}

// preserveRecordedResults splits a generated schedule around recorded results.
// A generated game whose (round, seq) slot holds a result with the same
// pairing is dropped from the generated set and returned in preserved (the
// result already settles that game). A different pairing at the same slot
// means the regenerated schedule disagrees with what was actually played, so
// the request is refused before any staging. Every recorded result in scope is
// preserved exactly once: results at slots the generator did not produce are
// carried forward too. A non-nil round limits the scope to one Swiss round,
// because other rounds are already carried by the target's prior games.
func preserveRecordedResults(generated, existing []games.Game, round *int) (remaining, preserved []games.Game, err error) {
	type slot struct{ round, seq int }
	results := map[slot]games.Game{}
	for _, g := range existing {
		if g.Phase != games.GamePhaseQualifying || !isResultStatus(g.Status) {
			continue
		}
		if round != nil && g.Round != *round {
			continue
		}
		key := slot{g.Round, g.Seq}
		if _, exists := results[key]; exists {
			return nil, nil, &conflictError{msg: fmt.Sprintf(
				"Two recorded results occupy round %d position %d; resolve the duplicate before regenerating",
				g.Round, g.Seq,
			)}
		}
		results[key] = g
	}
	if len(results) == 0 {
		return generated, nil, nil
	}

	matched := make(map[slot]bool, len(results))
	out := make([]games.Game, 0, len(generated))
	for _, g := range generated {
		key := slot{g.Round, g.Seq}
		existingResult, ok := results[key]
		if !ok {
			out = append(out, g)
			continue
		}
		if samePairing(g, existingResult) {
			preserved = append(preserved, existingResult)
			matched[key] = true
			continue
		}
		return nil, nil, &conflictError{msg: fmt.Sprintf(
			"A recorded result occupies round %d position %d with a different pairing; retract that result via the result endpoint before regenerating",
			g.Round, g.Seq,
		)}
	}

	unmatched := make([]games.Game, 0, len(results))
	for key, result := range results {
		if !matched[key] {
			unmatched = append(unmatched, result)
		}
	}
	sort.SliceStable(unmatched, func(i, j int) bool {
		if unmatched[i].Round != unmatched[j].Round {
			return unmatched[i].Round < unmatched[j].Round
		}
		if unmatched[i].Seq != unmatched[j].Seq {
			return unmatched[i].Seq < unmatched[j].Seq
		}
		return unmatched[i].GameNo < unmatched[j].GameNo
	})
	// A preserved result outside the generated slots must not reintroduce a
	// pairing the remaining generated rows already schedule. There is no safe
	// way to keep both without rewriting the round-robin algorithm.
	for _, result := range unmatched {
		for _, g := range out {
			if samePairing(g, result) {
				return nil, nil, &conflictError{msg: fmt.Sprintf(
					"A recorded result at round %d position %d pairs the same teams as a generated game; retract that result before regenerating",
					result.Round, result.Seq,
				)}
			}
		}
	}
	preserved = append(preserved, unmatched...)
	sort.SliceStable(preserved, func(i, j int) bool {
		if preserved[i].Round != preserved[j].Round {
			return preserved[i].Round < preserved[j].Round
		}
		if preserved[i].Seq != preserved[j].Seq {
			return preserved[i].Seq < preserved[j].Seq
		}
		return preserved[i].GameNo < preserved[j].GameNo
	})
	return out, preserved, nil
}

func samePairing(a, b games.Game) bool {
	if !a.SideA.Real() || !a.SideB.Real() || !b.SideA.Real() || !b.SideB.Real() {
		return false
	}
	return unorderedPairKey(*a.SideA.TeamID, *a.SideB.TeamID) == unorderedPairKey(*b.SideA.TeamID, *b.SideB.TeamID)
}

func unorderedPairKey(a, b uuid.UUID) string {
	if a.String() < b.String() {
		return a.String() + "|" + b.String()
	}
	return b.String() + "|" + a.String()
}

func isResultStatus(status games.GameStatus) bool {
	switch status {
	case games.GameStatusCompleted, games.GameStatusForfeit, games.GameStatusDoubleForfeit:
		return true
	default:
		return false
	}
}

func maxRound(existing []games.Game) int {
	max := 0
	for _, g := range existing {
		if g.Round > max {
			max = g.Round
		}
	}
	return max
}

func (a *API) PostEventsV1EventIdGames(ctx context.Context, request PostEventsV1EventIdGamesRequestObject) (PostEventsV1EventIdGamesResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "PostEventsV1EventIdGames")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	event, found, err := a.loadEvent(ctx, request.EventId)
	if err != nil {
		return a.createGameErrorResponse(span, logger, err), nil
	}
	if !found {
		return PostEventsV1EventIdGames404JSONResponse{
			Code:    NotFound,
			Message: "Event not found",
		}, nil
	}
	if event.Phase.NormalizeDefault() == events.EventPhaseFinalized {
		return PostEventsV1EventIdGames409JSONResponse{
			Code:    Conflict,
			Message: "Event is FINALIZED; schedule locked",
		}, nil
	}
	switch event.Phase.NormalizeDefault() {
	case events.EventPhaseQualifying:
	case events.EventPhasePlayoffs:
		return PostEventsV1EventIdGames409JSONResponse{
			Code:    Conflict,
			Message: playoffLockedText,
		}, nil
	default:
		return PostEventsV1EventIdGames409JSONResponse{
			Code:    Conflict,
			Message: "Event must be QUALIFYING to add games",
		}, nil
	}

	existing, err := a.db.ListGamesForEvent(ctx, request.EventId)
	if err != nil {
		return a.createGameErrorResponse(span, logger, err), nil
	}

	game := games.Game{
		ID:          uuid.New(),
		EventID:     event.ID,
		GameNo:      nextGameNo(event.LastGameNo),
		Phase:       games.GamePhaseQualifying,
		Round:       request.Body.Round,
		Seq:         request.Body.Seq,
		Status:      games.GameStatusScheduled,
		SideA:       sideFromInput(request.Body.SideA),
		SideB:       sideFromInput(request.Body.SideB),
		Notes:       request.Body.Notes,
		MatchFormat: matchFormatFromApi(request.Body.MatchFormat),
		StartTime:   request.Body.StartTime,
		Version:     1,
		Revision:    event.ActiveQualifyingRevision,
	}
	if err := game.Validate(); err != nil {
		return a.createGameErrorResponse(span, logger, err), nil
	}
	if err := a.requireConfirmedSides(ctx, event.ID, game.SideA, game.SideB); err != nil {
		return a.createGameErrorResponse(span, logger, err), nil
	}
	// The slot check is a fast refusal; the transaction below is the
	// authority. CreateScheduledGame folds the schedule guard (event Version
	// CAS + QUALIFYING phase + LastGameNo mint) and the conditional put into
	// one transaction, so a writer that read the same version cannot also
	// mint this gameNo.
	if positionTaken(existing, game.Phase, game.Round, game.Seq) {
		return PostEventsV1EventIdGames409JSONResponse{
			Code:    Conflict,
			Message: "A game already occupies that round and position",
		}, nil
	}

	if err := a.db.CreateScheduledGame(ctx, event.ID, event.Version, game); err != nil {
		return a.createGameErrorResponse(span, logger, err), nil
	}

	respGame, err := gameToApiGame(game, a.teamNames(ctx, teamIDsInGames([]games.Game{game})))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to convert game", "error", err)

		return PostEventsV1EventIdGames500JSONResponse{
			Code:    InternalError,
			Message: "Failed to create game",
		}, nil
	}

	return PostEventsV1EventIdGames200JSONResponse{Game: respGame}, nil
}

func (a *API) createGameErrorResponse(span trace.Span, logger *slog.Logger, err error) PostEventsV1EventIdGamesResponseObject {
	status, message := gameErrorResponseDetails(span, logger, err, "Failed to create game", "Failed to create game")
	switch status {
	case http.StatusBadRequest:
		return PostEventsV1EventIdGames400JSONResponse{Code: InvalidBody, Message: message}
	case http.StatusNotFound:
		return PostEventsV1EventIdGames404JSONResponse{Code: NotFound, Message: message}
	case http.StatusConflict:
		return PostEventsV1EventIdGames409JSONResponse{Code: Conflict, Message: message}
	default:
		return PostEventsV1EventIdGames500JSONResponse{Code: InternalError, Message: message}
	}
}

func (a *API) PutEventsV1EventIdGamesGameNo(ctx context.Context, request PutEventsV1EventIdGamesGameNoRequestObject) (PutEventsV1EventIdGamesGameNoResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "PutEventsV1EventIdGamesGameNo")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	event, found, err := a.loadEvent(ctx, request.EventId)
	if err != nil {
		return a.scheduleEditErrorResponse(span, logger, err), nil
	}
	if !found {
		return PutEventsV1EventIdGamesGameNo404JSONResponse{
			Code:    NotFound,
			Message: "Event not found",
		}, nil
	}
	if event.Phase.NormalizeDefault() == events.EventPhaseFinalized {
		return PutEventsV1EventIdGamesGameNo409JSONResponse{
			Code:    Conflict,
			Message: "Event is FINALIZED; schedule locked",
		}, nil
	}

	stored, err := a.db.GetGameByNumber(ctx, request.EventId, request.GameNo)
	if err != nil {
		return a.scheduleEditErrorResponse(span, logger, err), nil
	}
	if stored.Phase == games.GamePhaseQualifying {
		switch event.Phase.NormalizeDefault() {
		case events.EventPhaseQualifying:
		case events.EventPhasePlayoffs:
			return PutEventsV1EventIdGamesGameNo409JSONResponse{
				Code:    Conflict,
				Message: playoffLockedText,
			}, nil
		default:
			return PutEventsV1EventIdGamesGameNo409JSONResponse{
				Code:    Conflict,
				Message: "Event must be QUALIFYING to edit qualifying games",
			}, nil
		}
	}
	if stored.Phase == games.GamePhasePlayoff && event.Phase.NormalizeDefault() != events.EventPhasePlayoffs {
		return PutEventsV1EventIdGamesGameNo409JSONResponse{
			Code:    Conflict,
			Message: "Event must be PLAYOFFS to edit bracket games",
		}, nil
	}
	// Bracket position is graph identity, not schedule metadata: moving a
	// playoff row would break feeder links. Start time, notes, and match
	// format remain editable; playoff sides are server-owned.
	if stored.Phase == games.GamePhasePlayoff &&
		(request.Body.Round != stored.Round || request.Body.Seq != stored.Seq) {
		return PutEventsV1EventIdGamesGameNo409JSONResponse{
			Code:    Conflict,
			Message: "Playoff round and position are fixed by the bracket",
		}, nil
	}
	if stored.Status != games.GameStatusScheduled {
		return PutEventsV1EventIdGamesGameNo409JSONResponse{
			Code:    Conflict,
			Message: "Only SCHEDULED games can be edited",
		}, nil
	}
	if stored.Phase == games.GamePhasePlayoff &&
		(!sideInputMatches(stored.SideA, request.Body.SideA) || !sideInputMatches(stored.SideB, request.Body.SideB)) {
		return PutEventsV1EventIdGamesGameNo409JSONResponse{
			Code:    Conflict,
			Message: "Playoff sides are server-owned; only schedule metadata can be edited",
		}, nil
	}
	if request.Body.Version != stored.Version {
		return PutEventsV1EventIdGamesGameNo409JSONResponse{
			Code:    Conflict,
			Message: "Version conflict; refetch and retry",
		}, nil
	}

	updated, err := applyGameSchedule(stored, *request.Body)
	if err != nil {
		span.RecordError(err)
		logger.Error("Invalid schedule edit", slog.String("error", err.Error()))

		return PutEventsV1EventIdGamesGameNo400JSONResponse{
			Code:    InvalidBody,
			Message: domainErrorMessage(err),
		}, nil
	}
	if stored.Phase == games.GamePhaseQualifying {
		if err := a.requireConfirmedSides(ctx, event.ID, updated.SideA, updated.SideB); err != nil {
			return a.scheduleEditErrorResponse(span, logger, err), nil
		}
	}

	// The edit folds the schedule guard and the row rewrite (including a key
	// move) into one transaction, so an edit cannot land on a version another
	// writer already replaced.
	if err := a.db.UpdateGameScheduleChecked(ctx, event.ID, event.Version, stored, updated); err != nil {
		return a.scheduleEditErrorResponse(span, logger, err), nil
	}

	respGame, err := gameToApiGame(updated, a.teamNames(ctx, teamIDsInGames([]games.Game{updated})))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to convert game", "error", err)

		return PutEventsV1EventIdGamesGameNo500JSONResponse{
			Code:    InternalError,
			Message: "Failed to edit game",
		}, nil
	}

	return PutEventsV1EventIdGamesGameNo200JSONResponse{Game: respGame}, nil
}

func (a *API) scheduleEditErrorResponse(span trace.Span, logger *slog.Logger, err error) PutEventsV1EventIdGamesGameNoResponseObject {
	var gameErr *games.Error
	if errors.As(err, &gameErr) && gameErr.Reason == games.REASON_SLOT_OCCUPIED {
		return PutEventsV1EventIdGamesGameNo409JSONResponse{
			Code:    Conflict,
			Message: "slot occupied; pick another round/seq",
		}
	}

	status, message := gameErrorResponseDetails(span, logger, err, "Failed to edit game", "Failed to edit game")
	switch status {
	case http.StatusBadRequest:
		return PutEventsV1EventIdGamesGameNo400JSONResponse{Code: InvalidBody, Message: message}
	case http.StatusNotFound:
		return PutEventsV1EventIdGamesGameNo404JSONResponse{Code: NotFound, Message: message}
	case http.StatusConflict:
		return PutEventsV1EventIdGamesGameNo409JSONResponse{Code: Conflict, Message: message}
	default:
		return PutEventsV1EventIdGamesGameNo500JSONResponse{Code: InternalError, Message: message}
	}
}

func (a *API) DeleteEventsV1EventIdGamesGameNo(ctx context.Context, request DeleteEventsV1EventIdGamesGameNoRequestObject) (DeleteEventsV1EventIdGamesGameNoResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "DeleteEventsV1EventIdGamesGameNo")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	event, found, err := a.loadEvent(ctx, request.EventId)
	if err != nil {
		return a.deleteGameErrorResponse(span, logger, err), nil
	}
	if !found {
		return DeleteEventsV1EventIdGamesGameNo404JSONResponse{
			Code:    NotFound,
			Message: "Event not found",
		}, nil
	}
	if event.Phase.NormalizeDefault() == events.EventPhaseFinalized {
		return DeleteEventsV1EventIdGamesGameNo409JSONResponse{
			Code:    Conflict,
			Message: "Event is FINALIZED; schedule locked",
		}, nil
	}

	stored, err := a.db.GetGameByNumber(ctx, request.EventId, request.GameNo)
	if err != nil {
		return a.deleteGameErrorResponse(span, logger, err), nil
	}
	// A playoff row is part of the bracket graph: deleting one would leave its
	// feeders pointing at a missing game and its consumer permanently TBD.
	if stored.Phase == games.GamePhasePlayoff {
		return DeleteEventsV1EventIdGamesGameNo409JSONResponse{
			Code:    Conflict,
			Message: "Playoff games are part of the bracket; regenerate to replace them",
		}, nil
	}
	if stored.Phase == games.GamePhaseQualifying {
		switch event.Phase.NormalizeDefault() {
		case events.EventPhaseQualifying:
		case events.EventPhasePlayoffs:
			return DeleteEventsV1EventIdGamesGameNo409JSONResponse{
				Code:    Conflict,
				Message: playoffLockedText,
			}, nil
		default:
			return DeleteEventsV1EventIdGamesGameNo409JSONResponse{
				Code:    Conflict,
				Message: "Event must be QUALIFYING to delete qualifying games",
			}, nil
		}
	}
	if !stored.Status.Deletable() {
		return DeleteEventsV1EventIdGamesGameNo409JSONResponse{
			Code:    Conflict,
			Message: "Only unplayed games (SCHEDULED, BYE, CANCELLED) can be deleted",
		}, nil
	}

	if err := a.db.DeleteScheduledGame(ctx, event.ID, event.Version, stored); err != nil {
		return a.deleteGameErrorResponse(span, logger, err), nil
	}

	return DeleteEventsV1EventIdGamesGameNo204Response{}, nil
}

func (a *API) deleteGameErrorResponse(span trace.Span, logger *slog.Logger, err error) DeleteEventsV1EventIdGamesGameNoResponseObject {
	status, message := gameErrorResponseDetails(span, logger, err, "Failed to delete game", "Failed to delete game")
	switch status {
	case http.StatusBadRequest:
		return DeleteEventsV1EventIdGamesGameNo400JSONResponse{Code: InvalidBody, Message: message}
	case http.StatusNotFound:
		return DeleteEventsV1EventIdGamesGameNo404JSONResponse{Code: NotFound, Message: message}
	case http.StatusConflict:
		return DeleteEventsV1EventIdGamesGameNo409JSONResponse{Code: Conflict, Message: message}
	default:
		return DeleteEventsV1EventIdGamesGameNo500JSONResponse{Code: InternalError, Message: message}
	}
}

func (a *API) PutEventsV1EventIdGamesGameNoFormat(ctx context.Context, request PutEventsV1EventIdGamesGameNoFormatRequestObject) (PutEventsV1EventIdGamesGameNoFormatResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "PutEventsV1EventIdGamesGameNoFormat")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	event, found, err := a.loadEvent(ctx, request.EventId)
	if err != nil {
		return a.gameFormatErrorResponse(span, logger, err), nil
	}
	if !found {
		return PutEventsV1EventIdGamesGameNoFormat404JSONResponse{
			Code:    NotFound,
			Message: "Event not found",
		}, nil
	}
	if event.Phase.NormalizeDefault() == events.EventPhaseFinalized {
		return PutEventsV1EventIdGamesGameNoFormat409JSONResponse{
			Code:    Conflict,
			Message: "Event is FINALIZED; match format locked",
		}, nil
	}

	stored, err := a.db.GetGameByNumber(ctx, request.EventId, request.GameNo)
	if err != nil {
		return a.gameFormatErrorResponse(span, logger, err), nil
	}
	if request.Body == nil {
		return PutEventsV1EventIdGamesGameNoFormat400JSONResponse{
			Code:    InvalidBody,
			Message: "A match format body is required",
		}, nil
	}
	if request.Body.Version != stored.Version {
		return PutEventsV1EventIdGamesGameNoFormat409JSONResponse{
			Code:    Conflict,
			Message: "Version conflict; refetch and retry",
		}, nil
	}
	if stored.Phase == games.GamePhaseQualifying {
		switch event.Phase.NormalizeDefault() {
		case events.EventPhaseQualifying:
		case events.EventPhasePlayoffs:
			return PutEventsV1EventIdGamesGameNoFormat409JSONResponse{
				Code:    Conflict,
				Message: playoffLockedText,
			}, nil
		default:
			return PutEventsV1EventIdGamesGameNoFormat409JSONResponse{
				Code:    Conflict,
				Message: "Event must be QUALIFYING to edit qualifying games",
			}, nil
		}
	}
	if stored.Phase == games.GamePhasePlayoff && event.Phase.NormalizeDefault() != events.EventPhasePlayoffs {
		return PutEventsV1EventIdGamesGameNoFormat409JSONResponse{
			Code:    Conflict,
			Message: "Event must be PLAYOFFS to edit bracket games",
		}, nil
	}

	updated := stored
	updated.MatchFormat = matchFormatFromApi(request.Body.MatchFormat)
	updated.Version = stored.Version + 1
	if err := updated.Validate(); err != nil {
		return PutEventsV1EventIdGamesGameNoFormat400JSONResponse{
			Code:    InvalidBody,
			Message: domainErrorMessage(err),
		}, nil
	}

	if err := a.db.UpdateGameFormatChecked(ctx, request.EventId, event.Version, updated); err != nil {
		return a.gameFormatErrorResponse(span, logger, err), nil
	}

	respGame, err := gameToApiGame(updated, a.teamNames(ctx, teamIDsInGames([]games.Game{updated})))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to convert game", "error", err)

		return PutEventsV1EventIdGamesGameNoFormat500JSONResponse{
			Code:    InternalError,
			Message: "Failed to update match format",
		}, nil
	}

	return PutEventsV1EventIdGamesGameNoFormat200JSONResponse{Game: respGame}, nil
}

func (a *API) gameFormatErrorResponse(span trace.Span, logger *slog.Logger, err error) PutEventsV1EventIdGamesGameNoFormatResponseObject {
	status, message := gameErrorResponseDetails(span, logger, err, "Failed to update match format", "Failed to update match format")
	switch status {
	case http.StatusBadRequest:
		return PutEventsV1EventIdGamesGameNoFormat400JSONResponse{Code: InvalidBody, Message: message}
	case http.StatusNotFound:
		return PutEventsV1EventIdGamesGameNoFormat404JSONResponse{Code: NotFound, Message: message}
	case http.StatusConflict:
		return PutEventsV1EventIdGamesGameNoFormat409JSONResponse{Code: Conflict, Message: message}
	default:
		return PutEventsV1EventIdGamesGameNoFormat500JSONResponse{Code: InternalError, Message: message}
	}
}

func (a *API) PutEventsV1EventIdGamesGameNoResult(ctx context.Context, request PutEventsV1EventIdGamesGameNoResultRequestObject) (PutEventsV1EventIdGamesGameNoResultResponseObject, error) {
	ctx, span := a.tracer.Start(ctx, "PutEventsV1EventIdGamesGameNoResult")
	defer span.End()

	logger := a.getLoggerOrBaseLogger(ctx)

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	event, found, err := a.loadEvent(ctx, request.EventId)
	if err != nil {
		return a.resultErrorResponse(span, logger, err), nil
	}
	if !found {
		return PutEventsV1EventIdGamesGameNoResult404JSONResponse{
			Code:    NotFound,
			Message: "Event not found",
		}, nil
	}
	if event.Phase.NormalizeDefault() == events.EventPhaseFinalized {
		return PutEventsV1EventIdGamesGameNoResult409JSONResponse{
			Code:    Conflict,
			Message: "Event is FINALIZED; results locked",
		}, nil
	}

	stored, err := a.db.GetGameByNumber(ctx, request.EventId, request.GameNo)
	if err != nil {
		return a.resultErrorResponse(span, logger, err), nil
	}
	if request.Body.Version != stored.Version {
		return PutEventsV1EventIdGamesGameNoResult409JSONResponse{
			Code:    Conflict,
			Message: "Version conflict; refetch and retry",
		}, nil
	}
	if stored.Phase == games.GamePhaseQualifying {
		switch event.Phase.NormalizeDefault() {
		case events.EventPhaseQualifying:
		case events.EventPhasePlayoffs:
			return PutEventsV1EventIdGamesGameNoResult409JSONResponse{
				Code:    Conflict,
				Message: playoffLockedText,
			}, nil
		default:
			return PutEventsV1EventIdGamesGameNoResult409JSONResponse{
				Code:    Conflict,
				Message: "Event must be QUALIFYING to record qualifying results",
			}, nil
		}
	}
	if stored.Phase == games.GamePhasePlayoff && event.Phase.NormalizeDefault() != events.EventPhasePlayoffs {
		return PutEventsV1EventIdGamesGameNoResult409JSONResponse{
			Code:    Conflict,
			Message: "Event must be PLAYOFFS to record playoff results",
		}, nil
	}

	updated, err := applyGameResult(stored, *request.Body)
	if err != nil {
		span.RecordError(err)
		logger.Error("Invalid game result", slog.String("error", err.Error()))

		return PutEventsV1EventIdGamesGameNoResult400JSONResponse{
			Code:    InvalidBody,
			Message: domainErrorMessage(err),
		}, nil
	}

	if updated.Phase == games.GamePhasePlayoff {
		advances, champion, err := a.playoffResultPlan(ctx, stored, updated)
		if err != nil {
			return a.resultErrorResponse(span, logger, err), nil
		}
		if err := a.db.UpdateGameResultAdvancing(ctx, request.EventId, updated, advances, champion); err != nil {
			return a.resultErrorResponse(span, logger, err), nil
		}
	} else if err := a.db.UpdateGameChecked(ctx, request.EventId, updated); err != nil {
		return a.resultErrorResponse(span, logger, err), nil
	}

	respGame, err := gameToApiGame(updated, a.teamNames(ctx, teamIDsInGames([]games.Game{updated})))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error("Failed to convert game", "error", err)

		return PutEventsV1EventIdGamesGameNoResult500JSONResponse{
			Code:    InternalError,
			Message: "Failed to record result",
		}, nil
	}

	return PutEventsV1EventIdGamesGameNoResult200JSONResponse{Game: respGame}, nil
}

func (a *API) resultErrorResponse(span trace.Span, logger *slog.Logger, err error) PutEventsV1EventIdGamesGameNoResultResponseObject {
	status, message := gameErrorResponseDetails(span, logger, err, "Failed to record result", "Failed to record result")
	switch status {
	case http.StatusBadRequest:
		return PutEventsV1EventIdGamesGameNoResult400JSONResponse{Code: InvalidBody, Message: message}
	case http.StatusNotFound:
		return PutEventsV1EventIdGamesGameNoResult404JSONResponse{Code: NotFound, Message: message}
	case http.StatusConflict:
		return PutEventsV1EventIdGamesGameNoResult409JSONResponse{Code: Conflict, Message: message}
	default:
		return PutEventsV1EventIdGamesGameNoResult500JSONResponse{Code: InternalError, Message: message}
	}
}

const (
	gameSlotOccupiedMessage       = "Game slot is occupied; refetch and retry"
	generationSlotOccupiedMessage = "A game slot is held by a recorded result or a concurrent game; retry the replace"
)

// gameErrorStatus maps an error to an HTTP status and a client-safe message.
func gameErrorStatus(err error) (int, string) {
	return gameErrorStatusWithSlotMessage(err, gameSlotOccupiedMessage)
}

func gameErrorStatusWithSlotMessage(err error, slotOccupiedMessage string) (int, string) {
	var conflict *conflictError
	if errors.As(err, &conflict) {
		if conflict.badRequest {
			return http.StatusBadRequest, conflict.msg
		}
		return http.StatusConflict, conflict.msg
	}

	var gameErr *games.Error
	if errors.As(err, &gameErr) {
		switch gameErr.Reason {
		case games.REASON_GAME_DOES_NOT_EXIST:
			return http.StatusNotFound, "Event or game not found"
		case games.REASON_EVENT_FINALIZED:
			return http.StatusConflict, "Event is FINALIZED; schedule locked"
		case games.REASON_QUALIFYING_LOCKED:
			return http.StatusConflict, playoffLockedText
		case games.REASON_PLAYOFF_FIELD_UNAVAILABLE:
			return http.StatusConflict, gameErr.Message
		case games.REASON_RESULT_LOCKED:
			return http.StatusConflict, gameErr.Message
		case games.REASON_VERSION_CONFLICT:
			return http.StatusConflict, "Concurrent schedule change; refetch and retry"
		case games.REASON_NO_VALID_PAIRING:
			return http.StatusConflict, "No valid pairing without rematch"
		case games.REASON_PAIRING_BUDGET_EXCEEDED:
			return http.StatusConflict, "Pairing is too complex to resolve safely; correct scores or regenerate"
		case games.REASON_SLOT_OCCUPIED:
			return http.StatusConflict, slotOccupiedMessage
		case games.REASON_INVALID_TIEBREAKER, games.REASON_TIMEOUT, games.REASON_FAILED_TO_WRITE,
			games.REASON_FAILED_TO_FETCH, games.REASON_FAILED_TO_TRANSLATE_TO_DB_MODEL:
			return http.StatusInternalServerError, "Internal error"
		case games.REASON_INVALID_GAME_PHASE, games.REASON_INVALID_GAME_STATUS,
			games.REASON_INVALID_GAME_RESULT, games.REASON_INVALID_SCHEDULE:
			return http.StatusBadRequest, gameErr.Message
		case games.REASON_GAME_ALREADY_EXISTS:
			return http.StatusConflict, gameErr.Message
		default:
			return http.StatusInternalServerError, "Internal error"
		}
	}

	return http.StatusInternalServerError, "Internal error"
}

// gameErrorResponseDetails resolves an error for a handler response and logs
// internal failures under the endpoint's log message.
func gameErrorResponseDetails(span trace.Span, logger *slog.Logger, err error, logMessage, internalMessage string) (int, string) {
	status, message := gameErrorStatus(err)
	if status == http.StatusInternalServerError {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		logger.Error(logMessage, "error", err)
		return status, internalMessage
	}
	return status, message
}

// domainErrorMessage unwraps the human-readable part of a domain error so a
// 400 explains which rule failed instead of hiding it behind a generic text.
func domainErrorMessage(err error) string {
	var gameErr *games.Error
	if errors.As(err, &gameErr) {
		return gameErr.Message
	}
	return err.Error()
}

func applyGameResult(stored games.Game, body GameResultRequest) (games.Game, error) {
	// The result endpoint always replaces the full result shape: an omitted
	// score or forfeit side clears it, so SCHEDULED retracts a mis-entered
	// result and there is no partial-result ambiguity.
	status, err := apiGameStatusToGameStatus(body.Status)
	if err != nil {
		return games.Game{}, err
	}

	updated := stored
	updated.Status = status
	updated.ScoreA = body.ScoreA
	updated.ScoreB = body.ScoreB
	updated.ForfeitSide = nil
	if body.ForfeitSide != nil {
		slot := games.GameSlot(string(*body.ForfeitSide))
		updated.ForfeitSide = &slot
	}
	updated.Version = stored.Version + 1

	if err := updated.Validate(); err != nil {
		return games.Game{}, err
	}
	return updated, nil
}

func applyGameSchedule(stored games.Game, body GameScheduleRequest) (games.Game, error) {
	// Rebuild from the stored row so identity, phase, status, and every
	// result/playoff link survive untouched.
	updated := stored
	updated.Round = body.Round
	updated.Seq = body.Seq
	if stored.Phase == games.GamePhaseQualifying {
		updated.SideA = applySideInput(stored.SideA, body.SideA)
		updated.SideB = applySideInput(stored.SideB, body.SideB)
	}
	updated.StartTime = body.StartTime
	updated.Notes = body.Notes
	updated.MatchFormat = matchFormatFromApi(body.MatchFormat)
	updated.Version = stored.Version + 1

	if err := updated.Validate(); err != nil {
		return games.Game{}, err
	}
	return updated, nil
}

func sideInputMatches(stored games.Side, in GameSideInput) bool {
	return sameTeamID(stored.TeamID, in.TeamId) && !(stored.IsBye && in.TeamId != nil)
}

func sideFromInput(in GameSideInput) games.Side {
	return games.Side{TeamID: in.TeamId}
}

// requireConfirmedSides enforces that a manually scheduled game only names
// teams that are CONFIRMED participants of the event. Structural validation
// runs first, so both sides are real teams here; an empty participation list
// means neither side qualifies.
func (a *API) requireConfirmedSides(ctx context.Context, eventID uuid.UUID, sides ...games.Side) error {
	participations, err := a.db.ListParticipationsForEvent(ctx, eventID)
	if err != nil {
		return err
	}

	confirmed := make(map[uuid.UUID]bool, len(participations))
	for _, p := range participations {
		if p.Status == teams.ParticipationStatusConfirmed {
			confirmed[p.TeamID] = true
		}
	}
	for _, side := range sides {
		if !side.Real() {
			continue
		}
		if !confirmed[*side.TeamID] {
			return &conflictError{
				msg:        fmt.Sprintf("Team %s is not a CONFIRMED participant in this event", side.TeamID),
				badRequest: true,
			}
		}
	}
	return nil
}

// applySideInput rebuilds a side from the request while preserving the
// feeder provenance when the admin left the team unchanged. Changing the team
// clears AdvancedFrom: the side is then an admin override, not an auto-fill,
// so a later result correction must not overwrite it.
func applySideInput(stored games.Side, in GameSideInput) games.Side {
	side := sideFromInput(in)
	if stored.AdvancedFrom != nil && sameTeamID(stored.TeamID, side.TeamID) {
		side.AdvancedFrom = stored.AdvancedFrom
	}
	return side
}

func sameTeamID(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
func positionTaken(existing []games.Game, phase games.GamePhase, round, seq int) bool {
	for _, g := range existing {
		if g.Phase == phase && g.Round == round && g.Seq == seq {
			return true
		}
	}
	return false
}

// tiebreakOrderForEvent returns the event's single comparator order and
// validates the stored enum. An absent or empty list means the D34 default
// (net-first), so old events behave exactly as before D34.
func tiebreakOrderForEvent(event events.Event) (games.TiebreakOrder, error) {
	if len(event.Tiebreakers) == 0 {
		return games.DefaultTiebreakOrder(), nil
	}
	if err := event.Tiebreakers.Validate(); err != nil {
		return nil, err
	}
	return event.Tiebreakers, nil
}

func (a *API) loadEvent(ctx context.Context, eventID uuid.UUID) (events.Event, bool, error) {
	event, err := a.db.GetEvent(ctx, eventID)
	if err != nil {
		var eventErr *events.Error
		if errors.As(err, &eventErr) && eventErr.Reason == events.REASON_EVENT_DOES_NOT_EXIST {
			return events.Event{}, false, nil
		}
		return events.Event{}, false, err
	}
	return event, true, nil
}

// loadEventConsistent is the official-read variant: it must observe a
// finalize commit before deciding whether to serve live or frozen data.
func (a *API) loadEventConsistent(ctx context.Context, eventID uuid.UUID) (events.Event, bool, error) {
	event, err := a.db.GetEventConsistent(ctx, eventID)
	if err != nil {
		var eventErr *events.Error
		if errors.As(err, &eventErr) && eventErr.Reason == events.REASON_EVENT_DOES_NOT_EXIST {
			return events.Event{}, false, nil
		}
		return events.Event{}, false, err
	}
	return event, true, nil
}

// teamNames joins display names for the given teams. A missing or
// unreadable name is cosmetic: the row is returned with a null name rather
// than failing the whole schedule or standings read.
func (a *API) teamNames(ctx context.Context, ids []uuid.UUID) map[string]string {
	logger := a.getLoggerOrBaseLogger(ctx)
	names := make(map[string]string, len(ids))
	for _, id := range ids {
		if _, ok := names[id.String()]; ok {
			continue
		}
		team, err := a.db.GetTeam(ctx, id)
		if err != nil {
			var teamErr *teams.Error
			if errors.As(err, &teamErr) && teamErr.Reason == teams.REASON_TEAM_DOES_NOT_EXIST {
				continue
			}
			logger.Warn("Failed to join team name", slog.String("team-id", id.String()), slog.String("error", err.Error()))
			continue
		}
		names[id.String()] = team.Name
	}
	return names
}

// strictTeamNames is the competitive read: every requested team must resolve
// to a name. Seed, placement, and standings derivation use it so a UUID can
// never stand in for a NAME tiebreak input.
func (a *API) strictTeamNames(ctx context.Context, ids []uuid.UUID) (map[string]string, error) {
	names := make(map[string]string, len(ids))
	for _, id := range ids {
		if _, ok := names[id.String()]; ok {
			continue
		}
		team, err := a.db.GetTeam(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("competitive team name for %s is unavailable: %w", id, err)
		}
		if team.Name == "" {
			return nil, fmt.Errorf("competitive team name for %s is empty", id)
		}
		names[id.String()] = team.Name
	}
	return names, nil
}

func teamIDsInGames(stored []games.Game) []uuid.UUID {
	var ids []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, g := range stored {
		for _, side := range []games.Side{g.SideA, g.SideB} {
			if side.Real() && !seen[*side.TeamID] {
				seen[*side.TeamID] = true
				ids = append(ids, *side.TeamID)
			}
		}
	}
	return ids
}

func gameToApiGame(g games.Game, names map[string]string) (Game, error) {
	phase, err := gamePhaseToApiPhase(g.Phase)
	if err != nil {
		return Game{}, err
	}
	status, err := gameStatusToApiStatus(g.Status)
	if err != nil {
		return Game{}, err
	}

	eventID := g.EventID
	gameNo := g.GameNo

	return Game{
		EventId:           &eventID,
		GameNo:            &gameNo,
		Phase:             phase,
		Round:             g.Round,
		Seq:               g.Seq,
		Status:            status,
		SideA:             sideToApiSide(g.SideA, names),
		SideB:             sideToApiSide(g.SideB, names),
		ScoreA:            g.ScoreA,
		ScoreB:            g.ScoreB,
		Version:           &g.Version,
		ForfeitSide:       forfeitSlotToApi(g.ForfeitSide),
		NextGameId:        g.NextGameID,
		NextGameSlot:      nextSlotToApi(g.NextGameSlot),
		LoserNextGameId:   g.LoserNextGameID,
		LoserNextGameSlot: loserNextSlotToApi(g.LoserNextGameSlot),
		PrevAId:           g.PrevAID,
		PrevBId:           g.PrevBID,
		PrevAOutcome:      feedOutcomeToApi(g.PrevAOutcome),
		PrevBOutcome:      feedOutcomeToApi(g.PrevBOutcome),
		Notes:             g.Notes,
		MatchFormat:       matchFormatToApi(g.MatchFormat),
		StartTime:         g.StartTime,
	}, nil
}

// matchFormatToApi drops an empty format so the response does not carry a
// meaningless object.
func matchFormatToApi(format *games.MatchFormat) *MatchFormat {
	if format == nil || format.Empty() {
		return nil
	}
	return &MatchFormat{
		TargetScore:      format.TargetScore,
		TimeLimitSeconds: format.TimeLimitSeconds,
		Notes:            format.Notes,
	}
}

// matchFormatFromApi normalizes blank notes away and returns nil for an empty
// object. Validation happens through Game.Validate (or an explicit early check
// on generation) so the error shape stays consistent with the rest of the API.
func matchFormatFromApi(format *MatchFormat) *games.MatchFormat {
	if format == nil {
		return nil
	}
	notes := format.Notes
	if notes != nil {
		trimmed := strings.TrimSpace(*notes)
		if trimmed == "" {
			notes = nil
		} else {
			notes = &trimmed
		}
	}
	if format.TargetScore == nil && format.TimeLimitSeconds == nil && notes == nil {
		return nil
	}
	return &games.MatchFormat{
		TargetScore:      format.TargetScore,
		TimeLimitSeconds: format.TimeLimitSeconds,
		Notes:            notes,
	}
}

func nextSlotToApi(slot *games.GameSlot) *GameNextGameSlot {
	if slot == nil {
		return nil
	}
	v := GameNextGameSlot(string(*slot))
	return &v
}

func loserNextSlotToApi(slot *games.GameSlot) *GameLoserNextGameSlot {
	if slot == nil {
		return nil
	}
	v := GameLoserNextGameSlot(string(*slot))
	return &v
}

func feedOutcomeToApi(outcome games.GameFeedOutcome) *GameFeedOutcome {
	if outcome == "" {
		return nil
	}
	v := GameFeedOutcome(string(outcome))
	return &v
}

func sideToApiSide(s games.Side, names map[string]string) GameSide {
	side := GameSide{IsBye: &s.IsBye}
	if s.TeamID != nil {
		teamID := *s.TeamID
		side.TeamId = &teamID
		if name, ok := names[s.TeamID.String()]; ok {
			side.TeamName = &name
		}
	}
	if s.Seed != nil {
		seed := *s.Seed
		side.Seed = &seed
	}
	if s.AdvancedFrom != nil {
		source := *s.AdvancedFrom
		side.AdvancedFromGameId = &source
	}
	return side
}

func forfeitSlotToApi(slot *games.GameSlot) *GameForfeitSide {
	if slot == nil {
		return nil
	}
	s := GameForfeitSide(string(*slot))
	return &s
}

func gamePhaseToApiPhase(p games.GamePhase) (GamePhase, error) {
	switch p {
	case games.GamePhaseQualifying:
		return GamePhaseQUALIFYING, nil
	case games.GamePhasePlayoff:
		return GamePhasePLAYOFF, nil
	default:
		return GamePhase(""), fmt.Errorf("unknown game phase: %q", string(p))
	}
}

func gameStatusToApiStatus(s games.GameStatus) (GameStatus, error) {
	switch s {
	case games.GameStatusScheduled:
		return GameStatusSCHEDULED, nil
	case games.GameStatusInProgress:
		return GameStatusINPROGRESS, nil
	case games.GameStatusCompleted:
		return GameStatusCOMPLETED, nil
	case games.GameStatusForfeit:
		return GameStatusFORFEIT, nil
	case games.GameStatusDoubleForfeit:
		return GameStatusDOUBLEFORFEIT, nil
	case games.GameStatusCancelled:
		return GameStatusCANCELLED, nil
	case games.GameStatusBye:
		return GameStatusBYE, nil
	default:
		return GameStatus(""), fmt.Errorf("unknown game status: %q", string(s))
	}
}

func apiGameStatusToGameStatus(s GameStatus) (games.GameStatus, error) {
	switch s {
	case GameStatusSCHEDULED:
		return games.GameStatusScheduled, nil
	case GameStatusINPROGRESS:
		return games.GameStatusInProgress, nil
	case GameStatusCOMPLETED:
		return games.GameStatusCompleted, nil
	case GameStatusFORFEIT:
		return games.GameStatusForfeit, nil
	case GameStatusDOUBLEFORFEIT:
		return games.GameStatusDoubleForfeit, nil
	case GameStatusCANCELLED:
		return games.GameStatusCancelled, nil
	case GameStatusBYE:
		return games.GameStatusBye, nil
	default:
		return games.GameStatus(""), fmt.Errorf("unknown game status: %q", string(s))
	}
}
