package games

import (
	"context"
	"fmt"
	"sort"

	"github.com/google/uuid"
)

// QualifyingFormat is the core schedule-format choice. The API enum maps onto
// these values; keeping the policy in games avoids importing generated
// transport types into the domain.
type QualifyingFormat string

const (
	QualifyingRoundRobin QualifyingFormat = "ROUND_ROBIN"
	QualifyingSwiss      QualifyingFormat = "SWISS"
)

// QualifyingGenerationRequest is the already-validated format policy for one
// generation. Round is Swiss-only; Mirror is round-robin-only.
type QualifyingGenerationRequest struct {
	Format  QualifyingFormat
	Mirror  bool
	Round   *int
	Replace bool
}

// GeneratedQualifyingSchedule is the fully validated next active revision:
// the complete set of QUALIFYING rows that will be staged under the new
// revision, including preserved results and carried Swiss rounds.
type GeneratedQualifyingSchedule struct {
	Games []Game
}

// Validate checks the format-specific request policy before any I/O. The API
// calls it before fetching names so a bad request is a 400, not a failed read.
func (r QualifyingGenerationRequest) Validate() error {
	switch r.Format {
	case QualifyingRoundRobin:
		if r.Round != nil {
			return NewInvalidScheduleError("round applies to Swiss only", nil)
		}
	case QualifyingSwiss:
		if r.Mirror {
			return NewInvalidScheduleError("mirror applies to round robin only", nil)
		}
	default:
		return NewInvalidScheduleError("unknown format", nil)
	}
	return nil
}

// PlanQualifyingGeneration is the pure schedule-generation use case. It owns
// the competitive policy (preserve recorded results, refuse live replacement,
// carry prior Swiss rounds, mint game numbers) and returns the complete target
// revision. The adapter only performs reads, begin/stage/commit, and response
// shaping.
func PlanQualifyingGeneration(ctx context.Context, eventID uuid.UUID, req QualifyingGenerationRequest, existing []Game, confirmed []uuid.UUID, names map[string]string, next int, order TiebreakOrder, format *MatchFormat) (GeneratedQualifyingSchedule, error) {
	if err := req.Validate(); err != nil {
		return GeneratedQualifyingSchedule{}, err
	}
	switch req.Format {
	case QualifyingRoundRobin:
		return buildRoundRobin(eventID, req, existing, confirmed, next, format)
	case QualifyingSwiss:
		return buildSwiss(ctx, eventID, req, existing, confirmed, names, next, order, format)
	default:
		return GeneratedQualifyingSchedule{}, NewInvalidScheduleError("unknown format", nil)
	}
}

// buildRoundRobin regenerates the whole qualifying schedule. Recorded results
// are never dropped: a generated game whose slot holds the same pairing is
// preserved as-is, and the preserved row is staged into the new revision. A
// different pairing at that slot means the regenerated field disagrees with
// what was played, so the request is refused.
func buildRoundRobin(eventID uuid.UUID, req QualifyingGenerationRequest, existing []Game, confirmed []uuid.UUID, next int, format *MatchFormat) (GeneratedQualifyingSchedule, error) {
	if len(existing) > 0 && !req.Replace {
		return GeneratedQualifyingSchedule{}, NewGenerationConflictError("games already exist; pass replace to regenerate")
	}
	if req.Replace {
		if err := rejectLiveQualifyingGames(existing, nil); err != nil {
			return GeneratedQualifyingSchedule{}, err
		}
	}

	generated, err := GenerateRoundRobin(eventID, confirmed, req.Mirror)
	if err != nil {
		return GeneratedQualifyingSchedule{}, err
	}
	generated, preserved, err := preserveRecordedResults(generated, existing, nil)
	if err != nil {
		return GeneratedQualifyingSchedule{}, err
	}
	minted, err := mintGameNos(generated, next)
	if err != nil {
		return GeneratedQualifyingSchedule{}, err
	}
	applyMatchFormat(minted, format)

	target := make([]Game, 0, len(minted)+len(preserved))
	target = append(target, minted...)
	target = append(target, preserved...)
	return GeneratedQualifyingSchedule{Games: target}, nil
}

func buildSwiss(ctx context.Context, eventID uuid.UUID, req QualifyingGenerationRequest, existing []Game, confirmed []uuid.UUID, names map[string]string, next int, order TiebreakOrder, format *MatchFormat) (GeneratedQualifyingSchedule, error) {
	max := maxRound(existing)
	round := max + 1
	if req.Round != nil {
		round = *req.Round
	}
	if req.Replace {
		if err := rejectLiveQualifyingGames(existing, &round); err != nil {
			return GeneratedQualifyingSchedule{}, err
		}
	}

	prior := qualifyingGames(existing)
	if req.Replace {
		prior = qualifyingGamesWithoutRound(existing, round)
	} else if req.Round != nil && round != max+1 {
		if round <= max {
			return GeneratedQualifyingSchedule{}, NewGenerationConflictError("Swiss round already generated")
		}
		return GeneratedQualifyingSchedule{}, NewGenerationConflictError(
			fmt.Sprintf("Swiss rounds must be generated in order; next round is %d", max+1))
	}

	generated, err := GenerateSwissRound(ctx, eventID, confirmed, names, prior, round, order)
	if err != nil {
		return GeneratedQualifyingSchedule{}, err
	}
	// Recorded results in the regenerated round are part of the round, not
	// input to its pairing (only prior rounds feed standings): keep a result
	// whose slot still holds the same pairing, refuse a mismatch, and carry
	// any recorded result at a non-generated slot in this round forward.
	generated, preserved, err := preserveRecordedResults(generated, existing, &round)
	if err != nil {
		return GeneratedQualifyingSchedule{}, err
	}
	minted, err := mintGameNos(generated, next)
	if err != nil {
		return GeneratedQualifyingSchedule{}, err
	}
	applyMatchFormat(minted, format)

	target := make([]Game, 0, len(prior)+len(minted)+len(preserved))
	target = append(target, prior...)
	target = append(target, minted...)
	target = append(target, preserved...)
	return GeneratedQualifyingSchedule{Games: target}, nil
}

// rejectLiveQualifyingGames is the regeneration preflight: a replace must not
// supersede the active revision while a game is being played. A nil round
// scans every QUALIFYING game (round robin); a round limits the scan to that
// Swiss round.
func rejectLiveQualifyingGames(existing []Game, round *int) error {
	for _, g := range existing {
		if g.Phase != GamePhaseQualifying {
			continue
		}
		if round != nil && g.Round != *round {
			continue
		}
		if g.Status == GameStatusInProgress {
			return NewGenerationConflictError(
				fmt.Sprintf("Game %d is still live; finish or retract it before regenerating", g.GameNo))
		}
	}
	return nil
}

func qualifyingGamesWithoutRound(existing []Game, round int) []Game {
	out := make([]Game, 0, len(existing))
	for _, g := range existing {
		if g.Phase == GamePhaseQualifying && g.Round != round {
			out = append(out, g)
		}
	}
	return out
}

// preserveRecordedResults splits a generated schedule around recorded results.
// A generated game whose (round, seq) slot holds a result with the same
// pairing is dropped from the generated set and returned in preserved. A
// different pairing at the same slot means the regenerated schedule disagrees
// with what was actually played, so the request is refused before any staging.
// Every recorded result in scope is preserved exactly once: results at slots
// the generator did not produce are carried forward too. A non-nil round
// limits the scope to one Swiss round, because other rounds are already
// carried by the target's prior games.
func preserveRecordedResults(generated, existing []Game, round *int) (remaining, preserved []Game, err error) {
	type slot struct{ round, seq int }
	results := map[slot]Game{}
	for _, g := range existing {
		if g.Phase != GamePhaseQualifying || !isResultStatus(g.Status) {
			continue
		}
		if round != nil && g.Round != *round {
			continue
		}
		key := slot{g.Round, g.Seq}
		if _, exists := results[key]; exists {
			return nil, nil, NewGenerationConflictError(fmt.Sprintf(
				"Two recorded results occupy round %d position %d; resolve the duplicate before regenerating",
				g.Round, g.Seq,
			))
		}
		results[key] = g
	}
	if len(results) == 0 {
		return generated, nil, nil
	}

	matched := make(map[slot]bool, len(results))
	out := make([]Game, 0, len(generated))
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
		return nil, nil, NewGenerationConflictError(fmt.Sprintf(
			"A recorded result occupies round %d position %d with a different pairing; retract that result via the result endpoint before regenerating",
			g.Round, g.Seq,
		))
	}

	unmatched := make([]Game, 0, len(results))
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
	// pairing the remaining generated rows already schedule.
	for _, result := range unmatched {
		for _, g := range out {
			if samePairing(g, result) {
				return nil, nil, NewGenerationConflictError(fmt.Sprintf(
					"A recorded result at round %d position %d pairs the same teams as a generated game; retract that result before regenerating",
					result.Round, result.Seq,
				))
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

func samePairing(a, b Game) bool {
	if !a.SideA.Real() || !a.SideB.Real() || !b.SideA.Real() || !b.SideB.Real() {
		return false
	}
	return UnorderedPairKey(*a.SideA.TeamID, *a.SideB.TeamID) == UnorderedPairKey(*b.SideA.TeamID, *b.SideB.TeamID)
}

// UnorderedPairKey identifies a pairing without home/away order.
func UnorderedPairKey(a, b uuid.UUID) string {
	if a.String() < b.String() {
		return a.String() + "|" + b.String()
	}
	return b.String() + "|" + a.String()
}

func isResultStatus(status GameStatus) bool {
	switch status {
	case GameStatusCompleted, GameStatusForfeit, GameStatusDoubleForfeit:
		return true
	default:
		return false
	}
}

func maxRound(existing []Game) int {
	max := 0
	for _, g := range existing {
		if g.Round > max {
			max = g.Round
		}
	}
	return max
}

func mintGameNos(generated []Game, next int) ([]Game, error) {
	out := make([]Game, 0, len(generated))
	for _, g := range generated {
		if next > MaxGameNo {
			return nil, NewInvalidScheduleError(fmt.Sprintf("no game numbers remain (max %d)", MaxGameNo), nil)
		}
		g.GameNo = next
		next++
		out = append(out, g)
	}
	return out, nil
}

// applyMatchFormat sets the requested display format on newly minted rows.
// Carried Swiss rounds and preserved results are not touched: their recorded
// format belongs to the existing row, not to this request.
func applyMatchFormat(list []Game, format *MatchFormat) {
	for i := range list {
		list[i].MatchFormat = format
	}
}

// LastGameNoFor returns the monotonic high-water mark the commit installs:
// the previous mark, or the largest game number in the target revision if it
// already carries higher preserved numbers.
func LastGameNoFor(target []Game, previous int) int {
	last := previous
	for _, g := range target {
		if g.GameNo > last {
			last = g.GameNo
		}
	}
	return last
}

// ScheduleOrder returns games in schedule order: QUALIFYING before PLAYOFF,
// then round, then seq.
func ScheduleOrder(in []Game) []Game {
	out := append([]Game(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Phase != out[j].Phase {
			return out[i].Phase == GamePhaseQualifying
		}
		if out[i].Round != out[j].Round {
			return out[i].Round < out[j].Round
		}
		return out[i].Seq < out[j].Seq
	})
	return out
}
