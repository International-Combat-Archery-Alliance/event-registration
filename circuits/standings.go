package circuits

import (
	"bytes"
	"cmp"
	"slices"

	"github.com/google/uuid"
)

// StandingRow is one team's aggregate across a circuit's member events.
type StandingRow struct {
	TeamID        uuid.UUID
	TeamName      string
	TotalPoints   int
	BestPlacement *int // nil when the team never placed
}

// ComputeStandings aggregates team-event results into standings. Rows whose
// EventID is not in memberEventIDs are ignored (orphaned rows from events that
// left the circuit). Teams are ranked by total points descending, then best
// placement ascending (nil last), then name ascending, then id.
func ComputeStandings(memberEventIDs []uuid.UUID, results []TeamEventResult) []StandingRow {
	members := make(map[uuid.UUID]struct{}, len(memberEventIDs))
	for _, eventID := range memberEventIDs {
		members[eventID] = struct{}{}
	}

	byTeam := make(map[uuid.UUID]*StandingRow, len(results))
	for _, result := range results {
		if _, ok := members[result.EventID]; !ok {
			continue
		}
		row, ok := byTeam[result.TeamID]
		if !ok {
			row = &StandingRow{TeamID: result.TeamID}
			byTeam[result.TeamID] = row
		}
		row.TeamName = result.FrozenTeamName
		row.TotalPoints += result.Points
		if result.Placement != nil && (row.BestPlacement == nil || *result.Placement < *row.BestPlacement) {
			placement := *result.Placement
			row.BestPlacement = &placement
		}
	}

	standings := make([]StandingRow, 0, len(byTeam))
	for _, row := range byTeam {
		standings = append(standings, *row)
	}
	slices.SortFunc(standings, func(a, b StandingRow) int {
		if a.TotalPoints != b.TotalPoints {
			return cmp.Compare(b.TotalPoints, a.TotalPoints)
		}
		switch {
		case a.BestPlacement != nil && b.BestPlacement != nil:
			if *a.BestPlacement != *b.BestPlacement {
				return cmp.Compare(*a.BestPlacement, *b.BestPlacement)
			}
		case a.BestPlacement != nil:
			return -1
		case b.BestPlacement != nil:
			return 1
		}
		if a.TeamName != b.TeamName {
			return cmp.Compare(a.TeamName, b.TeamName)
		}
		return bytes.Compare(a.TeamID[:], b.TeamID[:])
	})
	return standings
}
