package teams

import (
	"context"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"
)

var hexColorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// TeamStatus is the lifecycle state of a team. Only ACTIVE teams can enter
// events; ARCHIVED teams keep their history but are excluded.
type TeamStatus string

const (
	TeamStatusActive   TeamStatus = "ACTIVE"
	TeamStatusArchived TeamStatus = "ARCHIVED"
)

// Valid reports whether s is a known status.
func (s TeamStatus) Valid() bool {
	switch s {
	case TeamStatusActive, TeamStatusArchived:
		return true
	default:
		return false
	}
}

// Team is a persistent cross-event identity (RFC-0001 §3, teams-lite). The
// roster lives elsewhere: rosters stay empty until player-profiles lands,
// so there are no member rows and no roster validation in this cut.
// CaptainPlayerID is nullable in the MVP (strict fail-closed validation
// returns with RFC-0005, ADR-0002).
type Team struct {
	ID              uuid.UUID
	Version         int
	Name            string
	HomeCity        string
	Colors          []string
	Status          TeamStatus
	CaptainPlayerID *uuid.UUID
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// ValidateColors accepts zero to three #RRGGBB values. Empty entries are
// ignored so clients can submit a blank secondary color.
func ValidateColors(colors []string) error {
	if len(colors) > 3 {
		return NewInvalidTeamError("a team may have at most three colors", nil)
	}
	for _, color := range colors {
		trimmed := strings.TrimSpace(color)
		if trimmed == "" {
			continue
		}
		if !hexColorPattern.MatchString(trimmed) {
			return NewInvalidTeamError("team colors must be #RRGGBB hex values", nil)
		}
	}
	return nil
}

// NormalizeTeamName folds a team name for case-insensitive uniqueness:
// Unicode NFC, internal whitespace runs collapsed to one space, lowercased.
func NormalizeTeamName(name string) string {
	return norm.NFC.String(strings.ToLower(strings.Join(strings.Fields(name), " ")))
}

// Validate checks the team's structural invariants. Lengths apply to the
// normalized (trimmed) values, counted in characters to match the API
// schema, so blank or whitespace-only names cannot reserve an empty key.
func (t Team) Validate() error {
	if utf8.RuneCountInString(NormalizeTeamName(t.Name)) < 3 || utf8.RuneCountInString(t.Name) > 100 {
		return NewInvalidTeamError("team name must be 3..100 characters", nil)
	}
	trimmedCity := strings.TrimSpace(t.HomeCity)
	if utf8.RuneCountInString(trimmedCity) < 3 || utf8.RuneCountInString(t.HomeCity) > 100 {
		return NewInvalidTeamError("home city must be 3..100 characters", nil)
	}
	if !t.Status.Valid() {
		return NewInvalidTeamError("invalid team status", nil)
	}
	if err := ValidateColors(t.Colors); err != nil {
		return err
	}
	return nil
}

// Repository is the persistence port for teams.
type Repository interface {
	CreateTeam(ctx context.Context, team Team) error
	GetTeam(ctx context.Context, id uuid.UUID) (Team, error)
	// UpdateTeam applies an optimistic update, moving the name reservation
	// when the team's name changes.
	UpdateTeam(ctx context.Context, team Team, previousName string, expectedVersion int) (Team, error)
	// ListTeams pages the name-sorted team directory (GSI1). Cursors are
	// opaque and come from a previous ListTeams response.
	ListTeams(ctx context.Context, limit int32, cursor *string) (GetTeamsResponse, error)
	// SeedParticipation creates a CONFIRMED participation row plus its
	// team-history row in one transaction (MVP admin seed, INT-51).
	SeedParticipation(ctx context.Context, participation Participation, history TeamHistory, expectedEventVersion int) error
	GetParticipation(ctx context.Context, eventID, teamID uuid.UUID) (Participation, error)
	// ListParticipationsForEvent returns every participation row for an
	// event (any status); callers filter to CONFIRMED.
	ListParticipationsForEvent(ctx context.Context, eventID uuid.UUID) ([]Participation, error)
	// RemoveParticipation deletes a participation row and its team-history
	// row in one transaction. A missing participation row is reported as
	// PARTICIPATION_DOES_NOT_EXIST.
	RemoveParticipation(ctx context.Context, eventID, teamID uuid.UUID, expectedEventVersion int) error
	// ListParticipationsForEventConsistent is the strongly-consistent read
	// used by playoff generation after the bracket marker epoch is granted.
	ListParticipationsForEventConsistent(ctx context.Context, eventID uuid.UUID) ([]Participation, error)
}

// GetTeamsResponse is one page of the name-sorted team directory.
type GetTeamsResponse struct {
	Data        []Team
	Cursor      *string
	HasNextPage bool
}
