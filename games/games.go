package games

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// GamePhase is the tournament phase a game belongs to (RFC-0002 §3).
type GamePhase string

const (
	GamePhaseQualifying GamePhase = "QUALIFYING"
	GamePhasePlayoff    GamePhase = "PLAYOFF"
)

// Valid reports whether p is a known phase.
func (p GamePhase) Valid() bool {
	switch p {
	case GamePhaseQualifying, GamePhasePlayoff:
		return true
	default:
		return false
	}
}

// GameStatus is the lifecycle state of a game (RFC-0002 §3/§5).
type GameStatus string

const (
	GameStatusScheduled     GameStatus = "SCHEDULED"
	GameStatusInProgress    GameStatus = "IN_PROGRESS"
	GameStatusCompleted     GameStatus = "COMPLETED"
	GameStatusForfeit       GameStatus = "FORFEIT"
	GameStatusDoubleForfeit GameStatus = "DOUBLE_FORFEIT"
	GameStatusCancelled     GameStatus = "CANCELLED"
	GameStatusBye           GameStatus = "BYE"
)

// Valid reports whether s is a known status.
func (s GameStatus) Valid() bool {
	switch s {
	case GameStatusScheduled, GameStatusInProgress, GameStatusCompleted,
		GameStatusForfeit, GameStatusDoubleForfeit, GameStatusCancelled,
		GameStatusBye:
		return true
	default:
		return false
	}
}

// Resolved reports whether the game counts as settled for the finalize
// precondition: everything except SCHEDULED and IN_PROGRESS.
func (s GameStatus) Resolved() bool {
	return s.Valid() &&
		s != GameStatusScheduled &&
		s != GameStatusInProgress
}

// Deletable reports whether a schedule write may remove the row. SCHEDULED,
// BYE, and CANCELLED rows carry no result (BYE and CANCELLED are not
// results), so replace and the delete endpoint may sweep them. COMPLETED,
// FORFEIT, DOUBLE_FORFEIT, and IN_PROGRESS games are never deletable: the
// first three are records, and a live game is actively being played.
func (s GameStatus) Deletable() bool {
	switch s {
	case GameStatusScheduled, GameStatusBye, GameStatusCancelled:
		return true
	default:
		return false
	}
}

// GameSlot identifies one side of a game.
type GameSlot string

const (
	GameSlotA GameSlot = "A"
	GameSlotB GameSlot = "B"
)

// Valid reports whether s names a side.
func (s GameSlot) Valid() bool {
	return s == GameSlotA || s == GameSlotB
}

// GameFeedOutcome says which outcome of a feeder game fills a consumer's
// slot. The zero value "" is backwards-compatible and means WINNER.
type GameFeedOutcome string

const (
	GameFeedWinner GameFeedOutcome = "WINNER"
	GameFeedLoser  GameFeedOutcome = "LOSER"
)

// Valid reports whether o is an explicit feed outcome. The zero value is not
// explicit; use OrWinner to resolve it to its default meaning.
func (o GameFeedOutcome) Valid() bool {
	return o == GameFeedWinner || o == GameFeedLoser
}

// OrWinner resolves the backwards-compatible zero value to WINNER and returns
// every other value unchanged.
func (o GameFeedOutcome) OrWinner() GameFeedOutcome {
	if o == "" {
		return GameFeedWinner
	}
	return o
}

// Side is one participant in a game. A bye side carries no team; a playoff
// side may be undetermined (no team, not a bye) until its feeder games
// resolve. AdvancedFrom records the feeder game that auto-filled the side; a
// nil value means the side was set manually by an admin (or is still TBD).
type Side struct {
	TeamID       *uuid.UUID
	IsBye        bool
	AdvancedFrom *uuid.UUID
	// Seed is the team's original playoff seed, carried through advancement
	// so the public bracket can show it on later-round sides. Nil outside
	// PLAYOFF games and for TBD/byes.
	Seed *int
}

// Real reports whether the side is an actual participating team.
func (s Side) Real() bool {
	return !s.IsBye && s.TeamID != nil
}

// MatchFormat carries optional, display-oriented match rules for a single
// game. The structured fields cover the common case (a score target and a
// clock cap); Notes is the escape hatch for tournament-specific rules such as
// how a time-limit tie is resolved. The server stores and returns this
// metadata but does not enforce it yet.
type MatchFormat struct {
	TargetScore      *int
	TimeLimitSeconds *int
	Notes            *string
}

const matchFormatNotesMaxLength = 500

// Validate checks the optional match-format fields.
func (m MatchFormat) Validate() error {
	if m.TargetScore != nil && *m.TargetScore < 1 {
		return NewInvalidGameResultError("match format target score must be at least 1", nil)
	}
	if m.TimeLimitSeconds != nil && *m.TimeLimitSeconds < 1 {
		return NewInvalidGameResultError("match format time limit must be at least 1 second", nil)
	}
	if m.Notes != nil && len(*m.Notes) > matchFormatNotesMaxLength {
		return NewInvalidGameResultError(fmt.Sprintf("match format notes must be at most %d characters", matchFormatNotesMaxLength), nil)
	}
	return nil
}

// Empty reports whether the format carries no information.
func (m MatchFormat) Empty() bool {
	return m.TargetScore == nil && m.TimeLimitSeconds == nil && m.Notes == nil
}

// Game is a single scheduled contest within an event (RFC-0002 §3).
// GameNo is the per-event, admin-facing identifier: minted from the event's
// LastGameNo high-water mark at creation and never renumbered or recycled.
// ID stays the internal item identity.
type Game struct {
	ID                uuid.UUID
	EventID           uuid.UUID
	GameNo            int
	Phase             GamePhase
	Round             int
	Seq               int
	Status            GameStatus
	SideA             Side
	SideB             Side
	ScoreA            *int
	ScoreB            *int
	ForfeitSide       *GameSlot
	NextGameID        *uuid.UUID
	NextGameSlot      *GameSlot
	LoserNextGameID   *uuid.UUID
	LoserNextGameSlot *GameSlot
	PrevAID           *uuid.UUID
	PrevBID           *uuid.UUID
	PrevAOutcome      GameFeedOutcome
	PrevBOutcome      GameFeedOutcome
	Notes             *string
	MatchFormat       *MatchFormat
	StartTime         *time.Time
	Version           int
}

// Repository is the persistence port for games. ListGamesForEvent returns
// QUALIFYING games before PLAYOFF games: 'P' < 'Q' lexically, so the adapter
// must order phases explicitly rather than relying on key order.
//
// Concurrent schedule writes are serialized by the EVENT item's Version:
// every method that changes the schedule takes the event version it read and
// flips it inside the same transaction as the row write (or, for a generated
// batch, before the batch). A writer whose read is stale fails the condition
// instead of minting over it.
type Repository interface {
	GetGameByNumber(ctx context.Context, eventID uuid.UUID, gameNo int) (Game, error)
	ListGamesForEvent(ctx context.Context, eventID uuid.UUID) ([]Game, error)

	// ListGamesForEventConsistent reads with strong consistency. Playoff
	// generation uses it to re-derive the seed standings AFTER the bracket
	// marker epoch is granted, so a qualifying result committed just before
	// the marker is never missed by an eventually-consistent read.
	ListGamesForEventConsistent(ctx context.Context, eventID uuid.UUID) ([]Game, error)

	// BeginScheduleWrite is the epoch grant for a multi-step schedule write
	// (generate): it increments the EVENT item's ScheduleGeneration and
	// Version only when the event still carries expectedVersion and is not
	// FINALIZED. It returns the new event Version, which later steps of the
	// same write pass as their epoch. It writes no games, so a read taken
	// after a successful grant cannot be raced by another schedule writer
	// without that writer invalidating this epoch.
	BeginScheduleWrite(ctx context.Context, eventID uuid.UUID, expectedVersion int) (int, error)

	// BeginPlayoffWrite is the epoch grant for generating a playoff bracket.
	// In one transaction it sets the EVENT item's PlayoffGeneration marker
	// (permanently locking the qualifying field), increments Version and
	// ScheduleGeneration, and requires expectedVersion to still be current
	// and the event not FINALIZED. It returns the new event Version. The
	// marker is the structural counterpart of the qualifying-lock checks:
	// once it exists, no qualifying schedule write can pass its condition.
	BeginPlayoffWrite(ctx context.Context, eventID uuid.UUID, expectedVersion int) (int, error)

	// AbortPlayoffWrite clears the playoff marker after a generation failure
	// that occurred before the bracket was fully written. It is best-effort:
	// an already-cleared or finalized event is left alone. A retry after a
	// partial write sweeps the unplayed rows and regenerates the bracket.
	AbortPlayoffWrite(ctx context.Context, eventID uuid.UUID) error

	// ReserveGameNumbers advances the EVENT item's LastGameNo high-water mark
	// to lastGameNo (never backwards) and increments Version when
	// expectedVersion still matches. Mints are exact and never recycled after
	// a delete. Returns the new event Version.
	ReserveGameNumbers(ctx context.Context, eventID uuid.UUID, expectedVersion int, lastGameNo int) (int, error)

	// CreateGames writes a generated schedule in transactions of at most 100
	// actions. Each transaction carries a ConditionCheck on the EVENT item at
	// epochVersion (and not FINALIZED) and every put is conditional on
	// (attribute_not_exists(Status) OR Status = SCHEDULED): a preserved
	// result row blocks its slot instead of being overwritten. Chunks are
	// atomic individually, not as a group, so a mid-flight result or a
	// concurrent epoch change can leave earlier chunks written; the caller
	// aborts and a later replace sweeps the unplayed leftovers.
	CreateGames(ctx context.Context, eventID uuid.UUID, epochVersion int, gameList []Game) error

	// DeleteGames deletes the named unplayed games in transactions of at most
	// 100 actions. Rows are resolved from a pre-delete read; every delete is
	// conditional on that row's Version and on the row still being deletable
	// (SCHEDULED/BYE/CANCELLED), and every transaction checks the EVENT item
	// at epochVersion and not FINALIZED. A result recorded after the
	// pre-delete read bumps the row's Version, so the first chunk touching it
	// fails; that chunk is atomic, but earlier chunks may already have
	// committed. Results themselves are never deleted.
	DeleteGames(ctx context.Context, eventID uuid.UUID, epochVersion int, gameNos []int) error

	// CreateScheduledGame folds the schedule guard and the row write into ONE
	// transaction: the event update (Version CAS, FINALIZED barrier,
	// ScheduleGeneration +1, LastGameNo = game.GameNo) and the conditional
	// put happen together or not at all. The caller mints game.GameNo from
	// the high-water mark it read; a concurrent schedule writer that
	// committed first leaves that Version stale, so the whole transaction
	// fails rather than minting a duplicate. The put requires an empty slot.
	CreateScheduledGame(ctx context.Context, eventID uuid.UUID, expectedVersion int, game Game) error

	// DeleteScheduledGame bumps the schedule generation and deletes a
	// SCHEDULED/BYE/CANCELLED row in one transaction, conditional on the
	// row's Version and the event's expectedVersion. Results are refused.
	DeleteScheduledGame(ctx context.Context, eventID uuid.UUID, expectedVersion int, game Game) error

	// UpdateGameScheduleChecked bumps the schedule generation and rewrites a
	// SCHEDULED row in one transaction, conditional on the event's
	// expectedVersion and the row's stored Version. When the edit moves the
	// row's (round, seq) key, the old row is deleted in the same transaction
	// and the destination must be empty.
	UpdateGameScheduleChecked(ctx context.Context, eventID uuid.UUID, expectedVersion int, stored, updated Game) error

	// UpdateGameChecked writes a game result. It does not change the
	// schedule, so it does not bump the event Version; it carries a
	// ConditionCheck on the EVENT item so a post-finalize edit is
	// structurally impossible, plus Version and GameNo conditions on the
	// row: the GameNo makes a stale result fail against a row regenerated at
	// the same (phase, round, seq) slot, which is a different game.
	UpdateGameChecked(ctx context.Context, eventID uuid.UUID, game Game) error

	// UpdateGameFormatChecked rewrites only the display match format. It is
	// not a schedule or result write: it does not bump the event Version or
	// ScheduleGeneration and it is allowed for any game status. It still
	// refuses once the event is FINALIZED, and conditions on the row's
	// Version and GameNo so a concurrent edit cannot clobber a newer row.
	UpdateGameFormatChecked(ctx context.Context, eventID uuid.UUID, game Game) error

	// UpdateGameResultAdvancing writes a game result and, in the SAME
	// transaction, fills the winner/loser destination slots and applies the
	// champion write. Each target row is written from the caller's fresh read
	// (Target) and conditional on TargetVersion, so a downstream game edited
	// in the meantime fails the whole transaction instead of being clobbered.
	UpdateGameResultAdvancing(ctx context.Context, eventID uuid.UUID, game Game, advances []ResultAdvancement, champion ChampionChange) error
}

// ResultAdvancement is a slot fill with the target row as read by the caller
// just before the write. TargetVersion is the target's stored version; the
// adapter puts the full Target item with Version bumped by one and conditions
// on TargetVersion.
type ResultAdvancement struct {
	Advancement
	Target        Game
	TargetVersion int
}

// ChampionChange describes the event-row champion write that rides along with
// a final's result. The zero value changes nothing; Set points at the winning
// team; Clear removes a champion retracted by a result edit. Set and Clear are
// mutually exclusive.
type ChampionChange struct {
	Set   *uuid.UUID
	Clear bool
}

// Validate checks the game's structural invariants and status-specific
// result rules (RFC-0002 §3/§5).
func (g Game) Validate() error {
	if !g.Phase.Valid() {
		return NewInvalidGamePhaseError(fmt.Sprintf("invalid game phase %q", string(g.Phase)), nil)
	}
	if !g.Status.Valid() {
		return NewInvalidGameStatusError(fmt.Sprintf("invalid game status %q", string(g.Status)), nil)
	}
	if g.GameNo < 1 || g.GameNo > 9999 {
		return NewInvalidGameResultError(fmt.Sprintf("game number must be in 1..9999, got %d", g.GameNo), nil)
	}
	// Round/seq are two-digit schedule positions: game keys encode them as
	// %02d, so values above 99 would break schedule order.
	if g.Round < 1 || g.Round > 99 || g.Seq < 1 || g.Seq > 99 {
		return NewInvalidGameResultError(fmt.Sprintf("round and seq must be in 1..99, got round=%d seq=%d", g.Round, g.Seq), nil)
	}
	for _, side := range []Side{g.SideA, g.SideB} {
		if side.IsBye && side.TeamID != nil {
			return NewInvalidGameResultError("bye side must not carry a team", nil)
		}
		// Advancement provenance is bracket metadata: a side auto-filled by a
		// feeder is only meaningful in a PLAYOFF game.
		if side.AdvancedFrom != nil && g.Phase != GamePhasePlayoff {
			return NewInvalidGamePhaseError("side advancement provenance requires PLAYOFF phase", nil)
		}
	}
	if g.ForfeitSide != nil && !g.ForfeitSide.Valid() {
		return NewInvalidGameResultError(fmt.Sprintf("invalid forfeit side %q", string(*g.ForfeitSide)), nil)
	}
	if g.MatchFormat != nil {
		if err := g.MatchFormat.Validate(); err != nil {
			return err
		}
	}
	for _, score := range []*int{g.ScoreA, g.ScoreB} {
		if score != nil && *score < 0 {
			return NewInvalidGameResultError("scores must not be negative", nil)
		}
	}
	if g.Phase == GamePhasePlayoff &&
		g.Status == GameStatusCompleted &&
		g.ScoreA != nil && g.ScoreB != nil &&
		*g.ScoreA == *g.ScoreB {
		return NewInvalidGameResultError("playoff games cannot end in a tie", nil)
	}

	// Loser feeders and explicit feed outcomes are bracket metadata: only a
	// PLAYOFF game can carry them. The zero outcome is the backwards-compatible
	// WINNER default and needs no feeder check.
	loserPathSet := g.LoserNextGameID != nil || g.LoserNextGameSlot != nil
	outcomeSet := g.PrevAOutcome != "" || g.PrevBOutcome != ""
	if (loserPathSet || outcomeSet) && g.Phase != GamePhasePlayoff {
		return NewInvalidGamePhaseError("playoff feed metadata requires PLAYOFF phase", nil)
	}
	if g.PrevAOutcome != "" && !g.PrevAOutcome.Valid() {
		return NewInvalidGameResultError(fmt.Sprintf("invalid prev A feed outcome %q", string(g.PrevAOutcome)), nil)
	}
	if g.PrevBOutcome != "" && !g.PrevBOutcome.Valid() {
		return NewInvalidGameResultError(fmt.Sprintf("invalid prev B feed outcome %q", string(g.PrevBOutcome)), nil)
	}
	if g.PrevAOutcome != "" && g.PrevAID == nil {
		return NewInvalidGameResultError("prev A feed outcome requires a prev A game", nil)
	}
	if g.PrevBOutcome != "" && g.PrevBID == nil {
		return NewInvalidGameResultError("prev B feed outcome requires a prev B game", nil)
	}
	if g.LoserNextGameSlot != nil && !g.LoserNextGameSlot.Valid() {
		return NewInvalidGameResultError(fmt.Sprintf("invalid loser next slot %q", string(*g.LoserNextGameSlot)), nil)
	}
	// A loser advances only from a game that also advances its winner, so the
	// winner path must be complete before a loser edge may be attached.
	if loserPathSet && (g.NextGameID == nil || g.NextGameSlot == nil) {
		return NewInvalidGameResultError("loser path requires a winner path", nil)
	}

	switch g.Status {
	case GameStatusScheduled:
		if g.ScoreA != nil || g.ScoreB != nil {
			return NewInvalidGameResultError("scheduled game must not carry scores", nil)
		}
		if g.ForfeitSide != nil {
			return NewInvalidGameResultError("scheduled game must not carry a forfeit side", nil)
		}
		// A bye is a resolved row: it can never be turned back into an
		// unresolved game, so a SCHEDULED game has no bye side.
		if g.SideA.IsBye || g.SideB.IsBye {
			return NewInvalidGameResultError("scheduled game must not carry a bye side", nil)
		}
		// A QUALIFYING row is a real contest, so both sides must name a
		// team. PLAYOFF rows legitimately keep undetermined (TBD) sides
		// until their feeder games resolve.
		if g.Phase == GamePhaseQualifying && (!g.SideA.Real() || !g.SideB.Real()) {
			return NewInvalidGameResultError("qualifying game requires two real sides", nil)
		}
		if g.SideA.Real() && g.SideB.Real() && *g.SideA.TeamID == *g.SideB.TeamID {
			return NewInvalidGameResultError("game sides must be distinct teams", nil)
		}
	case GameStatusInProgress:
		if err := requireContestedSides(g); err != nil {
			return err
		}
		// Live scores are drafts: either side may be absent while play is
		// ongoing, and they never feed standings until COMPLETED.
		if g.ForfeitSide != nil {
			return NewInvalidGameResultError("in-progress game must not carry a forfeit side", nil)
		}
	case GameStatusCompleted:
		if err := requireContestedSides(g); err != nil {
			return err
		}
		if g.ScoreA == nil || g.ScoreB == nil {
			return NewInvalidGameResultError("completed game requires both scores", nil)
		}
		if g.ForfeitSide != nil {
			return NewInvalidGameResultError("completed game must not carry a forfeit side", nil)
		}
	case GameStatusForfeit:
		if err := requireContestedSides(g); err != nil {
			return err
		}
		if g.ForfeitSide == nil {
			return NewInvalidGameResultError("forfeit game requires a forfeit side", nil)
		}
		// Forfeit scores are historical decoration recorded by the admin, not
		// the outcome (D2): unlike COMPLETED, no winner is required.
	case GameStatusDoubleForfeit:
		if err := requireContestedSides(g); err != nil {
			return err
		}
		if g.ForfeitSide != nil {
			return NewInvalidGameResultError("double forfeit must not single out a forfeit side", nil)
		}
		// Both sides record a loss with pf/pa 0: scores are both absent or
		// both zero, never split.
		if (g.ScoreA == nil) != (g.ScoreB == nil) {
			return NewInvalidGameResultError("double forfeit scores must both be absent or both be zero", nil)
		}
		if (g.ScoreA != nil && *g.ScoreA != 0) || (g.ScoreB != nil && *g.ScoreB != 0) {
			return NewInvalidGameResultError("double forfeit scores must be 0 or absent", nil)
		}
	case GameStatusCancelled:
		if g.ForfeitSide != nil {
			return NewInvalidGameResultError("cancelled game must not carry a forfeit side", nil)
		}
		if g.ScoreA != nil || g.ScoreB != nil {
			return NewInvalidGameResultError("cancelled game must not carry scores", nil)
		}
	case GameStatusBye:
		if g.ForfeitSide != nil {
			return NewInvalidGameResultError("bye game must not carry a forfeit side", nil)
		}
		if g.ScoreA != nil || g.ScoreB != nil {
			return NewInvalidGameResultError("bye game must not carry scores", nil)
		}
		// A bye is granted to someone: exactly one bye side, one real side.
		byeCount := 0
		for _, side := range []Side{g.SideA, g.SideB} {
			if side.IsBye {
				byeCount++
			} else if !side.Real() {
				return NewInvalidGameResultError("bye game sides must be one bye and one real team", nil)
			}
		}
		if byeCount != 1 {
			return NewInvalidGameResultError("bye game sides must be one bye and one real team", nil)
		}
	}

	return nil
}

func requireContestedSides(g Game) error {
	if !g.SideA.Real() || !g.SideB.Real() {
		return NewInvalidGameResultError("result game requires two real sides", nil)
	}
	if *g.SideA.TeamID == *g.SideB.TeamID {
		return NewInvalidGameResultError("game sides must be distinct teams", nil)
	}
	return nil
}
