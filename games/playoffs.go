package games

import (
	"fmt"
	"math/bits"
	"sort"

	"github.com/google/uuid"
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
// GameNo 0 (the storage layer mints it).
func GenerateSingleElimination(eventID uuid.UUID, seeds []uuid.UUID) ([]Game, error) {
	if len(seeds) < 3 {
		return nil, NewInvalidScheduleError("playoff field must have at least 3 seeds", nil)
	}
	if err := checkField(seeds, 16); err != nil {
		return nil, err
	}

	rounds := bits.Len(uint(len(seeds) - 1))
	size := 1 << rounds

	entries := make([]playoffEntry, size)
	for i := range entries {
		if i < len(seeds) {
			entries[i] = playoffEntry{teamID: seeds[i]}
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
				if team, ok := Winner(*prevA); ok {
					consumer.SideA = Side{TeamID: &team}
				}
			}
			if prevB.Status == GameStatusBye {
				if team, ok := Winner(*prevB); ok {
					consumer.SideB = Side{TeamID: &team}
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
}

func (e playoffEntry) side() Side {
	if e.bye {
		return Side{IsBye: true}
	}
	id := e.teamID
	return Side{TeamID: &id}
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

// Advancement is one slot fill produced by resolving a game: the target game
// and side plus the team that advances into it.
type Advancement struct {
	TargetID uuid.UUID
	Slot     GameSlot
	TeamID   uuid.UUID
}

// Winner returns the team that won a resolved game. COMPLETED picks the higher
// score, FORFEIT picks the side that did not forfeit, and BYE returns the real
// side. A draw (which v1 play forbids but Validate permits) falls back to side
// B deterministically; Loser is its complement. Everything else, including
// IN_PROGRESS and BYE's bye side, has no winner.
func Winner(g Game) (uuid.UUID, bool) {
	switch g.Status {
	case GameStatusCompleted:
		if g.ScoreA == nil || g.ScoreB == nil {
			return uuid.UUID{}, false
		}
		if *g.ScoreA > *g.ScoreB {
			return sideTeam(g.SideA)
		}
		return sideTeam(g.SideB)
	case GameStatusForfeit:
		if g.ForfeitSide == nil {
			return uuid.UUID{}, false
		}
		if *g.ForfeitSide == GameSlotA {
			return sideTeam(g.SideB)
		}
		if *g.ForfeitSide == GameSlotB {
			return sideTeam(g.SideA)
		}
		return uuid.UUID{}, false
	case GameStatusBye:
		if g.SideA.Real() {
			return *g.SideA.TeamID, true
		}
		return sideTeam(g.SideB)
	default:
		return uuid.UUID{}, false
	}
}

// Loser returns the team that lost a resolved game. COMPLETED picks the lower
// score (the complement of Winner on a draw), FORFEIT picks the forfeiting
// side, and everything else has no loser.
func Loser(g Game) (uuid.UUID, bool) {
	switch g.Status {
	case GameStatusCompleted:
		if g.ScoreA == nil || g.ScoreB == nil {
			return uuid.UUID{}, false
		}
		if *g.ScoreA < *g.ScoreB {
			return sideTeam(g.SideA)
		}
		if *g.ScoreB < *g.ScoreA {
			return sideTeam(g.SideB)
		}
		// Draw: Winner picked B, so the loser is A.
		return sideTeam(g.SideA)
	case GameStatusForfeit:
		if g.ForfeitSide == nil {
			return uuid.UUID{}, false
		}
		if *g.ForfeitSide == GameSlotA {
			return sideTeam(g.SideA)
		}
		if *g.ForfeitSide == GameSlotB {
			return sideTeam(g.SideB)
		}
		return uuid.UUID{}, false
	default:
		return uuid.UUID{}, false
	}
}

// Advancements returns the slot fills produced by a game's result: the winner
// into the winner path and, when set, the loser into the loser path. Only
// COMPLETED and FORFEIT advance; IN_PROGRESS, BYE, DOUBLE_FORFEIT, CANCELLED,
// and SCHEDULED never do.
func Advancements(g Game) []Advancement {
	switch g.Status {
	case GameStatusCompleted, GameStatusForfeit:
	default:
		return nil
	}

	var fills []Advancement
	if winner, ok := Winner(g); ok && g.NextGameID != nil && g.NextGameSlot != nil {
		fills = append(fills, Advancement{
			TargetID: *g.NextGameID,
			Slot:     *g.NextGameSlot,
			TeamID:   winner,
		})
	}
	if loser, ok := Loser(g); ok && g.LoserNextGameID != nil && g.LoserNextGameSlot != nil {
		fills = append(fills, Advancement{
			TargetID: *g.LoserNextGameID,
			Slot:     *g.LoserNextGameSlot,
			TeamID:   loser,
		})
	}
	return fills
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

		// Draft games carry GameNo 0 until the storage layer mints it; stamp a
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
			feederIdx, exists := byID[*prev.id]
			if !exists {
				return NewInvalidScheduleError(fmt.Sprintf("game %s prev %s feeder %s does not exist", g.ID, prev.label, *prev.id), nil)
			}
			feeder := &games[feederIdx]
			switch prev.outcome.OrWinner() {
			case GameFeedWinner:
				if feeder.NextGameID == nil || *feeder.NextGameID != g.ID {
					return NewInvalidScheduleError(fmt.Sprintf("game %s prev %s winner link not mirrored by feeder %s", g.ID, prev.label, feeder.ID), nil)
				}
				if feeder.NextGameSlot == nil || *feeder.NextGameSlot != prev.slot {
					return NewInvalidScheduleError(fmt.Sprintf("game %s prev %s winner slot does not match feeder %s", g.ID, prev.label, feeder.ID), nil)
				}
			case GameFeedLoser:
				if feeder.LoserNextGameID == nil || *feeder.LoserNextGameID != g.ID {
					return NewInvalidScheduleError(fmt.Sprintf("game %s prev %s loser link not mirrored by feeder %s", g.ID, prev.label, feeder.ID), nil)
				}
				if feeder.LoserNextGameSlot == nil || *feeder.LoserNextGameSlot != prev.slot {
					return NewInvalidScheduleError(fmt.Sprintf("game %s prev %s loser slot does not match feeder %s", g.ID, prev.label, feeder.ID), nil)
				}
			}
		}

		if g.NextGameID != nil {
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
		case thirdPlaceGame(*g):
			thirds++
		default:
			if g.NextGameID == nil {
				return NewInvalidScheduleError(fmt.Sprintf("non-final game %s has no winner edge", g.ID), nil)
			}
		}
	}

	if finals != 1 {
		return NewInvalidScheduleError(fmt.Sprintf("bracket must have exactly one final, got %d", finals), nil)
	}
	if thirds > 1 {
		return NewInvalidScheduleError(fmt.Sprintf("bracket must have at most one third-place game, got %d", thirds), nil)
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

// RankedTeam is one team's qualifying position feeding placement ties.
type RankedTeam struct {
	TeamID         uuid.UUID
	QualifyingRank int // 1-based; 0 = not ranked (treated as last)
}

// TeamPlacement is one team's bracket-adjusted final placement.
type TeamPlacement struct {
	TeamID    uuid.UUID
	Placement int // 1-based final placement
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
	for _, g := range bracket {
		switch g.Status {
		case GameStatusCompleted, GameStatusForfeit, GameStatusDoubleForfeit, GameStatusBye:
		default:
			return nil, NewInvalidScheduleError(fmt.Sprintf("cannot compute placement while game %s is %s", g.ID, g.Status), nil)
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

	if third != nil {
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
		thirdPlace, ok := Loser(semifinalGames[0])
		if !ok {
			return nil, NewInvalidScheduleError("semifinal has no loser for third place", nil)
		}
		if err := assign(thirdPlace); err != nil {
			return nil, err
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
