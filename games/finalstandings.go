package games

import (
	"fmt"
	"sort"

	"github.com/google/uuid"
)

// FinalTeamStanding is one team's frozen official record after an event is
// finalized. Placement is nil for DNS and other unranked entries: absence of a
// placement is a meaningful state, not a fake zero.
type FinalTeamStanding struct {
	TeamID   uuid.UUID
	TeamName string
	// Placement is the official final placement; nil when the team is not
	// placed (DNS or otherwise unranked).
	Placement      *int
	QualifyingRank int
	GP             int
	Wins           int
	Draws          int
	Losses         int
	PF             int
	PA             int
	Net            int
	DNS            bool
}

// FinalStandings is the persisted official result of an event. Official reads
// after FINALIZED use only this record; live games, participations, bracket
// rows, and current team names never reinterpret it.
type FinalStandings struct {
	EventID uuid.UUID
	Entries []FinalTeamStanding
}

// BuildFinalStandings derives the final record from the same standings and
// placement algorithms used before finalization, then freezes the result.
// A nil bracket means the event has no playoffs: placed teams take their final
// qualifying rank. A non-nil bracket requires the frozen ranks; placement is
// computed from the resolved bracket with ComputePlacement.
func BuildFinalStandings(
	eventID uuid.UUID,
	allGames []Game,
	participants []StandingTeam,
	names map[string]string,
	order TiebreakOrder,
	bracket *BracketSnapshot,
) (FinalStandings, error) {
	standings := ComputeStandings(allGames, participants, names, order)

	placementByTeam := make(map[uuid.UUID]int, len(standings))
	var frozenRanks map[uuid.UUID]int
	if bracket == nil {
		for _, standing := range standings {
			if standing.DNS {
				continue
			}
			placementByTeam[standing.TeamID] = standing.QualifyingRank
		}
	} else {
		if bracket.EventID != eventID {
			return FinalStandings{}, NewFinalStandingsError(
				fmt.Sprintf("bracket snapshot event %s does not match event %s", bracket.EventID, eventID), nil)
		}
		rankByTeam, err := frozenQualifyingRanks(*bracket)
		if err != nil {
			return FinalStandings{}, err
		}
		frozenRanks = rankByTeam
		playoff := make([]Game, 0, len(allGames))
		for _, game := range allGames {
			if game.Phase == GamePhasePlayoff {
				playoff = append(playoff, game)
			}
		}
		places, err := ComputePlacement(playoff, snapshotRankedTeams(*bracket))
		if err != nil {
			return FinalStandings{}, NewFinalStandingsError("failed to compute bracket placement", err)
		}
		for _, place := range places {
			placementByTeam[place.TeamID] = place.Placement
		}
		for teamID := range placementByTeam {
			if _, ok := names[teamID.String()]; !ok {
				return FinalStandings{}, NewFinalStandingsError(
					fmt.Sprintf("bracket placement references team %s with no participant standing", teamID), nil)
			}
			if _, ok := rankByTeam[teamID]; !ok {
				return FinalStandings{}, NewFinalStandingsError(
					fmt.Sprintf("bracket placement references team %s with no frozen qualifying rank", teamID), nil)
			}
		}
	}

	entries := make([]FinalTeamStanding, 0, len(standings))
	for _, standing := range standings {
		if names[standing.TeamID.String()] == "" {
			return FinalStandings{}, NewFinalStandingsError(
				fmt.Sprintf("team %s has no competitive name", standing.TeamID), nil)
		}
		entry := FinalTeamStanding{
			TeamID:         standing.TeamID,
			TeamName:       standing.TeamName,
			QualifyingRank: standing.QualifyingRank,
			GP:             standing.GP,
			Wins:           standing.Wins,
			Draws:          standing.Draws,
			Losses:         standing.Losses,
			PF:             standing.PF,
			PA:             standing.PA,
			Net:            standing.Net,
			DNS:            standing.DNS,
		}
		if bracket != nil {
			if standing.DNS {
				entry.QualifyingRank = 0
			} else {
				rank, ok := frozenRanks[standing.TeamID]
				if !ok {
					return FinalStandings{}, NewFinalStandingsError(
						fmt.Sprintf("ranked team %s has no frozen qualifying rank", standing.TeamID), nil)
				}
				entry.QualifyingRank = rank
			}
		}
		if !standing.DNS {
			placement, ok := placementByTeam[standing.TeamID]
			if !ok {
				return FinalStandings{}, NewFinalStandingsError(
					fmt.Sprintf("ranked team %s has no computed placement", standing.TeamID), nil)
			}
			entry.Placement = &placement
		}
		entries = append(entries, entry)
	}

	// A bracket placement may only cover a placed, participating team.
	// Anything else means the frozen bracket and the final roster disagree.
	if bracket != nil {
		entryByTeam := make(map[uuid.UUID]FinalTeamStanding, len(entries))
		for _, entry := range entries {
			entryByTeam[entry.TeamID] = entry
		}
		for teamID := range placementByTeam {
			entry, ok := entryByTeam[teamID]
			if !ok || entry.DNS || entry.Placement == nil {
				return FinalStandings{}, NewFinalStandingsError(
					fmt.Sprintf("bracket placement covers non-placed participant %s", teamID), nil)
			}
		}
	}

	sortFinalStandingsEntries(entries)
	return FinalStandings{EventID: eventID, Entries: entries}, nil
}

// frozenQualifyingRanks validates the ranks frozen in the bracket snapshot.
// Placement and the official qualifying rank must come from this frozen
// order, never from a rerank that would use names read at finalize.
func frozenQualifyingRanks(snapshot BracketSnapshot) (map[uuid.UUID]int, error) {
	ranks := make(map[uuid.UUID]int, len(snapshot.Qualifying))
	rankOwners := make(map[int]uuid.UUID, len(snapshot.Qualifying))
	seenTeams := make(map[uuid.UUID]bool, len(snapshot.Qualifying))
	for _, standing := range snapshot.Qualifying {
		if seenTeams[standing.TeamID] {
			return nil, NewFinalStandingsError(
				fmt.Sprintf("team %s appears twice in the frozen qualifying order", standing.TeamID), nil)
		}
		seenTeams[standing.TeamID] = true
		if standing.DNS {
			if standing.QualifyingRank != 0 {
				return nil, NewFinalStandingsError(
					fmt.Sprintf("DNS team %s carries frozen rank %d", standing.TeamID, standing.QualifyingRank), nil)
			}
			continue
		}
		if standing.QualifyingRank <= 0 {
			return nil, NewFinalStandingsError(
				fmt.Sprintf("ranked team %s has no frozen qualifying rank", standing.TeamID), nil)
		}
		if owner, exists := rankOwners[standing.QualifyingRank]; exists {
			return nil, NewFinalStandingsError(
				fmt.Sprintf("teams %s and %s share frozen qualifying rank %d", owner, standing.TeamID, standing.QualifyingRank), nil)
		}
		ranks[standing.TeamID] = standing.QualifyingRank
		rankOwners[standing.QualifyingRank] = standing.TeamID
	}
	return ranks, nil
}

// snapshotRankedTeams returns the ranked qualifying order frozen by a bracket
// commit, dropping DNS entries exactly as generation did.
func snapshotRankedTeams(snapshot BracketSnapshot) []RankedTeam {
	ranked := make([]RankedTeam, 0, len(snapshot.Qualifying))
	for _, standing := range snapshot.Qualifying {
		if standing.DNS {
			continue
		}
		ranked = append(ranked, RankedTeam{
			TeamID:         standing.TeamID,
			QualifyingRank: standing.QualifyingRank,
		})
	}
	return ranked
}

// sortFinalStandingsEntries orders placed teams by placement, then unplaced
// teams by name and ID. The persisted order is the official response order.
func sortFinalStandingsEntries(entries []FinalTeamStanding) {
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if (a.Placement != nil) != (b.Placement != nil) {
			return a.Placement != nil
		}
		if a.Placement != nil && *a.Placement != *b.Placement {
			return *a.Placement < *b.Placement
		}
		if a.TeamName != b.TeamName {
			return a.TeamName < b.TeamName
		}
		return a.TeamID.String() < b.TeamID.String()
	})
}
