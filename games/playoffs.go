package games

import (
	"fmt"
	"math/bits"
	"sort"

	"github.com/google/uuid"
)

// Bounds for a single-elimination playoff field.
const (
	MinPlayoffTeams = 3
	MaxPlayoffTeams = 16
)

// GenerateSingleElimination builds a single-elimination bracket from seeds in
// rank order (seeds[0] is first). Rounds are ceil(log2 N); the field is padded
// to the next power of two with byes for the lowest seeds. Round-1 byes are
// emitted as resolved BYE rows, and every other round is SCHEDULED with TBD
// sides until a feeder resolves.
//
// The rank-order-to-slot fold is the conventional bracket layout: a region of
// seeds splits recursively (top = ranks 1 and 4 mod 4, bottom = ranks 2 and 3
// mod 4; the bottom subregion splits reversed), so for N=6 round one is
// 1vBYE, 4v5, 3v6, 2vBYE. A third-place game is added for N >= 4, fed by the
// losers of the two semifinals. Emitted games are PLAYOFF, version 1, with
// GameNo 0; the caller assigns it.
func GenerateSingleElimination(eventID uuid.UUID, seeds []uuid.UUID) ([]Game, error) {
	if len(seeds) < MinPlayoffTeams {
		return nil, NewInvalidScheduleError(fmt.Sprintf("playoff field must have at least %d seeds", MinPlayoffTeams), nil)
	}
	if err := checkField(seeds, MaxPlayoffTeams); err != nil {
		return nil, err
	}

	rounds := bits.Len(uint(len(seeds) - 1))
	size := 1 << rounds

	entries := make([]playoffEntry, size)
	for i := range entries {
		if i < len(seeds) {
			entries[i] = playoffEntry{teamID: seeds[i], seed: i + 1}
		} else {
			entries[i] = playoffEntry{bye: true}
		}
	}

	matches := placeEntries(entries, false)
	roundGames := make([][]Game, rounds+1)

	roundGames[1] = make([]Game, len(matches))
	for i, match := range matches {
		if match.a.bye && match.b.bye {
			return nil, NewInvalidScheduleError("internal error: bye paired with bye", nil)
		}
		status := GameStatusScheduled
		if match.a.bye || match.b.bye {
			status = GameStatusBye
		}
		roundGames[1][i] = Game{
			ID:      uuid.New(),
			EventID: eventID,
			Phase:   GamePhasePlayoff,
			Round:   1,
			Seq:     i + 1,
			Status:  status,
			SideA:   match.a.side(),
			SideB:   match.b.side(),
			Version: 1,
		}
	}

	for round := 2; round <= rounds; round++ {
		count := size >> round
		roundGames[round] = make([]Game, count)
		for i := range roundGames[round] {
			roundGames[round][i] = Game{
				ID:      uuid.New(),
				EventID: eventID,
				Phase:   GamePhasePlayoff,
				Round:   round,
				Seq:     i + 1,
				Status:  GameStatusScheduled,
				Version: 1,
			}
		}
	}

	// Winner path: each game feeds the next round by bracket position, the odd
	// one into slot A and the even one into slot B.
	for round := 1; round < rounds; round++ {
		for i := range roundGames[round] {
			feeder := &roundGames[round][i]
			consumer := &roundGames[round+1][i/2]
			slot := GameSlotA
			if i%2 == 1 {
				slot = GameSlotB
			}
			feeder.NextGameID = &consumer.ID
			feeder.NextGameSlot = &slot
		}
	}

	// Consumer prev links, and immediate pre-fill from a bye feeder. A slot fed
	// by a non-BYE game stays TBD until that game resolves.
	for round := 2; round <= rounds; round++ {
		for i := range roundGames[round] {
			consumer := &roundGames[round][i]
			prevA := &roundGames[round-1][2*i]
			prevB := &roundGames[round-1][2*i+1]
			consumer.PrevAID = &prevA.ID
			consumer.PrevBID = &prevB.ID
			if prevA.Status == GameStatusBye {
				if winner, ok := WinnerSide(*prevA); ok {
					feederID := prevA.ID
					consumer.SideA = Side{TeamID: winner.TeamID, Seed: winner.Seed, AdvancedFrom: &feederID}
				}
			}
			if prevB.Status == GameStatusBye {
				if winner, ok := WinnerSide(*prevB); ok {
					feederID := prevB.ID
					consumer.SideB = Side{TeamID: winner.TeamID, Seed: winner.Seed, AdvancedFrom: &feederID}
				}
			}
		}
	}

	var third *Game
	if len(seeds) >= 4 {
		// Semifinals are the two games of the penultimate round.
		semis := roundGames[rounds-1]
		slotA, slotB := GameSlotA, GameSlotB
		third = &Game{
			ID:           uuid.New(),
			EventID:      eventID,
			Phase:        GamePhasePlayoff,
			Round:        rounds + 1,
			Seq:          1,
			Status:       GameStatusScheduled,
			PrevAID:      &semis[0].ID,
			PrevAOutcome: GameFeedLoser,
			PrevBID:      &semis[1].ID,
			PrevBOutcome: GameFeedLoser,
			Version:      1,
		}
		semis[0].LoserNextGameID = &third.ID
		semis[0].LoserNextGameSlot = &slotA
		semis[1].LoserNextGameID = &third.ID
		semis[1].LoserNextGameSlot = &slotB
	}

	result := make([]Game, 0, size-1)
	for round := 1; round <= rounds; round++ {
		result = append(result, roundGames[round]...)
	}
	if third != nil {
		result = append(result, *third)
	}
	return result, nil
}

// playoffEntry is one slot of the padded bracket: a seed team or a bye.
type playoffEntry struct {
	teamID uuid.UUID
	bye    bool
	seed   int
}

func (e playoffEntry) side() Side {
	if e.bye {
		return Side{IsBye: true}
	}
	id := e.teamID
	seed := e.seed
	return Side{TeamID: &id, Seed: &seed}
}

type roundOneMatch struct {
	a, b playoffEntry
}

// placeEntries folds a region of the seeded field into round-1 pairings. The
// region is a contiguous, rank-sorted slice of the bracket: normal splits put
// ranks 1 and 4 mod 4 on top, reversed splits put ranks 2 and 3 mod 4 there,
// and the recursion always continues normal on top and reversed on bottom.
func placeEntries(region []playoffEntry, reversed bool) []roundOneMatch {
	if len(region) == 2 {
		return []roundOneMatch{{a: region[0], b: region[1]}}
	}

	top := make([]playoffEntry, 0, len(region)/2)
	bottom := make([]playoffEntry, 0, len(region)/2)
	for i, entry := range region {
		rank := (i + 1) % 4
		topHalf := rank == 1 || rank == 0
		if reversed {
			topHalf = rank == 2 || rank == 3
		}
		if topHalf {
			top = append(top, entry)
		} else {
			bottom = append(bottom, entry)
		}
	}

	return append(placeEntries(top, false), placeEntries(bottom, true)...)
}

// Advancement is one slot mutation produced by resolving a game: the target
// game and side plus the team that advances into it. A zero TeamID on a
// ResultAdvancement is a retraction; the accompanying Target side is then
// empty and is the authoritative representation.
type Advancement struct {
	TargetID uuid.UUID
	Slot     GameSlot
	TeamID   uuid.UUID
	Seed     *int
}

// Winner returns the team that won a resolved game. COMPLETED picks the higher
// score, FORFEIT picks the side that did not forfeit, and BYE returns the real
// side. A draw (which v1 play forbids but Validate permits) falls back to side
// B deterministically; Loser is its complement. Everything else, including
// IN_PROGRESS and BYE's bye side, has no winner.
func WinnerSide(g Game) (Side, bool) {
	switch g.Status {
	case GameStatusCompleted:
		if g.ScoreA == nil || g.ScoreB == nil {
			return Side{}, false
		}
		if g.Phase == GamePhasePlayoff && *g.ScoreA == *g.ScoreB {
			return Side{}, false
		}
		side := g.SideB
		if *g.ScoreA > *g.ScoreB {
			side = g.SideA
		}
		if !side.Real() {
			return Side{}, false
		}
		return side, true
	case GameStatusForfeit:
		if g.ForfeitSide == nil {
			return Side{}, false
		}
		side := g.SideA
		if *g.ForfeitSide == GameSlotA {
			side = g.SideB
		} else if *g.ForfeitSide != GameSlotB {
			return Side{}, false
		}
		if !side.Real() {
			return Side{}, false
		}
		return side, true
	case GameStatusBye:
		if g.SideA.Real() {
			return g.SideA, true
		}
		if g.SideB.Real() {
			return g.SideB, true
		}
		return Side{}, false
	default:
		return Side{}, false
	}
}

func Winner(g Game) (uuid.UUID, bool) {
	side, ok := WinnerSide(g)
	if !ok {
		return uuid.UUID{}, false
	}
	return sideTeam(side)
}

// Loser returns the team that lost a resolved game. COMPLETED picks the lower
// score (the complement of Winner on a draw), FORFEIT picks the forfeiting
// side, and everything else has no loser.
func LoserSide(g Game) (Side, bool) {
	switch g.Status {
	case GameStatusCompleted:
		if g.ScoreA == nil || g.ScoreB == nil {
			return Side{}, false
		}
		if g.Phase == GamePhasePlayoff && *g.ScoreA == *g.ScoreB {
			return Side{}, false
		}
		side := g.SideA
		if *g.ScoreB < *g.ScoreA {
			side = g.SideB
		}
		if !side.Real() {
			return Side{}, false
		}
		return side, true
	case GameStatusForfeit:
		if g.ForfeitSide == nil {
			return Side{}, false
		}
		side := g.SideA
		if *g.ForfeitSide == GameSlotB {
			side = g.SideB
		} else if *g.ForfeitSide != GameSlotA {
			return Side{}, false
		}
		if !side.Real() {
			return Side{}, false
		}
		return side, true
	default:
		return Side{}, false
	}
}

func Loser(g Game) (uuid.UUID, bool) {
	side, ok := LoserSide(g)
	if !ok {
		return uuid.UUID{}, false
	}
	return sideTeam(side)
}

type slotFill struct {
	target uuid.UUID
	slot   GameSlot
	team   uuid.UUID
	seed   *int
}

// resultFills returns the winner-path and loser-path fills produced by a game's
// result. Only COMPLETED and FORFEIT advance; IN_PROGRESS, BYE,
// DOUBLE_FORFEIT, CANCELLED, and SCHEDULED never do.
func resultFills(g Game) []slotFill {
	switch g.Status {
	case GameStatusCompleted, GameStatusForfeit:
	default:
		return nil
	}

	var fills []slotFill
	if winner, ok := WinnerSide(g); ok && g.NextGameID != nil && g.NextGameSlot != nil {
		fills = append(fills, slotFill{target: *g.NextGameID, slot: *g.NextGameSlot, team: *winner.TeamID, seed: winner.Seed})
	}
	if loser, ok := LoserSide(g); ok && g.LoserNextGameID != nil && g.LoserNextGameSlot != nil {
		fills = append(fills, slotFill{target: *g.LoserNextGameID, slot: *g.LoserNextGameSlot, team: *loser.TeamID, seed: loser.Seed})
	}
	return fills
}

// SlotChange is one slot mutation produced by resolving/correcting a game:
// TeamID non-nil fills the slot (from a feeder advance), nil clears it (the
// feeder's previous auto-fill is retracted).
type SlotChange struct {
	TargetID uuid.UUID
	Slot     GameSlot
	TeamID   *uuid.UUID
	Seed     *int
}

// ResolveSlotChanges returns the downstream slot mutations for a game's new
// result. For COMPLETED/FORFEIT it fills the winner path and loser path; an
// already-filled slot is only overwritten when its AdvancedFrom is this very
// game (a correction), and left alone when it was set by an admin
// (AdvancedFrom nil or a different feeder). For SCHEDULED/IN_PROGRESS/
// CANCELLED/DOUBLE_FORFEIT it CLEARS every slot whose AdvancedFrom is this
// game. IN_PROGRESS itself never advances, and BYE rows produce no changes.
//
// The bracket contains the TARGETS; updated is the feeder with its new result.
func ResolveSlotChanges(bracket []Game, updated Game) []SlotChange {
	byID := make(map[uuid.UUID]Game, len(bracket))
	for _, g := range bracket {
		byID[g.ID] = g
	}

	switch updated.Status {
	case GameStatusCompleted, GameStatusForfeit:
		// Fill the winner and loser paths below.
	case GameStatusScheduled, GameStatusInProgress, GameStatusCancelled, GameStatusDoubleForfeit:
		// Retract every slot this game previously auto-filled.
		var changes []SlotChange
		for _, target := range bracket {
			for _, slot := range []GameSlot{GameSlotA, GameSlotB} {
				side := sideAt(target, slot)
				if side.AdvancedFrom != nil && *side.AdvancedFrom == updated.ID {
					changes = append(changes, SlotChange{TargetID: target.ID, Slot: slot})
				}
			}
		}
		return changes
	default:
		// BYE and any other status never change downstream slots.
		return nil
	}

	var changes []SlotChange
	for _, f := range resultFills(updated) {
		target, ok := byID[f.target]
		if !ok {
			continue
		}
		side := sideAt(target, f.slot)
		if !canAutoFill(side, updated.ID) {
			continue
		}
		team := f.team
		changes = append(changes, SlotChange{TargetID: f.target, Slot: f.slot, TeamID: &team, Seed: f.seed})
	}
	return changes
}

// canAutoFill reports whether a feeder may write the slot: an empty slot is
// always fillable, while an occupied slot is only replaceable when this same
// feeder previously filled it (a corrected result).
func canAutoFill(side Side, feederID uuid.UUID) bool {
	if side.IsBye {
		return false
	}
	if !side.Real() {
		return true
	}
	return side.AdvancedFrom != nil && *side.AdvancedFrom == feederID
}

func sideAt(g Game, slot GameSlot) Side {
	switch slot {
	case GameSlotA:
		return g.SideA
	case GameSlotB:
		return g.SideB
	default:
		return Side{}
	}
}

// recordedPlayoffResult reports whether a playoff status is a recorded result
// that cannot be replaced in place.
func recordedPlayoffResult(s GameStatus) bool {
	switch s {
	case GameStatusCompleted, GameStatusForfeit, GameStatusDoubleForfeit:
		return true
	default:
		return false
	}
}

// ValidatePlayoffResultChange enforces the reverse-order correction protocol
// for playoff rows: a system BYE is immutable, a recorded result may only be
// retracted with CANCELLED, and a retraction is refused while an immediate
// consumer is live or already carries a record.
func ValidatePlayoffResultChange(bracket []Game, stored, updated Game) error {
	if stored.Phase != GamePhasePlayoff {
		return nil
	}
	if stored.Status == GameStatusBye {
		if updated.Status == GameStatusBye {
			return nil
		}
		return NewResultLockedError(fmt.Sprintf("playoff BYE game %d is immutable", stored.GameNo), nil)
	}
	if !recordedPlayoffResult(stored.Status) {
		return nil
	}
	if updated.Status != GameStatusCancelled {
		return NewResultLockedError(
			fmt.Sprintf("game %d already has a recorded playoff result; retract it with CANCELLED before re-entering", stored.GameNo), nil)
	}

	byID := make(map[uuid.UUID]Game, len(bracket))
	for _, g := range bracket {
		byID[g.ID] = g
	}
	for _, consumerID := range immediateConsumers(stored) {
		consumer, ok := byID[consumerID]
		if !ok {
			continue
		}
		if consumer.Status == GameStatusInProgress || recordedPlayoffResult(consumer.Status) {
			return NewResultLockedError(
				fmt.Sprintf("cannot retract game %d while downstream game %d is %s; retract it first", stored.GameNo, consumer.GameNo, consumer.Status), nil)
		}
	}
	return nil
}

func immediateConsumers(g Game) []uuid.UUID {
	var ids []uuid.UUID
	if g.NextGameID != nil {
		ids = append(ids, *g.NextGameID)
	}
	if g.LoserNextGameID != nil {
		ids = append(ids, *g.LoserNextGameID)
	}
	return ids
}

// PlanResultWrite returns the slot fills and champion change for recording
// updated's result against bracket. Each ResultAdvancement carries the target
// row as read from bracket and its current version. The provenance rules are
// ResolveSlotChanges': a retraction clears only this game's own auto-fill, and
// an occupied slot is never overwritten. A CANCELLED target is unresolved and
// may be filled or cleared during the retract/re-enter workflow; a target that
// has started or recorded a result refuses changes, so a played downstream
// game is never rewritten.
func PlanResultWrite(bracket []Game, updated Game) ([]ResultAdvancement, ChampionChange, error) {
	byID := make(map[uuid.UUID]Game, len(bracket))
	for _, g := range bracket {
		byID[g.ID] = g
	}

	changes := ResolveSlotChanges(bracket, updated)
	advances := make([]ResultAdvancement, 0, len(changes))
	for _, change := range changes {
		target, ok := byID[change.TargetID]
		if !ok {
			return nil, ChampionChange{}, fmt.Errorf("playoff advancement target %s not found", change.TargetID)
		}
		if target.Status != GameStatusScheduled && target.Status != GameStatusCancelled {
			return nil, ChampionChange{}, NewResultLockedError(
				fmt.Sprintf("cannot change game %d while downstream game %d is %s; retract downstream results first", updated.GameNo, target.GameNo, target.Status), nil)
		}

		switch change.Slot {
		case GameSlotA:
			target.SideA = targetSide(updated.ID, change.TeamID, change.Seed)
		case GameSlotB:
			target.SideB = targetSide(updated.ID, change.TeamID, change.Seed)
		default:
			return nil, ChampionChange{}, fmt.Errorf("invalid playoff advancement slot %q", change.Slot)
		}

		advancement := Advancement{TargetID: change.TargetID, Slot: change.Slot, Seed: change.Seed}
		if change.TeamID != nil {
			advancement.TeamID = *change.TeamID
		}
		advances = append(advances, ResultAdvancement{
			Advancement:   advancement,
			Target:        target,
			TargetVersion: target.Version,
		})
	}

	var champion ChampionChange
	if IsFinal(updated) {
		switch updated.Status {
		case GameStatusCompleted, GameStatusForfeit:
			if winner, ok := Winner(updated); ok {
				champion.Set = &winner
			}
		case GameStatusScheduled, GameStatusInProgress,
			GameStatusCancelled, GameStatusDoubleForfeit:
			champion.Clear = true
		}
	}
	return advances, champion, nil
}

// PlayoffSideEdit describes one side of an admin override. A nil TeamID clears
// the side to TBD.
type PlayoffSideEdit struct {
	TeamID *uuid.UUID
}

// PlayoffSideEdits is the admin replacement request for both sides.
type PlayoffSideEdits struct {
	SideA PlayoffSideEdit
	SideB PlayoffSideEdit
}

// PlanPlayoffSideOverride applies the ADR-0010 admin escape hatch without
// touching storage. The replacement must be in the frozen qualifying field and
// must not already be active elsewhere in the bracket. Replacements are
// deliberately unranked: the slot seed is not inherited and the qualifying
// rank is not reused as a seed. An unchanged team keeps its current side,
// including seed and advancement provenance.
func PlanPlayoffSideOverride(snapshot BracketSnapshot, bracket []Game, stored, updated Game, edits PlayoffSideEdits) (Game, error) {
	allowed := make(map[uuid.UUID]struct{}, len(snapshot.Qualifying))
	for _, standing := range snapshot.Qualifying {
		if standing.DNS {
			continue
		}
		allowed[standing.TeamID] = struct{}{}
	}

	byID := make(map[uuid.UUID]Game, len(bracket))
	for _, game := range bracket {
		byID[game.ID] = game
	}

	for _, targetID := range []*uuid.UUID{stored.NextGameID, stored.LoserNextGameID} {
		if targetID == nil {
			continue
		}
		target, ok := byID[*targetID]
		if !ok {
			continue
		}
		switch target.Status {
		case GameStatusInProgress, GameStatusCompleted,
			GameStatusForfeit, GameStatusDoubleForfeit:
			return Game{}, NewResultLockedError(
				fmt.Sprintf("cannot change sides: downstream game %d has started or been recorded", target.GameNo), nil)
		}
	}

	activeElsewhere := func(teamID uuid.UUID) (Game, bool) {
		for _, game := range bracket {
			if game.ID == stored.ID || game.Phase != GamePhasePlayoff {
				continue
			}
			if game.Status != GameStatusScheduled && game.Status != GameStatusInProgress {
				continue
			}
			if sideTeamID(game.SideA) == teamID || sideTeamID(game.SideB) == teamID {
				return game, true
			}
		}
		return Game{}, false
	}

	apply := func(current Side, edit PlayoffSideEdit) (Side, error) {
		if edit.TeamID == nil {
			return Side{}, nil
		}
		if current.TeamID != nil && *current.TeamID == *edit.TeamID {
			return current, nil
		}
		if _, ok := allowed[*edit.TeamID]; !ok {
			return Side{}, NewInvalidScheduleError("replacement team is not in the frozen qualifying field", nil)
		}
		if other, ok := activeElsewhere(*edit.TeamID); ok {
			return Side{}, NewInvalidScheduleError(
				fmt.Sprintf("replacement team is still active in playoff game %d", other.GameNo), nil)
		}
		return Side{TeamID: edit.TeamID}, nil
	}

	var err error
	updated.SideA, err = apply(stored.SideA, edits.SideA)
	if err != nil {
		return Game{}, err
	}
	updated.SideB, err = apply(stored.SideB, edits.SideB)
	if err != nil {
		return Game{}, err
	}

	if err := ValidatePlayoffSideOverride(stored, updated); err != nil {
		return Game{}, err
	}
	return updated, nil
}

func sideTeamID(side Side) uuid.UUID {
	if side.TeamID == nil {
		return uuid.Nil
	}
	return *side.TeamID
}

// targetSide builds the side state for a slot change: a fill records the
// feeder as provenance and carries the original seed, a clear empties the side.
func targetSide(feederID uuid.UUID, teamID *uuid.UUID, seed *int) Side {
	if teamID == nil {
		return Side{}
	}
	feeder := feederID
	return Side{TeamID: teamID, Seed: seed, AdvancedFrom: &feeder}
}

// TrimPlayoffSeeds converts the ranked qualifying order into the seeded field.
// fieldSize is the event's configured playoff field size; it must be within
// the supported range and available in ranked.
func TrimPlayoffSeeds(ranked []RankedTeam, fieldSize int) ([]uuid.UUID, error) {
	seeds := make([]uuid.UUID, len(ranked))
	for i, team := range ranked {
		seeds[i] = team.TeamID
	}

	if fieldSize < MinPlayoffTeams || fieldSize > MaxPlayoffTeams {
		return nil, NewInvalidScheduleError(
			fmt.Sprintf("playoff field size must be between %d and %d", MinPlayoffTeams, MaxPlayoffTeams), nil)
	}
	if fieldSize > len(seeds) {
		return nil, NewPlayoffFieldUnavailableError(
			fmt.Sprintf("Requested %d teams but only %d are qualified", fieldSize, len(seeds)), nil)
	}
	seeds = seeds[:fieldSize]
	if len(seeds) < MinPlayoffTeams {
		return nil, NewPlayoffFieldUnavailableError("Not enough qualified teams", nil)
	}
	return seeds, nil
}

// Champion returns the winner of a resolved final. The final is the PLAYOFF
// game with no onward edges and no loser-fed slot; an unresolved final reports
// false.
func Champion(bracket []Game) (uuid.UUID, bool) {
	for _, g := range bracket {
		if !IsFinal(g) {
			continue
		}
		return Winner(g)
	}
	return uuid.UUID{}, false
}

// ValidateBracket checks the structural invariants of a generated playoff
// graph: all games are PLAYOFF and valid, round/seq keys are unique, links are
// symmetric in both directions with matching slots and outcomes, every game
// outside the final and third-place game advances a winner, there is exactly
// one final, and at most one third-place game fed by two losing semifinalists.
// PlanBracketGeneration builds the complete bracket commit: trim the field,
// generate the graph, apply the display format, validate the graph, mint
// monotonic game numbers, and freeze the full ranked qualifying list plus the
// seeded field. It is pure; the adapter performs the reads and the atomic
// ReplaceBracket write.
func PlanBracketGeneration(eventID uuid.UUID, eventVersion int, rankedStanding []TeamStanding, ranked []RankedTeam, fieldSize, lastGameNo int, format *MatchFormat) (BracketSnapshot, []Game, int, error) {
	seeds, err := TrimPlayoffSeeds(ranked, fieldSize)
	if err != nil {
		return BracketSnapshot{}, nil, 0, err
	}
	bracket, err := GenerateSingleElimination(eventID, seeds)
	if err != nil {
		return BracketSnapshot{}, nil, 0, err
	}
	for i := range bracket {
		bracket[i].MatchFormat = format
	}
	if err := ValidateBracket(bracket); err != nil {
		return BracketSnapshot{}, nil, 0, err
	}

	next := lastGameNo + 1
	if next+len(bracket)-1 > MaxGameNo {
		return BracketSnapshot{}, nil, 0, NewInvalidScheduleError(
			fmt.Sprintf("No game numbers remain (max %d)", MaxGameNo), nil)
	}
	for i := range bracket {
		bracket[i].GameNo = next + i
	}
	lastGameNo = next + len(bracket) - 1

	snapshot := BracketSnapshot{
		EventID:    eventID,
		Version:    eventVersion + 1,
		Qualifying: rankedStanding,
		Seeds:      make([]BracketSeed, 0, len(seeds)),
	}
	for i, teamID := range seeds {
		snapshot.Seeds = append(snapshot.Seeds, BracketSeed{
			TeamID:         teamID,
			Seed:           i + 1,
			QualifyingRank: ranked[i].QualifyingRank,
		})
	}
	return snapshot, bracket, lastGameNo, nil
}

// ValidateBracketCommit checks the shape of an atomic bracket replacement:
// the snapshot belongs to this event and this committed version, the bracket
// is structurally valid, and every row belongs to the same event.
func ValidateBracketCommit(eventID uuid.UUID, expectedVersion int, snapshot BracketSnapshot, bracket []Game) error {
	if snapshot.EventID != eventID {
		return NewInvalidScheduleError("bracket snapshot event does not match the bracket event", nil)
	}
	if snapshot.Version != expectedVersion+1 {
		return NewInvalidScheduleError("bracket snapshot version must be the committed event version", nil)
	}
	if err := ValidateBracket(bracket); err != nil {
		return err
	}
	for _, game := range bracket {
		if game.EventID != eventID {
			return NewInvalidScheduleError("bracket game belongs to a different event", nil)
		}
		if err := game.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func ValidateBracket(games []Game) error {
	if len(games) == 0 {
		return NewInvalidScheduleError("bracket must contain at least one game", nil)
	}

	byID := make(map[uuid.UUID]int, len(games))
	positions := make(map[[2]int]struct{}, len(games))
	for i := range games {
		g := &games[i]
		if g.Phase != GamePhasePlayoff {
			return NewInvalidScheduleError(fmt.Sprintf("game %s is not PLAYOFF", g.ID), nil)
		}
		if _, exists := byID[g.ID]; exists {
			return NewInvalidScheduleError(fmt.Sprintf("duplicate game id %s", g.ID), nil)
		}
		byID[g.ID] = i
		key := [2]int{g.Round, g.Seq}
		if _, exists := positions[key]; exists {
			return NewInvalidScheduleError(fmt.Sprintf("duplicate round/seq %d/%d", g.Round, g.Seq), nil)
		}
		positions[key] = struct{}{}

		// Draft games carry GameNo 0 until the caller assigns it; stamp a
		// provisional number so structural validation is not blocked on that.
		draft := *g
		if draft.GameNo == 0 {
			draft.GameNo = 1
		}
		if err := draft.Validate(); err != nil {
			return NewInvalidScheduleError(fmt.Sprintf("game %s fails validation: %v", g.ID, err), err)
		}
	}

	finals := 0
	thirds := 0
	var finalGame, thirdGame *Game
	for i := range games {
		g := &games[i]

		for _, prev := range []struct {
			id      *uuid.UUID
			slot    GameSlot
			outcome GameFeedOutcome
			label   string
		}{
			{g.PrevAID, GameSlotA, g.PrevAOutcome, "A"},
			{g.PrevBID, GameSlotB, g.PrevBOutcome, "B"},
		} {
			if prev.id == nil {
				continue
			}
			if *prev.id == g.ID {
				return NewInvalidScheduleError(fmt.Sprintf("game %s feeds itself", g.ID), nil)
			}
			feederIdx, exists := byID[*prev.id]
			if !exists {
				return NewInvalidScheduleError(fmt.Sprintf("game %s prev %s feeder %s does not exist", g.ID, prev.label, *prev.id), nil)
			}
			feeder := &games[feederIdx]
			switch prev.outcome.OrWinner() {
			case GameFeedWinner:
				if g.Round != feeder.Round+1 {
					return NewInvalidScheduleError(fmt.Sprintf("game %s winner feeder %s is not from the previous round", g.ID, feeder.ID), nil)
				}
				if feeder.NextGameID == nil || *feeder.NextGameID != g.ID {
					return NewInvalidScheduleError(fmt.Sprintf("game %s prev %s winner link not mirrored by feeder %s", g.ID, prev.label, feeder.ID), nil)
				}
				if feeder.NextGameSlot == nil || *feeder.NextGameSlot != prev.slot {
					return NewInvalidScheduleError(fmt.Sprintf("game %s prev %s winner slot does not match feeder %s", g.ID, prev.label, feeder.ID), nil)
				}
			case GameFeedLoser:
				if g.Round != feeder.Round+2 {
					return NewInvalidScheduleError(fmt.Sprintf("game %s loser feeder %s must be two rounds back", g.ID, feeder.ID), nil)
				}
				if feeder.LoserNextGameID == nil || *feeder.LoserNextGameID != g.ID {
					return NewInvalidScheduleError(fmt.Sprintf("game %s prev %s loser link not mirrored by feeder %s", g.ID, prev.label, feeder.ID), nil)
				}
				if feeder.LoserNextGameSlot == nil || *feeder.LoserNextGameSlot != prev.slot {
					return NewInvalidScheduleError(fmt.Sprintf("game %s prev %s loser slot does not match feeder %s", g.ID, prev.label, feeder.ID), nil)
				}
			}
		}

		if g.NextGameID != nil {
			if *g.NextGameID == g.ID {
				return NewInvalidScheduleError(fmt.Sprintf("game %s feeds itself", g.ID), nil)
			}
			if g.NextGameSlot == nil || !g.NextGameSlot.Valid() {
				return NewInvalidScheduleError(fmt.Sprintf("game %s has an invalid next slot", g.ID), nil)
			}
			targetIdx, exists := byID[*g.NextGameID]
			if !exists {
				return NewInvalidScheduleError(fmt.Sprintf("game %s next game %s does not exist", g.ID, *g.NextGameID), nil)
			}
			if !targetHasPrev(&games[targetIdx], g.ID, *g.NextGameSlot, GameFeedWinner) {
				return NewInvalidScheduleError(fmt.Sprintf("game %s next link is not mirrored by %s", g.ID, *g.NextGameID), nil)
			}
		}
		if g.LoserNextGameID != nil {
			if *g.LoserNextGameID == g.ID {
				return NewInvalidScheduleError(fmt.Sprintf("game %s feeds itself", g.ID), nil)
			}
			if g.LoserNextGameSlot == nil || !g.LoserNextGameSlot.Valid() {
				return NewInvalidScheduleError(fmt.Sprintf("game %s has an invalid loser next slot", g.ID), nil)
			}
			targetIdx, exists := byID[*g.LoserNextGameID]
			if !exists {
				return NewInvalidScheduleError(fmt.Sprintf("game %s loser next game %s does not exist", g.ID, *g.LoserNextGameID), nil)
			}
			if !targetHasPrev(&games[targetIdx], g.ID, *g.LoserNextGameSlot, GameFeedLoser) {
				return NewInvalidScheduleError(fmt.Sprintf("game %s loser next link is not mirrored by %s", g.ID, *g.LoserNextGameID), nil)
			}
		}

		loserA := g.PrevAOutcome == GameFeedLoser
		loserB := g.PrevBOutcome == GameFeedLoser
		if loserA != loserB {
			return NewInvalidScheduleError(fmt.Sprintf("game %s has a one-sided loser feed", g.ID), nil)
		}
		if loserA && loserB && (g.NextGameID != nil || g.LoserNextGameID != nil) {
			return NewInvalidScheduleError(fmt.Sprintf("third-place game %s must not advance anyone", g.ID), nil)
		}

		switch {
		case IsFinal(*g):
			finals++
			finalGame = g
		case thirdPlaceGame(*g):
			thirds++
			thirdGame = g
		default:
			if g.NextGameID == nil {
				return NewInvalidScheduleError(fmt.Sprintf("non-final game %s has no winner edge", g.ID), nil)
			}
		}
	}

	if finals != 1 {
		return NewInvalidScheduleError(fmt.Sprintf("bracket must have exactly one final, got %d", finals), nil)
	}
	if finalGame.Seq != 1 {
		return NewInvalidScheduleError(fmt.Sprintf("final %s must be seq 1, got %d", finalGame.ID, finalGame.Seq), nil)
	}
	if thirds > 1 {
		return NewInvalidScheduleError(fmt.Sprintf("bracket must have at most one third-place game, got %d", thirds), nil)
	}
	if thirdGame != nil {
		if thirdGame.Seq != 1 {
			return NewInvalidScheduleError(fmt.Sprintf("third-place game %s must be seq 1, got %d", thirdGame.ID, thirdGame.Seq), nil)
		}
		if thirdGame.Round != finalGame.Round+1 {
			return NewInvalidScheduleError(fmt.Sprintf("third-place game %s must follow the final round", thirdGame.ID), nil)
		}
	}

	// Reachability: following prev links backwards from the final must reach
	// every championship game exactly once. The third-place game is an
	// intentional second root (no onward edge into the final), so it starts
	// its own walk; a disconnected cycle therefore leaves games unvisited.
	if err := validateBracketReachability(games, finalGame, thirdGame); err != nil {
		return err
	}
	return nil
}

// validateBracketReachability walks prev links from the final and, when
// present, the third-place game. Every game must be visited exactly once.
func validateBracketReachability(games []Game, final, third *Game) error {
	byID := make(map[uuid.UUID]Game, len(games))
	for _, g := range games {
		byID[g.ID] = g
	}

	visited := make(map[uuid.UUID]bool, len(games))
	queue := []uuid.UUID{final.ID}
	if third != nil {
		queue = append(queue, third.ID)
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if visited[id] {
			// The third-place game shares its semifinal feeders with the
			// final, so shared ancestry is expected; count each game once.
			continue
		}
		visited[id] = true
		g, ok := byID[id]
		if !ok {
			return NewInvalidScheduleError(fmt.Sprintf("game %s does not exist", id), nil)
		}
		for _, prev := range []*uuid.UUID{g.PrevAID, g.PrevBID} {
			if prev != nil {
				queue = append(queue, *prev)
			}
		}
	}
	if len(visited) != len(games) {
		return NewInvalidScheduleError(fmt.Sprintf("bracket has %d games but only %d are reachable from the final", len(games), len(visited)), nil)
	}
	return nil
}

// IsFinal reports whether g is the championship final: a PLAYOFF game with no
// onward winner or loser edge and no loser-fed slot.
func IsFinal(g Game) bool {
	return g.Phase == GamePhasePlayoff &&
		g.NextGameID == nil && g.NextGameSlot == nil &&
		g.LoserNextGameID == nil && g.LoserNextGameSlot == nil &&
		g.PrevAOutcome != GameFeedLoser && g.PrevBOutcome != GameFeedLoser
}

func thirdPlaceGame(g Game) bool {
	return g.Phase == GamePhasePlayoff &&
		g.PrevAOutcome == GameFeedLoser && g.PrevBOutcome == GameFeedLoser
}

func targetHasPrev(target *Game, feederID uuid.UUID, slot GameSlot, outcome GameFeedOutcome) bool {
	var prevID *uuid.UUID
	var prevOutcome GameFeedOutcome
	switch slot {
	case GameSlotA:
		prevID, prevOutcome = target.PrevAID, target.PrevAOutcome
	case GameSlotB:
		prevID, prevOutcome = target.PrevBID, target.PrevBOutcome
	default:
		return false
	}
	return prevID != nil && *prevID == feederID && prevOutcome.OrWinner() == outcome
}

func sideTeam(side Side) (uuid.UUID, bool) {
	if !side.Real() {
		return uuid.UUID{}, false
	}
	return *side.TeamID, true
}

// realTeams returns the real participating teams on a game's two sides.
func realTeams(g Game) []uuid.UUID {
	var teams []uuid.UUID
	for _, side := range []Side{g.SideA, g.SideB} {
		if side.Real() {
			teams = append(teams, *side.TeamID)
		}
	}
	return teams
}

// orderedByRank sorts a copy of teams by ascending qualifying rank.
func orderedByRank(teams []uuid.UUID, rankOf map[uuid.UUID]int) []uuid.UUID {
	out := append([]uuid.UUID(nil), teams...)
	sort.Slice(out, func(i, j int) bool {
		return rankedBefore(out[i], out[j], rankOf)
	})
	return out
}

// RankedTeam is one team's qualifying position feeding placement ties.
type RankedTeam struct {
	TeamID         uuid.UUID
	QualifyingRank int // 1-based; 0 = not ranked (treated as last)
}

// BracketSeed freezes one bracket participant's seed and qualifying rank.
type BracketSeed struct {
	TeamID         uuid.UUID
	Seed           int
	QualifyingRank int
}

// BracketSnapshot freezes every competitive input to a bracket commit: the
// complete ranked qualifying order (including names and stats) and the seeded
// field. Placement after generation reads these ranks, never live standings or
// current team names.
type BracketSnapshot struct {
	EventID    uuid.UUID
	Version    int
	Qualifying []TeamStanding
	Seeds      []BracketSeed
}

// TeamPlacement is one team's bracket-adjusted final placement.
type TeamPlacement struct {
	TeamID    uuid.UUID
	Placement int // 1-based final placement
}

// PlayoffResolved reports whether a single playoff game's status settles the
// bracket. CANCELLED is deliberately excluded: a cancelled bracket game can
// never produce a placement, so finalize and placement must refuse it, unlike
// a qualifying game where CANCELLED is a settled outcome (RFC-0002 §5).
func PlayoffResolved(s GameStatus) bool {
	switch s {
	case GameStatusCompleted, GameStatusForfeit, GameStatusDoubleForfeit, GameStatusBye:
		return true
	default:
		return false
	}
}

// BracketResolved reports whether every bracket game is settled for placement:
// COMPLETED, FORFEIT, DOUBLE_FORFEIT, or BYE. CANCELLED and
// SCHEDULED/IN_PROGRESS are not resolved for a bracket. Finalize must use this
// predicate, not GameStatus.Resolved(): a cancelled playoff game has no winner
// and cannot feed placement.
func BracketResolved(bracket []Game) bool {
	for _, g := range bracket {
		if !PlayoffResolved(g.Status) {
			return false
		}
	}
	return true
}

// ComputePlacement derives the bracket-adjusted final placement (RFC-0003 §6)
// from a fully resolved single-elimination bracket plus the full qualifying
// rank list. It is THE placement authority: champion 1st, runner-up 2nd, the
// 3rd-place game decides 3rd/4th, then teams eliminated in successively
// earlier rounds ordered by qualifying rank within each round, then every
// qualified team that never won a playoff game (round-1 losers and qualified
// teams that missed the bracket) ordered by qualifying rank.
//
// The result is returned in placement order. A qualifying rank of 0 is
// unranked and sorts last; equal ranks fall back to team ID for determinism.
func ComputePlacement(bracket []Game, qualifying []RankedTeam) ([]TeamPlacement, error) {
	if err := ValidateBracket(bracket); err != nil {
		return nil, err
	}
	if !BracketResolved(bracket) {
		for _, g := range bracket {
			switch g.Status {
			case GameStatusCompleted, GameStatusForfeit, GameStatusDoubleForfeit, GameStatusBye:
			default:
				return nil, NewInvalidScheduleError(fmt.Sprintf("cannot compute placement while game %s is %s", g.ID, g.Status), nil)
			}
		}
	}

	rankOf := make(map[uuid.UUID]int, len(qualifying))
	for _, team := range qualifying {
		if _, exists := rankOf[team.TeamID]; exists {
			return nil, NewInvalidScheduleError(fmt.Sprintf("duplicate qualifying team %s", team.TeamID), nil)
		}
		rankOf[team.TeamID] = team.QualifyingRank
	}
	for _, g := range bracket {
		for _, side := range []Side{g.SideA, g.SideB} {
			if !side.Real() {
				continue
			}
			if _, exists := rankOf[*side.TeamID]; !exists {
				return nil, NewInvalidScheduleError(fmt.Sprintf("bracket game %s references unqualified team %s", g.ID, *side.TeamID), nil)
			}
		}
	}

	var final, third *Game
	championshipRound := 0
	for i := range bracket {
		g := &bracket[i]
		if thirdPlaceGame(*g) {
			third = g
			continue
		}
		if IsFinal(*g) {
			final = g
		}
		if g.Round > championshipRound {
			championshipRound = g.Round
		}
	}
	// ValidateBracket guarantees exactly one final; this is a defensive guard.
	if final == nil {
		return nil, NewInvalidScheduleError("bracket has no final", nil)
	}

	assigned := make(map[uuid.UUID]int, len(qualifying))
	ordered := make([]TeamPlacement, 0, len(qualifying))
	assign := func(team uuid.UUID) error {
		if _, exists := assigned[team]; exists {
			return NewInvalidScheduleError(fmt.Sprintf("team %s assigned more than one placement", team), nil)
		}
		placement := len(ordered) + 1
		assigned[team] = placement
		ordered = append(ordered, TeamPlacement{TeamID: team, Placement: placement})
		return nil
	}

	if final.Status == GameStatusDoubleForfeit {
		// A double-forfeited final has no champion: both finalists take
		// 1st/2nd ordered by qualifying rank.
		finalists := orderedByRank(realTeams(*final), rankOf)
		if len(finalists) != 2 {
			return nil, NewInvalidScheduleError("double-forfeited final must name two finalists", nil)
		}
		if err := assign(finalists[0]); err != nil {
			return nil, err
		}
		if err := assign(finalists[1]); err != nil {
			return nil, err
		}
	} else {
		champion, ok := Winner(*final)
		if !ok {
			return nil, NewInvalidScheduleError("bracket final has no winner", nil)
		}
		runnerUp, ok := Loser(*final)
		if !ok {
			return nil, NewInvalidScheduleError("bracket final has no runner-up", nil)
		}
		if err := assign(champion); err != nil {
			return nil, err
		}
		if err := assign(runnerUp); err != nil {
			return nil, err
		}
	}

	if third != nil {
		if third.Status == GameStatusDoubleForfeit {
			// A double-forfeited third-place game places both participants
			// 3rd/4th by qualifying rank.
			participants := orderedByRank(realTeams(*third), rankOf)
			if len(participants) != 2 {
				return nil, NewInvalidScheduleError("double-forfeited third-place game must name two teams", nil)
			}
			if err := assign(participants[0]); err != nil {
				return nil, err
			}
			if err := assign(participants[1]); err != nil {
				return nil, err
			}
		} else {
			thirdWinner, ok := Winner(*third)
			if !ok {
				return nil, NewInvalidScheduleError("third-place game has no winner", nil)
			}
			fourth, ok := Loser(*third)
			if !ok {
				return nil, NewInvalidScheduleError("third-place game has no loser", nil)
			}
			if err := assign(thirdWinner); err != nil {
				return nil, err
			}
			if err := assign(fourth); err != nil {
				return nil, err
			}
		}
	} else {
		// N=3 has no third-place game: the loser of the one real semifinal is
		// third (the other semifinal is the top seed's BYE row).
		if championshipRound < 2 {
			return nil, NewInvalidScheduleError("cannot determine third place without a semifinal round", nil)
		}
		var semifinalGames []Game
		for _, g := range bracket {
			if g.Round == championshipRound-1 && g.Status != GameStatusBye {
				semifinalGames = append(semifinalGames, g)
			}
		}
		if len(semifinalGames) != 1 {
			return nil, NewInvalidScheduleError(fmt.Sprintf("expected exactly one real semifinal without a third-place game, got %d", len(semifinalGames)), nil)
		}
		realSemi := semifinalGames[0]
		if realSemi.Status == GameStatusDoubleForfeit {
			// Both semifinalists forfeited: the better-ranked is third and
			// the other falls through to the never-won group.
			participants := orderedByRank(realTeams(realSemi), rankOf)
			if len(participants) != 2 {
				return nil, NewInvalidScheduleError("double-forfeited semifinal must name two teams", nil)
			}
			if err := assign(participants[0]); err != nil {
				return nil, err
			}
		} else {
			thirdPlace, ok := Loser(realSemi)
			if !ok {
				return nil, NewInvalidScheduleError("semifinal has no loser for third place", nil)
			}
			if err := assign(thirdPlace); err != nil {
				return nil, err
			}
		}
	}

	// Eliminations by round. Semifinal and final losers (and third-place
	// participants) are already placed above, and round-one losers form the
	// never-won group below, so only rounds >= 2 create depth groups here.
	eliminatedByRound := map[int][]uuid.UUID{}
	eliminated := map[uuid.UUID]struct{}{}
	for _, g := range bracket {
		if g.Status == GameStatusBye || thirdPlaceGame(g) || IsFinal(g) {
			continue
		}
		var losers []uuid.UUID
		switch g.Status {
		case GameStatusCompleted, GameStatusForfeit:
			if loser, ok := Loser(g); ok {
				losers = append(losers, loser)
			}
		case GameStatusDoubleForfeit:
			if g.SideA.Real() {
				losers = append(losers, *g.SideA.TeamID)
			}
			if g.SideB.Real() {
				losers = append(losers, *g.SideB.TeamID)
			}
		}
		for _, team := range losers {
			if _, placed := assigned[team]; placed {
				continue
			}
			if _, seen := eliminated[team]; seen {
				continue
			}
			eliminated[team] = struct{}{}
			if g.Round >= 2 {
				eliminatedByRound[g.Round] = append(eliminatedByRound[g.Round], team)
			}
		}
	}

	rounds := make([]int, 0, len(eliminatedByRound))
	for round := range eliminatedByRound {
		rounds = append(rounds, round)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(rounds)))
	byRank := func(teams []uuid.UUID) {
		sort.Slice(teams, func(i, j int) bool {
			return rankedBefore(teams[i], teams[j], rankOf)
		})
	}
	for _, round := range rounds {
		teams := eliminatedByRound[round]
		byRank(teams)
		for _, team := range teams {
			if err := assign(team); err != nil {
				return nil, err
			}
		}
	}

	// Never-won group last: every qualified team still unplaced, i.e. round-one
	// losers and teams that never appeared in the bracket, by qualifying rank.
	wins := playoffWins(bracket)
	neverWon := make([]uuid.UUID, 0, len(qualifying))
	for _, team := range qualifying {
		if _, placed := assigned[team.TeamID]; placed {
			continue
		}
		if wins[team.TeamID] {
			return nil, NewInvalidScheduleError(fmt.Sprintf("team %s won a playoff game but has no placement", team.TeamID), nil)
		}
		neverWon = append(neverWon, team.TeamID)
	}
	byRank(neverWon)
	for _, team := range neverWon {
		if err := assign(team); err != nil {
			return nil, err
		}
	}

	if len(ordered) != len(qualifying) {
		return nil, NewInvalidScheduleError(fmt.Sprintf("placement covers %d teams, qualifying list has %d", len(ordered), len(qualifying)), nil)
	}
	return ordered, nil
}

func playoffWins(bracket []Game) map[uuid.UUID]bool {
	wins := map[uuid.UUID]bool{}
	for _, g := range bracket {
		if g.Status != GameStatusCompleted && g.Status != GameStatusForfeit {
			continue
		}
		if winner, ok := Winner(g); ok {
			wins[winner] = true
		}
	}
	return wins
}

func rankedBefore(a, b uuid.UUID, rankOf map[uuid.UUID]int) bool {
	ra, rb := rankOf[a], rankOf[b]
	switch {
	case ra == 0 && rb == 0:
		return a.String() < b.String()
	case ra == 0:
		return false
	case rb == 0:
		return true
	case ra != rb:
		return ra < rb
	default:
		return a.String() < b.String()
	}
}
