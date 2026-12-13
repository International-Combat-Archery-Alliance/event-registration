package events

import (
	"context"
	"fmt"
	"testing"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateEventPhase(t *testing.T) {
	eventID := uuid.New()

	t.Run("empty phase preserves existing", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Phase: EventPhaseQualifying}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				assert.Equal(t, EventPhaseQualifying, event.Phase)
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, Event{Name: "E"})
		assert.NoError(t, err)
		assert.Equal(t, EventPhaseQualifying, result.Phase)
	})

	t.Run("empty existing defaults to SETUP", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				// Pre-phase row: no Phase attribute.
				return Event{ID: eventID, Version: 1, Name: "E"}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				assert.Equal(t, EventPhaseSetup, event.Phase)
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, Event{Name: "E"})
		assert.NoError(t, err)
		assert.Equal(t, EventPhaseSetup, result.Phase)
	})

	t.Run("patch transitions allowed", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Phase: EventPhaseSetup}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				assert.Equal(t, EventPhaseQualifying, event.Phase)
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, Event{Name: "E", Phase: EventPhaseQualifying})
		assert.NoError(t, err)
		assert.Equal(t, EventPhaseQualifying, result.Phase)
	})

	for _, from := range []EventPhase{EventPhaseQualifying, EventPhasePlayoffs} {
		t.Run(fmt.Sprintf("finalize from %s", from), func(t *testing.T) {
			allGames, bracket, participations, names := finalizeFixture(t, eventID, from == EventPhasePlayoffs)
			var finalized games.FinalStandings
			repo := &mockRepository{
				GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
					return Event{ID: eventID, Version: 1, Name: "E", Phase: from}, nil
				},
				ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
					return allGames, nil
				},
				ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
					return participations, nil
				},
				GetTeamFunc: func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
					return teams.Team{ID: id, Name: names[id.String()], Status: teams.TeamStatusActive}, nil
				},
				GetBracketSnapshotFunc: func(ctx context.Context, eventID uuid.UUID) (games.BracketSnapshot, bool, error) {
					if bracket == nil {
						return games.BracketSnapshot{}, false, nil
					}
					return *bracket, true, nil
				},
				FinalizeEventFunc: func(ctx context.Context, event Event, expectedVersion int, expectedPhase EventPhase, standings games.FinalStandings, results []circuits.TeamEventResult) error {
					assert.Equal(t, EventPhaseFinalized, event.Phase)
					assert.Equal(t, 1, expectedVersion)
					assert.Equal(t, from, expectedPhase)
					finalized = standings
					return nil
				},
			}

			result, err := UpdateEvent(context.Background(), repo, nil, eventID, Event{Name: "E", Phase: EventPhaseFinalized})
			require.NoError(t, err)
			assert.Equal(t, EventPhaseFinalized, result.Phase)
			require.Len(t, finalized.Entries, 3)
			for _, entry := range finalized.Entries {
				require.NotNil(t, entry.Placement, "every ranked participant is placed")
			}
		})
	}

	t.Run("patch cannot enter PLAYOFFS", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Phase: EventPhaseQualifying}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				t.Fatal("UpdateEvent must not run for an invalid phase transition")
				return nil
			},
		}

		_, err := UpdateEvent(context.Background(), repo, nil, eventID, Event{Name: "E", Phase: EventPhasePlayoffs})
		assert.Error(t, err)
		var eventErr *Error
		assert.ErrorAs(t, err, &eventErr)
		assert.Equal(t, REASON_INVALID_PHASE_TRANSITION, eventErr.Reason)
	})

	t.Run("finalize requires a settled schedule", func(t *testing.T) {
		cases := []struct {
			name    string
			games   []games.Game
			message string
		}{
			{
				name:    "zero games",
				games:   nil,
				message: "no games",
			},
			{
				name: "scheduled game",
				games: []games.Game{
					{EventID: eventID, GameNo: 7, Status: games.GameStatusScheduled},
				},
				message: "game 7 (SCHEDULED)",
			},
			{
				name: "in-progress game",
				games: []games.Game{
					{EventID: eventID, GameNo: 3, Status: games.GameStatusInProgress},
					{EventID: eventID, GameNo: 9, Status: games.GameStatusScheduled},
				},
				message: "2 unresolved game(s): game 3 (IN_PROGRESS), game 9 (SCHEDULED)",
			},
			{
				name: "cancelled playoff game blocks finalize",
				games: []games.Game{
					{EventID: eventID, GameNo: 4, Phase: games.GamePhasePlayoff, Status: games.GameStatusCancelled},
				},
				message: "game 4 (CANCELLED)",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				repo := &mockRepository{
					GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
						return Event{ID: eventID, Version: 1, Name: "E", Phase: EventPhaseQualifying}, nil
					},
					ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
						return tc.games, nil
					},
					UpdateEventFunc: func(ctx context.Context, event Event) error {
						t.Fatal("UpdateEvent must not run when finalize is refused")
						return nil
					},
				}

				_, err := UpdateEvent(context.Background(), repo, nil, eventID, Event{Name: "E", Phase: EventPhaseFinalized})
				assert.Error(t, err)
				var eventErr *Error
				assert.ErrorAs(t, err, &eventErr)
				assert.Equal(t, REASON_FINALIZE_PRECONDITION, eventErr.Reason)
				assert.Contains(t, eventErr.Message, tc.message)
			})
		}
	})

	t.Run("finalize from playoffs freezes bracket placement", func(t *testing.T) {
		allGames, bracket, participations, names := finalizeFixture(t, eventID, true)
		var finalized games.FinalStandings
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Phase: EventPhasePlayoffs}, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return allGames, nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return participations, nil
			},
			GetTeamFunc: func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
				return teams.Team{ID: id, Name: names[id.String()], Status: teams.TeamStatusActive}, nil
			},
			GetBracketSnapshotFunc: func(ctx context.Context, eventID uuid.UUID) (games.BracketSnapshot, bool, error) {
				return *bracket, true, nil
			},
			FinalizeEventFunc: func(ctx context.Context, event Event, expectedVersion int, expectedPhase EventPhase, standings games.FinalStandings, results []circuits.TeamEventResult) error {
				finalized = standings
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, Event{Name: "E", Phase: EventPhaseFinalized})
		require.NoError(t, err)
		assert.Equal(t, EventPhaseFinalized, result.Phase)
		require.Len(t, finalized.Entries, 3)
		assert.Equal(t, 1, *finalized.Entries[0].Placement)
	})

	t.Run("finalize from playoffs without a bracket snapshot is refused", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Phase: EventPhasePlayoffs}, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
				return []games.Game{{EventID: eventID, GameNo: 1, Phase: games.GamePhasePlayoff, Status: games.GameStatusCompleted}}, nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
				return nil, nil
			},
			FinalizeEventFunc: func(ctx context.Context, event Event, expectedVersion int, expectedPhase EventPhase, standings games.FinalStandings, results []circuits.TeamEventResult) error {
				t.Fatal("FinalizeEvent must not run without a bracket snapshot")
				return nil
			},
		}

		_, err := UpdateEvent(context.Background(), repo, nil, eventID, Event{Name: "E", Phase: EventPhaseFinalized})
		require.Error(t, err)
		var eventErr *Error
		require.ErrorAs(t, err, &eventErr)
		assert.Equal(t, REASON_FINALIZE_PRECONDITION, eventErr.Reason)
		assert.Contains(t, eventErr.Message, "bracket snapshot")
	})

	t.Run("backward transitions rejected", func(t *testing.T) {
		for _, tc := range []struct {
			from EventPhase
			to   EventPhase
		}{
			{EventPhaseQualifying, EventPhaseSetup},
			{EventPhasePlayoffs, EventPhaseSetup},
			{EventPhasePlayoffs, EventPhaseQualifying},
			{EventPhaseFinalized, EventPhaseQualifying},
			{EventPhaseFinalized, EventPhasePlayoffs},
		} {
			repo := &mockRepository{
				GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
					return Event{ID: eventID, Version: 1, Name: "E", Phase: tc.from}, nil
				},
			}

			_, err := UpdateEvent(context.Background(), repo, nil, eventID, Event{Name: "E", Phase: tc.to})
			assert.Error(t, err)
			var eventErr *Error
			assert.ErrorAs(t, err, &eventErr)
			assert.Equal(t, REASON_INVALID_PHASE_TRANSITION, eventErr.Reason)
		}
	})

	t.Run("invalid phase rejected", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{ID: eventID, Version: 1, Name: "E", Phase: EventPhaseSetup}, nil
			},
		}

		_, err := UpdateEvent(context.Background(), repo, nil, eventID, Event{Name: "E", Phase: EventPhase("BOGUS")})
		assert.Error(t, err)
		var eventErr *Error
		assert.ErrorAs(t, err, &eventErr)
		assert.Equal(t, REASON_INVALID_EVENT_PHASE, eventErr.Reason)
	})
}

// finalizeFixture builds three participants with a counted qualifying game
// each and, when withPlayoffs is set, a fully resolved playoff bracket plus
// its frozen seed snapshot.
func finalizeFixture(t *testing.T, eventID uuid.UUID, withPlayoffs bool) ([]games.Game, *games.BracketSnapshot, []teams.Participation, map[string]string) {
	t.Helper()

	teamIDs := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
	names := make(map[string]string, len(teamIDs))
	participations := make([]teams.Participation, len(teamIDs))
	for i, teamID := range teamIDs {
		names[teamID.String()] = fmt.Sprintf("Team %d", i+1)
		participations[i] = teams.Participation{
			EventID: eventID,
			TeamID:  teamID,
			Status:  teams.ParticipationStatusConfirmed,
			Version: 1,
		}
	}

	qualifying := make([]games.Game, 0, len(teamIDs))
	for i := range teamIDs {
		a, b := teamIDs[i], teamIDs[(i+1)%len(teamIDs)]
		scoreA, scoreB := 10, 5
		qualifying = append(qualifying, games.Game{
			ID:      uuid.New(),
			EventID: eventID,
			GameNo:  i + 1,
			Phase:   games.GamePhaseQualifying,
			Round:   1,
			Seq:     i + 1,
			Status:  games.GameStatusCompleted,
			SideA:   games.Side{TeamID: &a},
			SideB:   games.Side{TeamID: &b},
			ScoreA:  &scoreA,
			ScoreB:  &scoreB,
			Version: 1,
		})
	}
	if !withPlayoffs {
		return qualifying, nil, participations, names
	}

	bracket, err := games.GenerateSingleElimination(eventID, teamIDs)
	require.NoError(t, err)
	for i := range bracket {
		bracket[i].GameNo = len(qualifying) + i + 1
	}
	resolveGeneratedBracket(t, bracket)

	standings := games.ComputeStandings(qualifying, games.StandingTeams(participations), names, nil)
	snapshot := &games.BracketSnapshot{EventID: eventID, Version: 2}
	for i, teamID := range teamIDs {
		snapshot.Qualifying = append(snapshot.Qualifying, games.TeamStanding{
			TeamRecord:     games.TeamRecord{TeamID: teamID, TeamName: names[teamID.String()]},
			QualifyingRank: i + 1,
		})
		snapshot.Seeds = append(snapshot.Seeds, games.BracketSeed{TeamID: teamID, Seed: i + 1, QualifyingRank: i + 1})
	}
	// Keep the frozen ranks in the derived order the fixture produces.
	for _, standing := range standings {
		for i := range snapshot.Qualifying {
			if snapshot.Qualifying[i].TeamID == standing.TeamID {
				snapshot.Qualifying[i].QualifyingRank = standing.QualifyingRank
			}
		}
	}

	all := append(qualifying, bracket...)
	return all, snapshot, participations, names
}

func resolveGeneratedBracket(t *testing.T, bracket []games.Game) {
	t.Helper()

	byID := make(map[uuid.UUID]*games.Game, len(bracket))
	maxRound := 0
	for i := range bracket {
		byID[bracket[i].ID] = &bracket[i]
		if bracket[i].Round > maxRound {
			maxRound = bracket[i].Round
		}
	}

	for round := 1; round <= maxRound; round++ {
		for i := range bracket {
			g := &bracket[i]
			if g.Round != round {
				continue
			}
			if g.Status == games.GameStatusScheduled && g.SideA.Real() && g.SideB.Real() {
				g.Status = games.GameStatusCompleted
				scoreA, scoreB := 10, 5
				g.ScoreA, g.ScoreB = &scoreA, &scoreB
			}
			for _, change := range games.ResolveSlotChanges(bracket, *g) {
				target, ok := byID[change.TargetID]
				require.True(t, ok)
				var side games.Side
				if change.TeamID != nil {
					feederID := g.ID
					side = games.Side{TeamID: change.TeamID, Seed: change.Seed, AdvancedFrom: &feederID}
				}
				switch change.Slot {
				case games.GameSlotA:
					target.SideA = side
				case games.GameSlotB:
					target.SideB = side
				}
			}
		}
	}

	require.NoError(t, games.ValidateBracket(bracket))
	require.True(t, games.BracketResolved(bracket))
}
