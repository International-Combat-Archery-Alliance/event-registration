package events

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Rhymond/go-money"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
)

var tracer = otel.Tracer("github.com/International-Combat-Archery-Alliance/event-registration/events")

type Event struct {
	ID                    uuid.UUID
	Version               int
	Name                  string
	EventLocation         Location
	TimeZone              *time.Location
	StartTime             time.Time
	EndTime               time.Time
	RegistrationCloseTime time.Time
	RegistrationOpenTime  *time.Time
	RegistrationOptions   []EventRegistrationOption
	AllowedTeamSizeRange  Range
	NumTeams              int
	NumRosteredPlayers    int
	NumTotalPlayers       int
	RulesDocLink          *string
	ImageName             *string
	Media                 []EventMediaItem
	MailingListGroupID    *string
	Phase                 EventPhase
	// ActiveQualifyingRevision names the revision of QUALIFYING rows that
	// ordinary reads see. Staged generations write other revisions that stay
	// invisible until a commit makes one active. Zero means no revision has
	// been committed yet.
	ActiveQualifyingRevision int
	// PendingQualifyingWrite is the in-flight generation record. Any accepted
	// active event-scoped mutation supersedes it. It is internal write state,
	// not part of the event body.
	PendingQualifyingWrite *games.PendingQualifyingWrite
	// LastGameNo is the per-event high-water mark for game numbers. It never
	// decreases, so a number is never recycled after a delete, and it makes
	// minting exact under the schedule-write guard.
	LastGameNo int
	// Tiebreakers is the per-event ordered comparator for standings and Swiss
	// pairing (D34). Empty means games.DefaultTiebreakOrder().
	Tiebreakers games.TiebreakOrder
	// ChampionTeamID is the server-set winner of the playoff final. It is
	// server state like Phase: a PATCH carries it forward and can never set
	// or clear it.
	ChampionTeamID *uuid.UUID
	// PlayoffFieldSize is the only field-size input for the playoff bracket.
	// It must be set before projection or generation.
	PlayoffFieldSize *int
	// CircuitID links the event to a circuit; nil means the event is not part
	// of a circuit.
	CircuitID *uuid.UUID
	// CircuitPointsOverride replaces the circuit's default points table for
	// this event when non-nil.
	CircuitPointsOverride *circuits.PointsPerPosition
}

type EventMediaType string

const (
	MediaTypeAssetFolder  EventMediaType = "asset_folder"
	MediaTypeAssetFile    EventMediaType = "asset_file"
	MediaTypeVideo        EventMediaType = "video"
	MediaTypeExternalLink EventMediaType = "external_link"
)

type EventMediaDisplayMode string

const (
	MediaDisplayModeAuto     EventMediaDisplayMode = "auto"
	MediaDisplayModeCarousel EventMediaDisplayMode = "carousel"
	MediaDisplayModeGallery  EventMediaDisplayMode = "gallery"
	MediaDisplayModeFileList EventMediaDisplayMode = "file_list"
	MediaDisplayModeEmbed    EventMediaDisplayMode = "embed"
	MediaDisplayModeLink     EventMediaDisplayMode = "link"
)

type EventMediaIcon string

const (
	MediaIconYouTube      EventMediaIcon = "youtube"
	MediaIconTwitch       EventMediaIcon = "twitch"
	MediaIconGoogleDrive  EventMediaIcon = "google_drive"
	MediaIconInstagram    EventMediaIcon = "instagram"
	MediaIconPDF          EventMediaIcon = "pdf"
	MediaIconPhotoGallery EventMediaIcon = "photo_gallery"
	MediaIconFile         EventMediaIcon = "file"
	MediaIconVideo        EventMediaIcon = "video"
	MediaIconExternalLink EventMediaIcon = "external_link"
)

type EventMediaItem struct {
	ID          uuid.UUID
	Type        EventMediaType
	Source      string
	Title       *string
	Description *string
	DisplayMode *EventMediaDisplayMode
	Icon        *EventMediaIcon
}

type EventRegistrationOption struct {
	RegType RegistrationType
	Price   *money.Money
}

type Range struct {
	Min int
	Max int
}

type GetEventsResponse struct {
	Data        []Event
	Cursor      *string
	HasNextPage bool
}

type Repository interface {
	GetEvent(ctx context.Context, id uuid.UUID) (Event, error)
	// GetEventConsistent is the strongly consistent event read used by
	// official standings and bracket reads: after a finalize commit, a lagging
	// event read must not select the live derivation branch.
	GetEventConsistent(ctx context.Context, id uuid.UUID) (Event, error)
	GetEvents(ctx context.Context, limit int32, cursor *string) (GetEventsResponse, error)
	CreateEvent(ctx context.Context, event Event) error
	UpdateEvent(ctx context.Context, event Event) error
	// ListGamesForEvent is read by the FINALIZED transition precondition:
	// finalize is refused while any game is still unresolved.
	ListGamesForEvent(ctx context.Context, eventID uuid.UUID) ([]games.Game, error)
	// ListGamesForEventConsistent is the strongly consistent variant used by
	// the finalize precondition so a result committed before the event read
	// cannot be missing.
	ListGamesForEventConsistent(ctx context.Context, eventID uuid.UUID) ([]games.Game, error)
	// ListParticipationsForEventConsistent is the strongly consistent roster
	// read used to freeze every participant in the final record.
	ListParticipationsForEventConsistent(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error)
	// GetTeam supplies the competitive team name for the final record. A
	// missing or unreadable name refuses finalization rather than freezing a
	// UUID in place of a name.
	GetTeam(ctx context.Context, id uuid.UUID) (teams.Team, error)

	// FinalizeEvent commits the FINALIZED transition as one transaction: the
	// event Version CAS, the expected phase, the completed event body, the
	// FinalStandings snapshot, and the circuit team event results derived from
	// that snapshot. A stale read or a concurrent result/generation/bracket
	// commit makes the whole transaction fail.
	FinalizeEvent(ctx context.Context, event Event, expectedVersion int, expectedPhase EventPhase, standings games.FinalStandings, results []circuits.TeamEventResult) error
	// GetFinalStandings returns the snapshot frozen at finalization. A false
	// result means no snapshot exists; callers must not recompute official
	// standings from mutable data in that case.
	GetFinalStandings(ctx context.Context, eventID uuid.UUID, consistency circuits.ReadConsistency) (games.FinalStandings, bool, error)

	// ReplaceBracket commits a bracket generation or regeneration as one
	// transaction: event version and phase CAS, the PLAYOFFS transition,
	// version increment, LastGameNo advance, the seed snapshot, and every
	// bracket row. It also clears any pending qualifying generation, so a
	// staged job cannot commit after the bracket won. No marker or abort path
	// exists.
	ReplaceBracket(ctx context.Context, eventID uuid.UUID, expectedVersion int, expectedPhase EventPhase, snapshot games.BracketSnapshot, lastGameNo int, bracket []games.Game) error
	// GetBracketSnapshot returns the snapshot frozen by the last bracket
	// commit. A false result means no bracket has been committed.
	GetBracketSnapshot(ctx context.Context, eventID uuid.UUID) (games.BracketSnapshot, bool, error)
	// ListEventsForCircuit returns the events that belong to a circuit, ordered
	// by start time. It queries a global secondary index, which is always
	// eventually consistent, so it takes no ReadConsistency.
	ListEventsForCircuit(ctx context.Context, circuitID uuid.UUID) ([]Event, error)
}

func UpdateEvent(ctx context.Context, repo Repository, circuitRepo circuits.Repository, id uuid.UUID, event Event) (Event, error) {
	ctx, span := tracer.Start(ctx, "UpdateEvent")
	defer span.End()

	span.SetAttributes(attribute.String("event_id", id.String()))

	existingEvent, err := repo.GetEvent(ctx, id)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return Event{}, err
	}

	existingPhase := existingEvent.Phase.NormalizeDefault()
	if !existingPhase.Valid() {
		err := NewInvalidEventPhaseError("invalid existing event phase", nil)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return Event{}, err
	}
	nextPhase := event.Phase
	if nextPhase == "" {
		// Phase is optional on PATCH: preserve the existing phase.
		nextPhase = existingPhase
	} else {
		if !nextPhase.Valid() {
			err := NewInvalidEventPhaseError("invalid event phase", nil)
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return Event{}, err
		}
		if !AllowedPatchTransition(existingPhase, nextPhase) {
			err := NewInvalidPhaseTransitionError("invalid event phase transition", nil)
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return Event{}, err
		}
	}

	// Once a bracket exists the qualifying order is frozen: tiebreakers and
	// field size feed the seed/placement ranking, so changing them after
	// generation would silently reinterpret the bracket.
	if existingPhase == EventPhasePlayoffs || existingPhase == EventPhaseFinalized {
		if !sameIntPointer(event.PlayoffFieldSize, existingEvent.PlayoffFieldSize) ||
			!slices.Equal(event.Tiebreakers, existingEvent.Tiebreakers) {
			err := NewFinalizePreconditionError("tiebreakers and playoff field size are locked once the event reaches PLAYOFFS", nil)
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return Event{}, err
		}
	}

	// Finalize is a precondition, not just a phase flip: an event may only
	// be locked once every game is settled. Re-patching an already FINALIZED
	// event keeps working without the check so body-only updates remain
	// available; it also never rewrites the frozen snapshot.
	var finalStandings *games.FinalStandings
	var results []circuits.TeamEventResult
	if nextPhase == EventPhaseFinalized && existingPhase != EventPhaseFinalized {
		storedGames, err := repo.ListGamesForEventConsistent(ctx, id)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return Event{}, err
		}
		if err := validateFinalizePrecondition(storedGames); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return Event{}, err
		}

		participations, err := repo.ListParticipationsForEventConsistent(ctx, id)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return Event{}, err
		}
		names, err := strictFinalNames(ctx, repo, participations)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return Event{}, err
		}

		var bracket *games.BracketSnapshot
		if existingPhase == EventPhasePlayoffs {
			snapshot, ok, err := repo.GetBracketSnapshot(ctx, id)
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
				return Event{}, err
			}
			if !ok {
				err := NewFinalizePreconditionError("Cannot finalize: the playoff bracket snapshot is missing", nil)
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
				return Event{}, err
			}
			bracket = &snapshot
		}

		derived, err := games.BuildFinalStandings(
			id,
			storedGames,
			games.StandingTeams(participations),
			names,
			event.Tiebreakers,
			bracket,
		)
		if err != nil {
			wrapped := NewFinalizePreconditionError(fmt.Sprintf("Cannot finalize: %s", err.Error()), err)
			span.RecordError(wrapped)
			span.SetStatus(codes.Error, wrapped.Error())
			return Event{}, wrapped
		}
		finalStandings = &derived

		// Finalize scores the circuit the event belonged to before this PATCH,
		// so moving an event between circuits cannot retroactively score the
		// newly assigned one.
		results, err = circuits.TeamEventResultsForEvent(ctx, circuitRepo, existingEvent.CircuitID, existingEvent.CircuitPointsOverride, id, *finalStandings)
		if err != nil {
			if errors.Is(err, circuits.ErrStandingsEventMismatch) {
				wrapped := NewFinalizePreconditionError(fmt.Sprintf("Cannot finalize: %s", err.Error()), err)
				span.RecordError(wrapped)
				span.SetStatus(codes.Error, wrapped.Error())
				return Event{}, wrapped
			}
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return Event{}, err
		}
	}

	updatedEvent := Event{
		ID:                    id,
		Version:               existingEvent.Version + 1,
		Name:                  event.Name,
		StartTime:             event.StartTime,
		EndTime:               event.EndTime,
		TimeZone:              event.TimeZone,
		EventLocation:         event.EventLocation,
		RegistrationCloseTime: event.RegistrationCloseTime,
		RegistrationOpenTime:  event.RegistrationOpenTime,
		RegistrationOptions:   event.RegistrationOptions,
		AllowedTeamSizeRange:  event.AllowedTeamSizeRange,
		NumTeams:              existingEvent.NumTeams,
		NumRosteredPlayers:    existingEvent.NumRosteredPlayers,
		NumTotalPlayers:       existingEvent.NumTotalPlayers,
		RulesDocLink:          event.RulesDocLink,
		ImageName:             event.ImageName,
		Media:                 event.Media,
		MailingListGroupID:    existingEvent.MailingListGroupID,
		Phase:                 nextPhase,
		// Revision and game-number state are schedule state, not event-body
		// fields: a PATCH must carry the active revision and high-water mark
		// forward or the next schedule write would restart minting from zero.
		// Pending is deliberately and structurally dropped: an accepted
		// event-scoped mutation supersedes any in-flight generation.
		ActiveQualifyingRevision: existingEvent.ActiveQualifyingRevision,
		PendingQualifyingWrite:   nil,
		LastGameNo:               existingEvent.LastGameNo,
		Tiebreakers:              event.Tiebreakers,
		ChampionTeamID:           existingEvent.ChampionTeamID,
		PlayoffFieldSize:         event.PlayoffFieldSize,
		CircuitID:                event.CircuitID,
		CircuitPointsOverride:    event.CircuitPointsOverride,
	}

	if finalStandings != nil {
		if err := ValidateFinalizeCommit(updatedEvent, existingEvent.Version, existingPhase, *finalStandings); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return Event{}, err
		}
		err = repo.FinalizeEvent(ctx, updatedEvent, existingEvent.Version, existingPhase, *finalStandings, results)
	} else {
		err = repo.UpdateEvent(ctx, updatedEvent)
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return Event{}, err
	}

	return updatedEvent, nil
}

// ValidateFinalizeCommit checks the shape of the atomic finalize transaction:
// the snapshot belongs to this event, the event is the next finalized version,
// and the phase being finalized is one that can produce an official record.
func ValidateFinalizeCommit(event Event, expectedVersion int, expectedPhase EventPhase, standings games.FinalStandings) error {
	if standings.EventID != event.ID {
		return NewFinalizePreconditionError("final standings event does not match the finalized event", nil)
	}
	if event.Version != expectedVersion+1 {
		return NewFinalizePreconditionError("finalized event version must be the next version", nil)
	}
	if event.Phase != EventPhaseFinalized {
		return NewFinalizePreconditionError("finalized event must carry the FINALIZED phase", nil)
	}
	if expectedPhase != EventPhaseQualifying && expectedPhase != EventPhasePlayoffs {
		return NewFinalizePreconditionError("only QUALIFYING or PLAYOFFS events can be finalized", nil)
	}
	return nil
}

// validateFinalizePrecondition refuses locking an event whose schedule is not
// settled. Zero games is refused too (RFC-0002 §9: do not mark an event
// FINALIZED before its games are entered); a backfill still creates such an
// event as FINALIZED through POST, which is deliberately not this path.
func validateFinalizePrecondition(storedGames []games.Game) error {
	if len(storedGames) == 0 {
		return NewFinalizePreconditionError("Cannot finalize an event with no games; generate or add a schedule first", nil)
	}

	var unresolved []string
	for _, g := range storedGames {
		if g.Phase == games.GamePhasePlayoff {
			// Bracket semantics: a CANCELLED playoff game can never produce a
			// placement, so it blocks finalize even though a qualifying
			// CANCELLED game is settled (games.PlayoffResolved, RFC-0003 §6).
			if !games.PlayoffResolved(g.Status) {
				unresolved = append(unresolved, fmt.Sprintf("game %d (%s)", g.GameNo, g.Status))
			}
			continue
		}
		if !g.Status.Resolved() {
			unresolved = append(unresolved, fmt.Sprintf("game %d (%s)", g.GameNo, g.Status))
		}
	}
	if len(unresolved) > 0 {
		return NewFinalizePreconditionError(fmt.Sprintf(
			"Cannot finalize: %d unresolved game(s): %s; record or cancel them first",
			len(unresolved), strings.Join(unresolved, ", "),
		), nil)
	}
	return nil
}

// strictFinalNames reads every participant's competitive name. The final
// record must never freeze a UUID stand-in for a NAME tiebreak input, so a
// missing or empty name refuses the finalize instead of degrading.
func strictFinalNames(ctx context.Context, repo Repository, participations []teams.Participation) (map[string]string, error) {
	names := make(map[string]string, len(participations))
	for _, participation := range participations {
		key := participation.TeamID.String()
		if _, ok := names[key]; ok {
			continue
		}
		team, err := repo.GetTeam(ctx, participation.TeamID)
		if err != nil {
			return nil, fmt.Errorf("competitive team name for %s is unavailable: %w", participation.TeamID, err)
		}
		if team.Name == "" {
			return nil, fmt.Errorf("competitive team name for %s is empty", participation.TeamID)
		}
		names[key] = team.Name
	}
	return names, nil
}

func sameIntPointer(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
