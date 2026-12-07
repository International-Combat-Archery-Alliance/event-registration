package api

import (
	"context"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/Rhymond/go-money"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedEvent(id uuid.UUID) events.Event {
	return events.Event{
		ID:                    id,
		Version:               1,
		Name:                  "Seed Cup",
		TimeZone:              time.UTC,
		StartTime:             time.Now(),
		EndTime:               time.Now().Add(time.Hour),
		RegistrationCloseTime: time.Now(),
		RegistrationOptions:   []events.EventRegistrationOption{{RegType: events.BY_TEAM, Price: money.New(1000, "USD")}},
		Phase:                 events.EventPhaseSetup,
	}
}

func seedTeam(id uuid.UUID) teams.Team {
	return teams.Team{
		ID:       id,
		Version:  1,
		Name:     "Seed Club",
		HomeCity: "Boston, USA",
		Status:   teams.TeamStatusActive,
	}
}

func TestSeedParticipation(t *testing.T) {
	t.Run("success seeds CONFIRMED with empty snapshot", func(t *testing.T) {
		eventID, teamID := uuid.New(), uuid.New()
		var capturedParticipation teams.Participation
		var capturedHistory teams.TeamHistory
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return seedEvent(eventID), nil
			},
			GetTeamFunc: func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
				return seedTeam(teamID), nil
			},
			SeedParticipationFunc: func(ctx context.Context, participation teams.Participation, history teams.TeamHistory, _ int) error {
				capturedParticipation = participation
				capturedHistory = history
				return nil
			},
		}
		api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

		resp, err := api.PostEventsV1EventIdTeamsTeamIdSeed(
			ctxWithLogger(context.Background(), noopLogger),
			PostEventsV1EventIdTeamsTeamIdSeedRequestObject{EventId: eventID, TeamId: teamID})
		require.NoError(t, err)

		switch r := resp.(type) {
		case PostEventsV1EventIdTeamsTeamIdSeed200JSONResponse:
			assert.Equal(t, CONFIRMED, r.Participation.Status)
			assert.Empty(t, r.Participation.RosterSnapshot)
			assert.Equal(t, 0, r.Participation.RosterSizeAtEvent)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.Equal(t, teams.ParticipationStatusConfirmed, capturedParticipation.Status)
		assert.Empty(t, capturedParticipation.RosterSnapshot)
		assert.Equal(t, "Seed Cup", capturedHistory.EventName)
		assert.Nil(t, capturedHistory.Result, "no result stamped at seed")
	})

	t.Run("missing event returns 404", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return events.Event{}, &events.Error{Reason: events.REASON_EVENT_DOES_NOT_EXIST}
			},
		}
		api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

		resp, err := api.PostEventsV1EventIdTeamsTeamIdSeed(
			ctxWithLogger(context.Background(), noopLogger),
			PostEventsV1EventIdTeamsTeamIdSeedRequestObject{EventId: uuid.New(), TeamId: uuid.New()})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdTeamsTeamIdSeed404JSONResponse:
			assert.Equal(t, NotFound, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("missing team returns 404", func(t *testing.T) {
		eventID := uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return seedEvent(eventID), nil
			},
			GetTeamFunc: func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
				return teams.Team{}, &teams.Error{Reason: teams.REASON_TEAM_DOES_NOT_EXIST}
			},
		}
		api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

		resp, err := api.PostEventsV1EventIdTeamsTeamIdSeed(
			ctxWithLogger(context.Background(), noopLogger),
			PostEventsV1EventIdTeamsTeamIdSeedRequestObject{EventId: eventID, TeamId: uuid.New()})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdTeamsTeamIdSeed404JSONResponse:
			assert.Equal(t, NotFound, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("repeat seed returns 409", func(t *testing.T) {
		eventID, teamID := uuid.New(), uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return seedEvent(eventID), nil
			},
			GetTeamFunc: func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
				return seedTeam(teamID), nil
			},
			SeedParticipationFunc: func(ctx context.Context, participation teams.Participation, history teams.TeamHistory, _ int) error {
				return teams.NewParticipationAlreadyExistsError("exists", nil)
			},
		}
		api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

		resp, err := api.PostEventsV1EventIdTeamsTeamIdSeed(
			ctxWithLogger(context.Background(), noopLogger),
			PostEventsV1EventIdTeamsTeamIdSeedRequestObject{EventId: eventID, TeamId: teamID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1EventIdTeamsTeamIdSeed409JSONResponse:
			assert.Equal(t, AlreadyExists, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestSeedIntoFinalizedRefused(t *testing.T) {
	eventID, teamID := uuid.New(), uuid.New()
	event := seedEvent(eventID)
	event.Phase = events.EventPhaseFinalized
	team := seedTeam(teamID)
	var writes int
	mock := &mockDB{
		GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
			return event, nil
		},
		GetTeamFunc: func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
			return team, nil
		},
		SeedParticipationFunc: func(ctx context.Context, participation teams.Participation, history teams.TeamHistory, _ int) error {
			writes++
			return nil
		},
	}
	api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

	resp, err := api.PostEventsV1EventIdTeamsTeamIdSeed(
		ctxWithLogger(context.Background(), noopLogger),
		PostEventsV1EventIdTeamsTeamIdSeedRequestObject{EventId: eventID, TeamId: teamID})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1EventIdTeamsTeamIdSeed409JSONResponse:
		assert.Equal(t, Conflict, r.Code)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	assert.Equal(t, 0, writes, "refused seed must not write")
}

func TestGetEventTeams(t *testing.T) {
	eventID, teamA, teamB := uuid.New(), uuid.New(), uuid.New()

	t.Run("joins every participation with its team and colors", func(t *testing.T) {
		teamAData := seedTeam(teamA)
		teamAData.Colors = []string{"#E4572E", "#1D3557"}
		participation := teams.Participation{
			EventID: eventID, TeamID: teamA, Status: teams.ParticipationStatusConfirmed,
			RosterSnapshot: []uuid.UUID{}, RosterSizeAtEvent: 0, Version: 1,
		}
		withdrawn := teams.Participation{
			EventID: eventID, TeamID: teamB, Status: teams.ParticipationStatusWithdrawn,
			RosterSnapshot: []uuid.UUID{}, RosterSizeAtEvent: 0, Version: 2,
		}
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return seedEvent(eventID), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
				return []teams.Participation{participation, withdrawn}, nil
			},
			GetTeamFunc: func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
				if id == teamA {
					return teamAData, nil
				}
				return seedTeam(teamB), nil
			},
		}
		api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

		resp, err := api.GetEventsV1EventIdTeams(ctxWithLogger(context.Background(), noopLogger),
			GetEventsV1EventIdTeamsRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdTeams200JSONResponse:
			require.Len(t, r.Teams, 2)
			assert.Equal(t, teamA, *r.Teams[0].Participation.TeamId)
			assert.Equal(t, CONFIRMED, r.Teams[0].Participation.Status)
			assert.Equal(t, teamAData.Name, r.Teams[0].Team.Name)
			require.NotNil(t, r.Teams[0].Team.Colors)
			assert.Equal(t, teamAData.Colors, *r.Teams[0].Team.Colors)
			assert.Equal(t, WITHDRAWN, r.Teams[1].Participation.Status)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("public response scrubs roster and captain identity", func(t *testing.T) {
		teamData := seedTeam(teamA)
		captain := uuid.New()
		teamData.CaptainPlayerID = &captain
		participation := teams.Participation{
			EventID: eventID, TeamID: teamA, Status: teams.ParticipationStatusConfirmed,
			RosterSnapshot: []uuid.UUID{uuid.New(), uuid.New()}, RosterSizeAtEvent: 2, Version: 1,
		}
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return seedEvent(eventID), nil
			},
			ListParticipationsForEventFunc: func(ctx context.Context, id uuid.UUID) ([]teams.Participation, error) {
				return []teams.Participation{participation}, nil
			},
			GetTeamFunc: func(ctx context.Context, id uuid.UUID) (teams.Team, error) {
				return teamData, nil
			},
		}
		api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

		resp, err := api.GetEventsV1EventIdTeams(ctxWithLogger(context.Background(), noopLogger),
			GetEventsV1EventIdTeamsRequestObject{EventId: eventID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdTeams200JSONResponse:
			require.Len(t, r.Teams, 1)
			assert.Nil(t, r.Teams[0].Participation.RosterSnapshot)
			assert.Zero(t, r.Teams[0].Participation.RosterSizeAtEvent)
			assert.Nil(t, r.Teams[0].Team.CaptainPlayerId)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("missing event returns 404", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return events.Event{}, &events.Error{Reason: events.REASON_EVENT_DOES_NOT_EXIST}
			},
		}
		api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

		resp, err := api.GetEventsV1EventIdTeams(ctxWithLogger(context.Background(), noopLogger),
			GetEventsV1EventIdTeamsRequestObject{EventId: uuid.New()})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1EventIdTeams404JSONResponse:
			assert.Equal(t, NotFound, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func TestDeleteEventTeam(t *testing.T) {
	eventID, teamID := uuid.New(), uuid.New()

	newAPI := func(mock *mockDB) *API {
		return NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })
	}

	t.Run("removes a team with no scheduled games", func(t *testing.T) {
		var removed bool
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return seedEvent(eventID), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
				return nil, nil
			},
			RemoveParticipationFunc: func(ctx context.Context, gotEventID, gotTeamID uuid.UUID, _ int) error {
				removed = true
				assert.Equal(t, eventID, gotEventID)
				assert.Equal(t, teamID, gotTeamID)
				return nil
			},
		}

		resp, err := newAPI(mock).DeleteEventsV1EventIdTeamsTeamId(ctxWithLogger(context.Background(), noopLogger),
			DeleteEventsV1EventIdTeamsTeamIdRequestObject{EventId: eventID, TeamId: teamID})
		require.NoError(t, err)
		switch resp.(type) {
		case DeleteEventsV1EventIdTeamsTeamId204Response:
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.True(t, removed)
	})

	t.Run("refuses a FINALIZED event", func(t *testing.T) {
		event := seedEvent(eventID)
		event.Phase = events.EventPhaseFinalized
		var removed bool
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return event, nil
			},
			RemoveParticipationFunc: func(ctx context.Context, gotEventID, gotTeamID uuid.UUID, _ int) error {
				removed = true
				return nil
			},
		}

		resp, err := newAPI(mock).DeleteEventsV1EventIdTeamsTeamId(ctxWithLogger(context.Background(), noopLogger),
			DeleteEventsV1EventIdTeamsTeamIdRequestObject{EventId: eventID, TeamId: teamID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case DeleteEventsV1EventIdTeamsTeamId409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, removed)
	})

	t.Run("refuses a team referenced by a game", func(t *testing.T) {
		var removed bool
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return seedEvent(eventID), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
				return []games.Game{scheduledGame(eventID, 4, 1, 1, teamID, uuid.New())}, nil
			},
			RemoveParticipationFunc: func(ctx context.Context, gotEventID, gotTeamID uuid.UUID, _ int) error {
				removed = true
				return nil
			},
		}

		resp, err := newAPI(mock).DeleteEventsV1EventIdTeamsTeamId(ctxWithLogger(context.Background(), noopLogger),
			DeleteEventsV1EventIdTeamsTeamIdRequestObject{EventId: eventID, TeamId: teamID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case DeleteEventsV1EventIdTeamsTeamId409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
			assert.Contains(t, r.Message, "game 4")
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.False(t, removed)
	})

	t.Run("missing participation returns 404", func(t *testing.T) {
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return seedEvent(eventID), nil
			},
			ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
				return nil, nil
			},
			RemoveParticipationFunc: func(ctx context.Context, gotEventID, gotTeamID uuid.UUID, _ int) error {
				return teams.NewParticipationDoesNotExistError("missing", nil)
			},
		}

		resp, err := newAPI(mock).DeleteEventsV1EventIdTeamsTeamId(ctxWithLogger(context.Background(), noopLogger),
			DeleteEventsV1EventIdTeamsTeamIdRequestObject{EventId: eventID, TeamId: teamID})
		require.NoError(t, err)
		switch r := resp.(type) {
		case DeleteEventsV1EventIdTeamsTeamId404JSONResponse:
			assert.Equal(t, NotFound, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}
