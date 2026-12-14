package circuits

import (
	"testing"

	"github.com/International-Combat-Archery-Alliance/event-registration/ptr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func TestComputeStandings(t *testing.T) {
	eventOne := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	eventTwo := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	orphanEvent := uuid.MustParse("99999999-9999-9999-9999-999999999999")

	teamAlpha := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	teamBravo := uuid.MustParse("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
	teamCharlie := uuid.MustParse("cccccccc-cccc-cccc-cccc-cccccccccccc")
	teamUnplaced := uuid.MustParse("dddddddd-dddd-dddd-dddd-dddddddddddd")

	result := func(eventID, teamID uuid.UUID, name string, placement *int, points int, source PointsSource) TeamEventResult {
		return TeamEventResult{
			CircuitID:      uuid.MustParse("33333333-3333-3333-3333-333333333333"),
			EventID:        eventID,
			TeamID:         teamID,
			FrozenTeamName: name,
			Placement:      placement,
			Points:         points,
			PointsSource:   source,
		}
	}

	tests := []struct {
		name    string
		members []uuid.UUID
		results []TeamEventResult
		want    []StandingRow
	}{
		{
			name:    "sums points across member events",
			members: []uuid.UUID{eventOne, eventTwo},
			results: []TeamEventResult{
				result(eventOne, teamAlpha, "Alpha", ptr.Int(1), 100, PointsSourceDefault),
				result(eventTwo, teamAlpha, "Alpha", ptr.Int(3), 60, PointsSourceDefault),
				result(eventOne, teamBravo, "Bravo", ptr.Int(2), 80, PointsSourceDefault),
			},
			want: []StandingRow{
				{
					TeamID: teamAlpha, TeamName: "Alpha", TotalPoints: 160, BestPlacement: ptr.Int(1),
					Events: []EventPoints{
						{EventID: eventOne, Placement: ptr.Int(1), Points: 100},
						{EventID: eventTwo, Placement: ptr.Int(3), Points: 60},
					},
				},
				{
					TeamID: teamBravo, TeamName: "Bravo", TotalPoints: 80, BestPlacement: ptr.Int(2),
					Events: []EventPoints{
						{EventID: eventOne, Placement: ptr.Int(2), Points: 80},
					},
				},
			},
		},
		{
			name:    "equal points break on best placement",
			members: []uuid.UUID{eventOne},
			results: []TeamEventResult{
				result(eventOne, teamAlpha, "Alpha", ptr.Int(2), 90, PointsSourceDefault),
				result(eventOne, teamBravo, "Bravo", ptr.Int(1), 90, PointsSourceDefault),
			},
			want: []StandingRow{
				{
					TeamID: teamBravo, TeamName: "Bravo", TotalPoints: 90, BestPlacement: ptr.Int(1),
					Events: []EventPoints{
						{EventID: eventOne, Placement: ptr.Int(1), Points: 90},
					},
				},
				{
					TeamID: teamAlpha, TeamName: "Alpha", TotalPoints: 90, BestPlacement: ptr.Int(2),
					Events: []EventPoints{
						{EventID: eventOne, Placement: ptr.Int(2), Points: 90},
					},
				},
			},
		},
		{
			name:    "unplaced teams rank after placed teams on equal points",
			members: []uuid.UUID{eventOne},
			results: []TeamEventResult{
				result(eventOne, teamUnplaced, "Unplaced", nil, 50, PointsSourceDefault),
				result(eventOne, teamAlpha, "Alpha", ptr.Int(5), 50, PointsSourceDefault),
			},
			want: []StandingRow{
				{
					TeamID: teamAlpha, TeamName: "Alpha", TotalPoints: 50, BestPlacement: ptr.Int(5),
					Events: []EventPoints{
						{EventID: eventOne, Placement: ptr.Int(5), Points: 50},
					},
				},
				{
					TeamID: teamUnplaced, TeamName: "Unplaced", TotalPoints: 50,
					Events: []EventPoints{
						{EventID: eventOne, Points: 50},
					},
				},
			},
		},
		{
			name:    "override and default results both aggregate",
			members: []uuid.UUID{eventOne, eventTwo},
			results: []TeamEventResult{
				result(eventOne, teamAlpha, "Alpha", ptr.Int(4), 70, PointsSourceOverride),
				result(eventTwo, teamAlpha, "Alpha", ptr.Int(1), 100, PointsSourceDefault),
			},
			want: []StandingRow{
				{
					TeamID: teamAlpha, TeamName: "Alpha", TotalPoints: 170, BestPlacement: ptr.Int(1),
					Events: []EventPoints{
						{EventID: eventOne, Placement: ptr.Int(4), Points: 70},
						{EventID: eventTwo, Placement: ptr.Int(1), Points: 100},
					},
				},
			},
		},
		{
			name:    "orphaned rows from events outside the circuit are excluded",
			members: []uuid.UUID{eventOne},
			results: []TeamEventResult{
				result(eventOne, teamAlpha, "Alpha", ptr.Int(1), 100, PointsSourceDefault),
				result(orphanEvent, teamBravo, "Bravo", ptr.Int(1), 500, PointsSourceDefault),
			},
			want: []StandingRow{
				{
					TeamID: teamAlpha, TeamName: "Alpha", TotalPoints: 100, BestPlacement: ptr.Int(1),
					Events: []EventPoints{
						{EventID: eventOne, Placement: ptr.Int(1), Points: 100},
					},
				},
			},
		},
		{
			name:    "fully tied rows break on team id",
			members: []uuid.UUID{eventOne},
			results: []TeamEventResult{
				result(eventOne, teamCharlie, "Tie", ptr.Int(1), 100, PointsSourceDefault),
				result(eventOne, teamAlpha, "Tie", ptr.Int(1), 100, PointsSourceDefault),
			},
			want: []StandingRow{
				{
					TeamID: teamAlpha, TeamName: "Tie", TotalPoints: 100, BestPlacement: ptr.Int(1),
					Events: []EventPoints{
						{EventID: eventOne, Placement: ptr.Int(1), Points: 100},
					},
				},
				{
					TeamID: teamCharlie, TeamName: "Tie", TotalPoints: 100, BestPlacement: ptr.Int(1),
					Events: []EventPoints{
						{EventID: eventOne, Placement: ptr.Int(1), Points: 100},
					},
				},
			},
		},
		{
			name:    "latest team name wins",
			members: []uuid.UUID{eventOne, eventTwo},
			results: []TeamEventResult{
				result(eventOne, teamAlpha, "Old Name", ptr.Int(1), 100, PointsSourceDefault),
				result(eventTwo, teamAlpha, "New Name", ptr.Int(2), 80, PointsSourceDefault),
			},
			want: []StandingRow{
				{
					TeamID: teamAlpha, TeamName: "New Name", TotalPoints: 180, BestPlacement: ptr.Int(1),
					Events: []EventPoints{
						{EventID: eventOne, Placement: ptr.Int(1), Points: 100},
						{EventID: eventTwo, Placement: ptr.Int(2), Points: 80},
					},
				},
			},
		},
		{
			name:    "events follow member event order, not result order",
			members: []uuid.UUID{eventTwo, eventOne},
			results: []TeamEventResult{
				result(eventOne, teamAlpha, "Alpha", ptr.Int(3), 60, PointsSourceDefault),
				result(eventTwo, teamAlpha, "Alpha", ptr.Int(1), 100, PointsSourceDefault),
			},
			want: []StandingRow{
				{
					TeamID: teamAlpha, TeamName: "Alpha", TotalPoints: 160, BestPlacement: ptr.Int(1),
					Events: []EventPoints{
						{EventID: eventTwo, Placement: ptr.Int(1), Points: 100},
						{EventID: eventOne, Placement: ptr.Int(3), Points: 60},
					},
				},
			},
		},
		{
			name: "empty input has no standings",
			want: []StandingRow{},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := ComputeStandings(test.members, test.results)
			assert.Equal(t, test.want, got)
		})
	}
}
