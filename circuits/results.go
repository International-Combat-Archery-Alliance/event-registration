package circuits

import (
	"context"
	"errors"
	"fmt"

	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/google/uuid"
)

// ErrStandingsEventMismatch reports final standings that belong to another
// event.
var ErrStandingsEventMismatch = errors.New("final standings belong to a different event")

// TeamEventResultsForEvent derives the team event results to write when eventID
// finalizes. circuitID is nil when the event is not part of a circuit, in
// which case there are no results to write. override, when non-nil, replaces
// the circuit's DefaultPoints for this event. Placed entries score
// ResolvePoints; DNS/unplaced entries still produce a row with Placement nil
// and Points 0.
func TeamEventResultsForEvent(ctx context.Context, repo Repository, circuitID *uuid.UUID, override *PointsPerPosition, eventID uuid.UUID, standings games.FinalStandings) ([]TeamEventResult, error) {
	if circuitID == nil {
		return nil, nil
	}
	if standings.EventID != eventID {
		return nil, fmt.Errorf("%w: standings for %s, expected %s", ErrStandingsEventMismatch, standings.EventID, eventID)
	}

	circuit, err := repo.GetCircuit(ctx, *circuitID, Strong)
	if err != nil {
		return nil, err
	}

	results := make([]TeamEventResult, 0, len(standings.Entries))
	for _, entry := range standings.Entries {
		points, source := ResolvePoints(entry.Placement, circuit.DefaultPoints, override)
		results = append(results, TeamEventResult{
			CircuitID:      *circuitID,
			EventID:        eventID,
			TeamID:         entry.TeamID,
			FrozenTeamName: entry.TeamName,
			Placement:      entry.Placement,
			Points:         points,
			PointsSource:   source,
		})
	}
	return results, nil
}
