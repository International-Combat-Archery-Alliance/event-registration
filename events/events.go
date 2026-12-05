package events

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Rhymond/go-money"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/International-Combat-Archery-Alliance/event-registration/games"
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
	RegistrationOptions   []EventRegistrationOption
	AllowedTeamSizeRange  Range
	NumTeams              int
	NumRosteredPlayers    int
	NumTotalPlayers       int
	RulesDocLink          *string
	ImageName             *string
	Media                 []EventMediaItem
	MailingListGroupID    *string
	Status                EventStatus
	// ScheduleGeneration counts accepted schedule writes. A generate takes its
	// epoch only after the request validated and the schedule built, but the
	// grant itself counts: a later storage failure can leave it advanced. It
	// is an internal audit counter carried on the event item, not an API
	// field.
	ScheduleGeneration int
	// LastGameNo is the per-event high-water mark for game numbers. It never
	// decreases, so a number is never recycled after a delete, and it makes
	// minting exact under the schedule-write guard.
	LastGameNo int
	// Tiebreakers is the per-event ordered comparator for standings and Swiss
	// pairing (D34). Empty means games.DefaultTiebreakOrder().
	Tiebreakers games.TiebreakOrder
	// ChampionTeamID is the server-set winner of the playoff final. It is
	// server state like Status: a PATCH carries it forward and can never set
	// or clear it.
	ChampionTeamID *uuid.UUID
	// PlayoffGeneration is the playoff-bracket epoch marker. It is set when
	// the first playoff bracket is generated and never cleared, so it makes
	// the qualifying schedule permanently immutable once a bracket exists. It
	// is an internal counter carried on the event item, not an API field.
	PlayoffGeneration int
	// PlayoffFieldSize is the number of teams the admin intends to seed into
	// the single-elimination bracket. Nil means "not configured": the public
	// projection stays hidden and generation falls back to every qualified
	// team (up to the 16-team cap).
	PlayoffFieldSize *int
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
	GetEvents(ctx context.Context, limit int32, cursor *string) (GetEventsResponse, error)
	CreateEvent(ctx context.Context, event Event) error
	UpdateEvent(ctx context.Context, event Event) error
	// ListGamesForEvent is read by the FINALIZED transition precondition:
	// finalize is refused while any game is still unresolved.
	ListGamesForEvent(ctx context.Context, eventID uuid.UUID) ([]games.Game, error)
}

func UpdateEvent(ctx context.Context, repo Repository, id uuid.UUID, event Event) (Event, error) {
	ctx, span := tracer.Start(ctx, "UpdateEvent")
	defer span.End()

	span.SetAttributes(attribute.String("event_id", id.String()))

	existingEvent, err := repo.GetEvent(ctx, id)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return Event{}, err
	}

	existingStatus := existingEvent.Status.NormalizeDefault()
	if !existingStatus.Valid() {
		err := NewInvalidEventStatusError("invalid existing event status", nil)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return Event{}, err
	}
	nextStatus := event.Status
	if nextStatus == "" {
		// Status is optional in the API (old clients / pre-status rows):
		// preserve the existing status.
		nextStatus = existingStatus
	} else {
		if !nextStatus.Valid() {
			err := NewInvalidEventStatusError("invalid event status", nil)
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return Event{}, err
		}
		if !AllowedTransition(existingStatus, nextStatus) {
			err := NewInvalidStatusTransitionError("invalid event status transition", nil)
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return Event{}, err
		}
	}

	// Once a bracket exists the qualifying order is frozen: tiebreakers and
	// field size feed the seed/placement ranking, so changing them after
	// generation would silently reinterpret the bracket.
	if existingEvent.PlayoffGeneration > 0 {
		if !sameIntPointer(event.PlayoffFieldSize, existingEvent.PlayoffFieldSize) ||
			!sameTiebreakOrder(event.Tiebreakers, existingEvent.Tiebreakers) {
			err := NewFinalizePreconditionError("tiebreakers and playoff field size are locked once a playoff bracket exists", nil)
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return Event{}, err
		}
	}

	// Finalization is permanent for result-affecting metadata in this version.
	// Body-only updates remain available for things like a name or media fix,
	// but tiebreakers and playoff field size are part of the locked
	// competitive record.
	if existingStatus == EventStatusFinalized {
		if !sameIntPointer(event.PlayoffFieldSize, existingEvent.PlayoffFieldSize) ||
			!sameTiebreakOrder(event.Tiebreakers, existingEvent.Tiebreakers) {
			err := NewFinalizePreconditionError("finalized events cannot change tiebreakers or playoff field size", nil)
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return Event{}, err
		}
	}

	// Finalize is a precondition, not just a status flip: an event may only
	// be locked once every game is settled. Re-patching an already FINALIZED
	// event keeps working without the check so legacy/backfilled rows that
	// predate this guard remain editable for body-only updates.
	if nextStatus == EventStatusFinalized && existingStatus != EventStatusFinalized {
		storedGames, err := repo.ListGamesForEvent(ctx, id)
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
		RegistrationOptions:   event.RegistrationOptions,
		AllowedTeamSizeRange:  event.AllowedTeamSizeRange,
		NumTeams:              existingEvent.NumTeams,
		NumRosteredPlayers:    existingEvent.NumRosteredPlayers,
		NumTotalPlayers:       existingEvent.NumTotalPlayers,
		RulesDocLink:          event.RulesDocLink,
		ImageName:             event.ImageName,
		Media:                 event.Media,
		MailingListGroupID:    existingEvent.MailingListGroupID,
		Status:                nextStatus,
		// Schedule counters are schedule state, not event-body fields: a PATCH
		// must carry them forward or the next schedule write would restart
		// minting from zero. Tiebreakers are body fields: the PATCH body is a
		// full replacement, and an absent list means the default order.
		ScheduleGeneration: existingEvent.ScheduleGeneration,
		LastGameNo:         existingEvent.LastGameNo,
		Tiebreakers:        event.Tiebreakers,
		ChampionTeamID:     existingEvent.ChampionTeamID,
		PlayoffGeneration:  existingEvent.PlayoffGeneration,
		PlayoffFieldSize:   event.PlayoffFieldSize,
	}

	err = repo.UpdateEvent(ctx, updatedEvent)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return Event{}, err
	}

	return updatedEvent, nil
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

func sameIntPointer(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func sameTiebreakOrder(a, b games.TiebreakOrder) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
