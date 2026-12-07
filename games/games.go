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
// slot. The zero value means WINNER.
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

// OrWinner resolves the zero value to WINNER and returns every other value
// unchanged.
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
// how a time-limit tie is resolved.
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

// MaxGameNo caps the per-event game-number domain.
const MaxGameNo = 9999

// Game is a single scheduled contest within an event (RFC-0002 §3).
// GameNo is the per-event, admin-facing identifier: minted from the event's
// LastGameNo high-water mark at creation and never renumbered or recycled.
// ID is the internal identity.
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
	// Revision is the qualifying revision that owns this row. Revision zero is
	// a real initial revision, so the zero value is not a sentinel: active
	// write callers must supply the revision they read (including zero). A
	// stale Game therefore carries its old revision and cannot land on a newer
	// active revision. PLAYOFF rows use 0 because they are outside the
	// qualifying revision namespace.
	Revision int
}

// PendingQualifyingWrite is the event-resident record of a qualifying
// generation in flight (ADR-0010). Staged rows are written under NewRevision
// and stay invisible until CommitQualifyingWrite makes it active. JobID
// identifies the one writer allowed to stage or commit; BaseRevision is the
// active revision the generation read; NewLastGameNo is the monotonic
// LastGameNo the commit will install. NewRevision is allocated from the event
// version namespace at begin (the post-begin version), so an abandoned
// staged revision is never reused by a later generation.
type PendingQualifyingWrite struct {
	JobID         uuid.UUID
	BaseRevision  int
	NewRevision   int
	NewLastGameNo int
}

// Validate enforces the revision write-model rules at the core boundary. The
// expectedVersion is the event version the generation read; NewRevision is
// allocated from that namespace so an abandoned revision can never be reused.
func (p PendingQualifyingWrite) Validate(expectedVersion int) error {
	if p.JobID == uuid.Nil {
		return NewInvalidScheduleError("qualifying generation requires a job id", nil)
	}
	if p.BaseRevision < 0 {
		return NewInvalidScheduleError("qualifying generation base revision cannot be negative", nil)
	}
	if p.NewRevision <= p.BaseRevision {
		return NewInvalidScheduleError("qualifying generation must allocate a newer revision", nil)
	}
	if p.NewRevision != expectedVersion+1 {
		return NewInvalidScheduleError("qualifying generation revision must be the next event version", nil)
	}
	if p.NewLastGameNo < 0 {
		return NewInvalidScheduleError("qualifying generation LastGameNo cannot be negative", nil)
	}
	return nil
}

// ValidateQualifyingStage checks the complete target revision before any
// chunk is written. Staged rows are always QUALIFYING rows of this event;
// accepting a PLAYOFF row would make it visible through the
// revision-independent playoff partition before commit.
func ValidateQualifyingStage(eventID uuid.UUID, gameList []Game) error {
	for _, game := range gameList {
		if game.EventID != eventID {
			return NewInvalidScheduleError("staged game belongs to a different event", nil)
		}
		if game.Phase != GamePhaseQualifying {
			return NewInvalidGamePhaseError("only QUALIFYING games can be staged", nil)
		}
		if err := game.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// Repository is the persistence port for games. ListGamesForEvent returns
// QUALIFYING games before PLAYOFF games: 'P' < 'Q' lexically, so the
// implementation must order phases explicitly rather than relying on key
// order.
//
// Qualifying rows live in a revision-scoped partition. Ordinary reads resolve
// the event's ActiveQualifyingRevision first and then read only that revision
// plus PLAYOFF rows, so staged rows are invisible. Concurrent schedule writes
// are serialized by the event's Version and active revision: every method that
// changes the schedule takes both from the read it made and advances the
// Version together with the row write.
type Repository interface {
	GetGameByNumber(ctx context.Context, eventID uuid.UUID, gameNo int) (Game, error)
	ListGamesForEvent(ctx context.Context, eventID uuid.UUID) ([]Game, error)

	// ListGamesForEventConsistent reads the active event revision and then
	// every page of the active qualifying revision plus PLAYOFF rows with
	// strong consistency. Bracket generation uses it for the seed inputs so a
	// result committed before the event-version read can never be missing from
	// the snapshot.
	ListGamesForEventConsistent(ctx context.Context, eventID uuid.UUID) ([]Game, error)

	// BeginQualifyingWrite installs a pending generation when the event still
	// carries expectedVersion, is QUALIFYING, and is still based on the
	// pending write's BaseRevision. It increments the event Version but leaves
	// the active schedule and LastGameNo untouched, so the old revision stays
	// fully visible. A newer begin supersedes an abandoned pending job.
	BeginQualifyingWrite(ctx context.Context, eventID uuid.UUID, expectedVersion int, pending PendingQualifyingWrite) error

	// StageQualifyingGames writes the generated rows under pending.NewRevision
	// in chunks. Every chunk is conditionally bound to the same pending JobID
	// and base revision, so a superseded job can never stage another chunk.
	// Staged rows are not visible to active reads.
	StageQualifyingGames(ctx context.Context, eventID uuid.UUID, pending PendingQualifyingWrite, gameList []Game) error

	// CommitQualifyingWrite atomically verifies the pending JobID, base
	// revision, new revision, and new LastGameNo; sets
	// ActiveQualifyingRevision to the new revision; advances LastGameNo;
	// clears the pending record; and increments the event Version. A stale or
	// superseded job cannot commit.
	CommitQualifyingWrite(ctx context.Context, eventID uuid.UUID, pending PendingQualifyingWrite) error

	// CreateScheduledGame folds the schedule guard and the row write into one
	// operation: the event update (Version CAS, QUALIFYING phase, active
	// revision, pending clear, LastGameNo = game.GameNo) and the create happen
	// together or not at all. The caller mints game.GameNo from the
	// high-water mark it read; a concurrent writer that committed first leaves
	// that Version stale, so the whole write fails rather than minting a
	// duplicate. The new row requires an empty slot.
	CreateScheduledGame(ctx context.Context, eventID uuid.UUID, expectedVersion int, game Game) error

	// DeleteScheduledGame removes a SCHEDULED/BYE/CANCELLED row and increments
	// the event Version, clears any pending generation, and requires the
	// event's expectedVersion and the row's active revision. Results are
	// refused.
	DeleteScheduledGame(ctx context.Context, eventID uuid.UUID, expectedVersion int, game Game) error

	// UpdateGameScheduleChecked rewrites a SCHEDULED row and requires the
	// event's expectedVersion, the row's active revision, and the row's stored
	// Version. When the edit moves the row's (round, seq) key, the old row is
	// removed in the same write and the destination must be empty.
	UpdateGameScheduleChecked(ctx context.Context, eventID uuid.UUID, expectedVersion int, stored, updated Game) error

	// OverridePlayoffSidesChecked applies the admin escape hatch to a
	// SCHEDULED bracket row. It preserves round/seq and feeder links, allows
	// real or TBD sides to change, and requires the event to still be
	// PLAYOFFS at expectedVersion. Snapshot qualification is checked by the
	// caller before this write.
	OverridePlayoffSidesChecked(ctx context.Context, eventID uuid.UUID, expectedVersion int, stored, updated Game) error

	// UpdateGameChecked writes a qualifying result. It requires the event to
	// still be QUALIFYING and based on game.Revision, clears any pending
	// generation, and atomically bumps the event Version so an in-flight
	// finalize or commit is invalidated. It also requires the row's Version
	// and GameNo: the GameNo makes a stale result fail against a row
	// regenerated at the same (phase, round, seq) slot, which is a different
	// game. Independent result writes on different games may both succeed.
	UpdateGameChecked(ctx context.Context, eventID uuid.UUID, game Game) error

	// UpdateGameFormatChecked rewrites only the display match format. It is a
	// narrow write, but it is still an event-scoped mutation: the event must
	// be at expectedVersion, based on the game's active revision, and in the
	// game's current phase; the event Version advances atomically with the
	// row write and any pending generation is cleared. It requires the row's
	// Version and GameNo so a concurrent edit cannot clobber a newer row.
	UpdateGameFormatChecked(ctx context.Context, eventID uuid.UUID, expectedVersion int, game Game) error

	// UpdateGameResultAdvancing writes a playoff result and, in the same
	// operation, fills the winner/loser destination slots and applies the
	// champion write. The event must still be PLAYOFFS. Each target row is
	// written from the caller's fresh read (Target) and requires
	// TargetVersion, so a downstream game edited in the meantime fails the
	// whole write instead of being clobbered.
	UpdateGameResultAdvancing(ctx context.Context, eventID uuid.UUID, game Game, advances []ResultAdvancement, champion ChampionChange) error
}

// ResultAdvancement is a slot fill with the target row as read by the caller
// just before the write. TargetVersion is the target's stored version; the
// target is written with Version advanced by one and requires TargetVersion.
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
	if g.GameNo < 1 || g.GameNo > MaxGameNo {
		return NewInvalidGameResultError(fmt.Sprintf("game number must be in 1..%d, got %d", MaxGameNo, g.GameNo), nil)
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
	// PLAYOFF game can carry them. The zero outcome is the WINNER default and
	// needs no feeder check.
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

// ValidateScheduleUpdate enforces the persistence-safe schedule-edit contract:
// only an unplayed row may be edited, game identity and the row version
// advance are fixed, and a PLAYOFF edit may change only schedule metadata.
// Round/seq, sides, feeder links, and feed outcomes remain server-owned for a
// bracket row.
func ValidateScheduleUpdate(stored, updated Game) error {
	if stored.ID != updated.ID || stored.EventID != updated.EventID ||
		stored.GameNo != updated.GameNo || stored.Phase != updated.Phase ||
		stored.Revision != updated.Revision {
		return NewInvalidScheduleError("schedule update must preserve game identity", nil)
	}
	if stored.Status != GameStatusScheduled || updated.Status != GameStatusScheduled {
		return NewVersionConflictError(fmt.Sprintf("Game %d is not SCHEDULED and cannot be edited", stored.GameNo), nil)
	}
	if updated.Version != stored.Version+1 {
		return NewInvalidScheduleError("schedule update must advance the game version by one", nil)
	}
	if stored.Phase != GamePhasePlayoff {
		return nil
	}

	if stored.Round != updated.Round || stored.Seq != updated.Seq {
		return NewInvalidScheduleError("playoff round and position are server-owned", nil)
	}
	if !sameSide(stored.SideA, updated.SideA) || !sameSide(stored.SideB, updated.SideB) {
		return NewInvalidScheduleError("playoff sides are server-owned", nil)
	}
	if !sameUUIDPtr(stored.NextGameID, updated.NextGameID) ||
		!sameSlotPtr(stored.NextGameSlot, updated.NextGameSlot) ||
		!sameUUIDPtr(stored.LoserNextGameID, updated.LoserNextGameID) ||
		!sameSlotPtr(stored.LoserNextGameSlot, updated.LoserNextGameSlot) ||
		!sameUUIDPtr(stored.PrevAID, updated.PrevAID) ||
		!sameUUIDPtr(stored.PrevBID, updated.PrevBID) ||
		stored.PrevAOutcome != updated.PrevAOutcome ||
		stored.PrevBOutcome != updated.PrevBOutcome {
		return NewInvalidScheduleError("playoff feeder links are server-owned", nil)
	}
	return nil
}

// ValidatePlayoffSideOverride is the admin escape hatch for a bracket row.
// It preserves the graph identity and the scheduled state, but allows a real
// or TBD side to change. System bye sides are immutable, and an admin cannot
// create a bye. Snapshot membership and seed/rank assignment are checked by
// the API, which owns the frozen qualifying list.
func ValidatePlayoffSideOverride(stored, updated Game) error {
	if stored.ID != updated.ID || stored.EventID != updated.EventID ||
		stored.GameNo != updated.GameNo || stored.Phase != updated.Phase ||
		stored.Revision != updated.Revision {
		return NewInvalidScheduleError("playoff side override must preserve game identity", nil)
	}
	if stored.Status != GameStatusScheduled || updated.Status != GameStatusScheduled {
		return NewVersionConflictError(fmt.Sprintf("Game %d is not SCHEDULED and cannot be edited", stored.GameNo), nil)
	}
	if updated.Version != stored.Version+1 {
		return NewInvalidScheduleError("playoff side override must advance the game version by one", nil)
	}
	if stored.Round != updated.Round || stored.Seq != updated.Seq {
		return NewInvalidScheduleError("playoff round and position are server-owned", nil)
	}
	if !sameUUIDPtr(stored.NextGameID, updated.NextGameID) ||
		!sameSlotPtr(stored.NextGameSlot, updated.NextGameSlot) ||
		!sameUUIDPtr(stored.LoserNextGameID, updated.LoserNextGameID) ||
		!sameSlotPtr(stored.LoserNextGameSlot, updated.LoserNextGameSlot) ||
		!sameUUIDPtr(stored.PrevAID, updated.PrevAID) ||
		!sameUUIDPtr(stored.PrevBID, updated.PrevBID) ||
		stored.PrevAOutcome != updated.PrevAOutcome ||
		stored.PrevBOutcome != updated.PrevBOutcome {
		return NewInvalidScheduleError("playoff feeder links are server-owned", nil)
	}
	if err := validateOverridableSide(stored.SideA, updated.SideA); err != nil {
		return err
	}
	if err := validateOverridableSide(stored.SideB, updated.SideB); err != nil {
		return err
	}
	if updated.SideA.Real() && updated.SideB.Real() &&
		*updated.SideA.TeamID == *updated.SideB.TeamID {
		return NewInvalidScheduleError("playoff sides must be distinct teams", nil)
	}
	return updated.Validate()
}

func validateOverridableSide(stored, updated Side) error {
	if stored.IsBye {
		if !updated.IsBye || updated.TeamID != nil {
			return NewInvalidScheduleError("playoff bye sides cannot be overridden", nil)
		}
		return nil
	}
	if updated.IsBye {
		return NewInvalidScheduleError("playoff sides cannot be turned into byes", nil)
	}
	return nil
}

func sameSide(a, b Side) bool {
	if a.IsBye != b.IsBye ||
		!sameUUIDPtr(a.TeamID, b.TeamID) ||
		!sameUUIDPtr(a.AdvancedFrom, b.AdvancedFrom) ||
		!sameIntPtr(a.Seed, b.Seed) {
		return false
	}
	return true
}

func sameUUIDPtr(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sameIntPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sameSlotPtr(a, b *GameSlot) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
