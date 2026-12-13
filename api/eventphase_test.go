package api

import (
	"context"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/Rhymond/go-money"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostEventsDefaultsPhaseSetup(t *testing.T) {
	now := time.Now()
	reqBody := PostEventsV1JSONRequestBody{
		Name:                  "Phase Default Event",
		StartTime:             now,
		EndTime:               now.Add(time.Hour),
		RegistrationCloseTime: now,
		RegistrationOptions:   []EventRegistrationOption{{RegistrationType: ByIndividual, Price: Money{Amount: 5000, Currency: "USD"}}},
	}
	var captured events.Event
	mock := &mockDB{
		CreateEventFunc: func(ctx context.Context, event events.Event) error {
			captured = event
			return nil
		},
	}
	api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

	resp, err := api.PostEventsV1(ctxWithLogger(context.Background(), noopLogger), PostEventsV1RequestObject{Body: &reqBody})
	require.NoError(t, err)

	switch r := resp.(type) {
	case PostEventsV1200JSONResponse:
		require.NotNil(t, r.Status)
		assert.Equal(t, EventStatusSETUP, *r.Status)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
	assert.Equal(t, events.EventPhaseSetup, captured.Phase)
}

func TestPostEventsRespectsExplicitPhase(t *testing.T) {
	now := time.Now()
	qualifying := EventStatusQUALIFYING
	reqBody := PostEventsV1JSONRequestBody{
		Name:                  "Explicit Phase Event",
		StartTime:             now,
		EndTime:               now.Add(time.Hour),
		RegistrationCloseTime: now,
		RegistrationOptions:   []EventRegistrationOption{{RegistrationType: ByIndividual, Price: Money{Amount: 5000, Currency: "USD"}}},
		Status:                &qualifying,
	}
	mock := &mockDB{
		CreateEventFunc: func(ctx context.Context, event events.Event) error {
			assert.Equal(t, events.EventPhaseQualifying, event.Phase)
			return nil
		},
	}
	api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

	resp, err := api.PostEventsV1(ctxWithLogger(context.Background(), noopLogger), PostEventsV1RequestObject{Body: &reqBody})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1200JSONResponse:
		require.NotNil(t, r.Status)
		assert.Equal(t, EventStatusQUALIFYING, *r.Status)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestPostEventsAllowsExplicitFinalizedBackfill(t *testing.T) {
	now := time.Now()
	finalized := EventStatusFINALIZED
	reqBody := PostEventsV1JSONRequestBody{
		Name:                  "Backfilled Event",
		StartTime:             now,
		EndTime:               now.Add(time.Hour),
		RegistrationCloseTime: now,
		RegistrationOptions:   []EventRegistrationOption{{RegistrationType: ByIndividual, Price: Money{Amount: 5000, Currency: "USD"}}},
		Status:                &finalized,
	}
	mock := &mockDB{
		CreateEventFunc: func(ctx context.Context, event events.Event) error {
			assert.Equal(t, events.EventPhaseFinalized, event.Phase)
			return nil
		},
	}
	api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

	resp, err := api.PostEventsV1(ctxWithLogger(context.Background(), noopLogger), PostEventsV1RequestObject{Body: &reqBody})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1200JSONResponse:
		require.NotNil(t, r.Status)
		assert.Equal(t, EventStatusFINALIZED, *r.Status)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestPatchEventsPhaseTransitions(t *testing.T) {
	newEventBody := func(status *EventStatus) Event {
		now := time.Now()
		return Event{
			Name:                  "E",
			StartTime:             now,
			EndTime:               now.Add(time.Hour),
			RegistrationCloseTime: now,
			RegistrationOptions:   []EventRegistrationOption{{RegistrationType: ByIndividual, Price: Money{Amount: 5000, Currency: "USD"}}},
			Status:                status,
			SignUpStats:           &SignUpStats{},
		}
	}

	t.Run("nil status preserves existing", func(t *testing.T) {
		eventID := uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return events.Event{ID: eventID, Version: 1, Name: "E", Phase: events.EventPhaseQualifying, TimeZone: time.UTC}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event events.Event) error { return nil },
		}
		api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

		body := newEventBody(nil)
		resp, err := api.PatchEventsV1Id(ctxWithLogger(context.Background(), noopLogger), PatchEventsV1IdRequestObject{Id: eventID, Body: &body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PatchEventsV1Id200JSONResponse:
			require.NotNil(t, r.Event.Status)
			assert.Equal(t, EventStatusQUALIFYING, *r.Event.Status)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("forward transition succeeds", func(t *testing.T) {
		eventID := uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return events.Event{ID: eventID, Version: 1, Name: "E", Phase: events.EventPhaseSetup, TimeZone: time.UTC}, nil
			},
			UpdateEventFunc: func(ctx context.Context, event events.Event) error { return nil },
		}
		api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

		body := newEventBody(ptrStatus(EventStatusQUALIFYING))
		resp, err := api.PatchEventsV1Id(ctxWithLogger(context.Background(), noopLogger), PatchEventsV1IdRequestObject{Id: eventID, Body: &body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PatchEventsV1Id200JSONResponse:
			assert.Equal(t, EventStatusQUALIFYING, *r.Event.Status)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("PATCH cannot enter PLAYOFFS", func(t *testing.T) {
		eventID := uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return events.Event{ID: eventID, Version: 1, Name: "E", Phase: events.EventPhaseQualifying, TimeZone: time.UTC}, nil
			},
		}
		api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

		body := newEventBody(ptrStatus(EventStatusPLAYOFFS))
		resp, err := api.PatchEventsV1Id(ctxWithLogger(context.Background(), noopLogger), PatchEventsV1IdRequestObject{Id: eventID, Body: &body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PatchEventsV1Id400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("backward transition returns 400", func(t *testing.T) {
		eventID := uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return events.Event{ID: eventID, Version: 1, Name: "E", Phase: events.EventPhaseFinalized, TimeZone: time.UTC}, nil
			},
		}
		api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

		body := newEventBody(ptrStatus(EventStatusSETUP))
		resp, err := api.PatchEventsV1Id(ctxWithLogger(context.Background(), noopLogger), PatchEventsV1IdRequestObject{Id: eventID, Body: &body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PatchEventsV1Id400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("invalid status value returns 400", func(t *testing.T) {
		eventID := uuid.New()
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return events.Event{ID: eventID, Version: 1, Name: "E", Phase: events.EventPhaseSetup, TimeZone: time.UTC}, nil
			},
		}
		api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

		bogus := EventStatus("BOGUS")
		body := newEventBody(&bogus)
		resp, err := api.PatchEventsV1Id(ctxWithLogger(context.Background(), noopLogger), PatchEventsV1IdRequestObject{Id: eventID, Body: &body})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PatchEventsV1Id400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}

func ptrStatus(s EventStatus) *EventStatus {
	return &s
}

func TestEventPhaseConverters(t *testing.T) {
	t.Run("round trip", func(t *testing.T) {
		for _, tc := range []struct {
			domain events.EventPhase
			api    EventStatus
		}{
			{events.EventPhaseSetup, EventStatusSETUP},
			{events.EventPhaseQualifying, EventStatusQUALIFYING},
			{events.EventPhasePlayoffs, EventStatusPLAYOFFS},
			{events.EventPhaseFinalized, EventStatusFINALIZED},
		} {
			got, err := eventStatusToApiStatus(tc.domain)
			require.NoError(t, err)
			assert.Equal(t, tc.api, got)

			back, err := apiStatusToEventPhase(tc.api)
			require.NoError(t, err)
			assert.Equal(t, tc.domain, back)
		}
	})

	t.Run("unknown values error", func(t *testing.T) {
		_, err := eventStatusToApiStatus(events.EventPhase("BOGUS"))
		assert.Error(t, err)
		_, err = apiStatusToEventPhase(EventStatus("BOGUS"))
		assert.Error(t, err)
	})

	t.Run("event round trip preserves phase", func(t *testing.T) {
		now := time.Now()
		domain := events.Event{
			ID:                    uuid.New(),
			Version:               1,
			Name:                  "E",
			TimeZone:              time.UTC,
			StartTime:             now,
			EndTime:               now.Add(time.Hour),
			RegistrationCloseTime: now,
			RegistrationOptions:   []events.EventRegistrationOption{{RegType: events.BY_TEAM, Price: money.New(1000, "USD")}},
			Phase:                 events.EventPhaseQualifying,
		}
		apiEvent, err := eventToApiEvent(domain)
		require.NoError(t, err)
		require.NotNil(t, apiEvent.Status)
		assert.Equal(t, EventStatusQUALIFYING, *apiEvent.Status)
	})
}

func TestPostEventsRejectsInvalidStatus(t *testing.T) {
	now := time.Now()
	bogus := EventStatus("BOGUS")
	reqBody := PostEventsV1JSONRequestBody{
		Name:                  "Bogus Phase Event",
		StartTime:             now,
		EndTime:               now.Add(time.Hour),
		RegistrationCloseTime: now,
		RegistrationOptions:   []EventRegistrationOption{{RegistrationType: ByIndividual, Price: Money{Amount: 5000, Currency: "USD"}}},
		Status:                &bogus,
	}
	mock := &mockDB{
		CreateEventFunc: func(ctx context.Context, event events.Event) error {
			t.Fatal("CreateEvent should not be called for invalid status")
			return nil
		},
	}
	api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

	resp, err := api.PostEventsV1(ctxWithLogger(context.Background(), noopLogger), PostEventsV1RequestObject{Body: &reqBody})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1400JSONResponse:
		assert.Equal(t, InvalidBody, r.Code)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}

func TestPatchEventsFinalizePrecondition(t *testing.T) {
	eventID := uuid.New()

	newEventBody := func(status *EventStatus) Event {
		now := time.Now()
		return Event{
			Name:                  "E",
			StartTime:             now,
			EndTime:               now.Add(time.Hour),
			RegistrationCloseTime: now,
			RegistrationOptions:   []EventRegistrationOption{{RegistrationType: ByIndividual, Price: Money{Amount: 5000, Currency: "USD"}}},
			Status:                status,
			SignUpStats:           &SignUpStats{},
		}
	}

	newAPI := func(mock *mockDB) *API {
		return NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })
	}

	t.Run("resolved games allow FINALIZED", func(t *testing.T) {
		var updated bool
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return events.Event{ID: eventID, Version: 1, Name: "E", Phase: events.EventPhaseQualifying, TimeZone: time.UTC}, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
				return []games.Game{
					{EventID: eventID, GameNo: 1, Status: games.GameStatusCompleted},
					{EventID: eventID, GameNo: 2, Status: games.GameStatusForfeit},
					{EventID: eventID, GameNo: 3, Status: games.GameStatusBye},
					{EventID: eventID, GameNo: 4, Status: games.GameStatusCancelled},
				}, nil
			},
			FinalizeEventFunc: func(ctx context.Context, event events.Event, expectedVersion int, expectedPhase events.EventPhase, standings games.FinalStandings, results []circuits.TeamEventResult) error {
				updated = true
				assert.Equal(t, events.EventPhaseFinalized, event.Phase)
				assert.Equal(t, 1, expectedVersion)
				assert.Equal(t, events.EventPhaseQualifying, expectedPhase)
				return nil
			},
		}

		resp, err := newAPI(mock).PatchEventsV1Id(ctxWithLogger(context.Background(), noopLogger),
			PatchEventsV1IdRequestObject{Id: eventID, Body: func() *Event { b := newEventBody(ptrStatus(EventStatusFINALIZED)); return &b }()})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PatchEventsV1Id200JSONResponse:
			require.NotNil(t, r.Event.Status)
			assert.Equal(t, EventStatusFINALIZED, *r.Event.Status)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.True(t, updated)
	})

	cases := []struct {
		name    string
		games   []games.Game
		message string
	}{
		{
			name: "scheduled game blocks",
			games: []games.Game{
				{EventID: eventID, GameNo: 5, Status: games.GameStatusScheduled},
			},
			message: "game 5 (SCHEDULED)",
		},
		{
			name: "in-progress game blocks",
			games: []games.Game{
				{EventID: eventID, GameNo: 6, Status: games.GameStatusInProgress},
				{EventID: eventID, GameNo: 7, Status: games.GameStatusScheduled},
			},
			message: "2 unresolved game(s)",
		},
		{
			name:    "zero games blocks",
			games:   nil,
			message: "no games",
		},
		{
			name: "cancelled playoff game blocks",
			games: []games.Game{
				{EventID: eventID, GameNo: 8, Status: games.GameStatusCancelled, Phase: games.GamePhasePlayoff},
			},
			message: "game 8 (CANCELLED)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var updated bool
			mock := &mockDB{
				GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
					return events.Event{ID: eventID, Version: 1, Name: "E", Phase: events.EventPhaseQualifying, TimeZone: time.UTC}, nil
				},
				ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
					return tc.games, nil
				},
				FinalizeEventFunc: func(ctx context.Context, event events.Event, expectedVersion int, expectedPhase events.EventPhase, standings games.FinalStandings, results []circuits.TeamEventResult) error {
					updated = true
					return nil
				},
			}

			resp, err := newAPI(mock).PatchEventsV1Id(ctxWithLogger(context.Background(), noopLogger),
				PatchEventsV1IdRequestObject{Id: eventID, Body: func() *Event { b := newEventBody(ptrStatus(EventStatusFINALIZED)); return &b }()})
			require.NoError(t, err)
			switch r := resp.(type) {
			case PatchEventsV1Id409JSONResponse:
				assert.Equal(t, Conflict, r.Code)
				assert.Contains(t, r.Message, tc.message)
			default:
				t.Fatalf("unexpected response type: %T", resp)
			}
			assert.False(t, updated, "a refused finalize must not write the event")
		})
	}

	t.Run("already FINALIZED re-patch does not require games", func(t *testing.T) {
		var updated bool
		mock := &mockDB{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (events.Event, error) {
				return events.Event{ID: eventID, Version: 1, Name: "E", Phase: events.EventPhaseFinalized, TimeZone: time.UTC}, nil
			},
			ListGamesForEventFunc: func(ctx context.Context, id uuid.UUID) ([]games.Game, error) {
				t.Fatal("an already-FINALIZED event must not load games")
				return nil, nil
			},
			UpdateEventFunc: func(ctx context.Context, event events.Event) error {
				updated = true
				return nil
			},
		}

		resp, err := newAPI(mock).PatchEventsV1Id(ctxWithLogger(context.Background(), noopLogger),
			PatchEventsV1IdRequestObject{Id: eventID, Body: func() *Event { b := newEventBody(ptrStatus(EventStatusFINALIZED)); return &b }()})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PatchEventsV1Id200JSONResponse:
			require.NotNil(t, r.Event.Status)
			assert.Equal(t, EventStatusFINALIZED, *r.Event.Status)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
		assert.True(t, updated)
	})
}

func TestPostEventsRejectsPlayoffsPhase(t *testing.T) {
	now := time.Now()
	playoffs := EventStatusPLAYOFFS
	reqBody := PostEventsV1JSONRequestBody{
		Name:                  "Direct Playoffs Event",
		StartTime:             now,
		EndTime:               now.Add(time.Hour),
		RegistrationCloseTime: now,
		RegistrationOptions:   []EventRegistrationOption{{RegistrationType: ByIndividual, Price: Money{Amount: 5000, Currency: "USD"}}},
		Status:                &playoffs,
	}
	mock := &mockDB{
		CreateEventFunc: func(ctx context.Context, event events.Event) error {
			t.Fatal("CreateEvent must not run for a direct PLAYOFFS create")
			return nil
		},
	}
	api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

	resp, err := api.PostEventsV1(ctxWithLogger(context.Background(), noopLogger), PostEventsV1RequestObject{Body: &reqBody})
	require.NoError(t, err)
	switch r := resp.(type) {
	case PostEventsV1400JSONResponse:
		assert.Equal(t, InvalidBody, r.Code)
	default:
		t.Fatalf("unexpected response type: %T", resp)
	}
}
