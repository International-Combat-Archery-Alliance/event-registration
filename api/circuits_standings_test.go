package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/ptr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCircuitStandingsHandler(t *testing.T) {
	newAPI := func(mock *mockDB) *API {
		return NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })
	}

	t.Run("returns rows in standings order", func(t *testing.T) {
		circuit := testAPICircuit()
		eventOne := uuid.MustParse("44444444-4444-4444-4444-444444444444")
		eventTwo := uuid.MustParse("55555555-5555-5555-5555-555555555555")
		orphanEvent := uuid.MustParse("99999999-9999-9999-9999-999999999999")
		teamAlpha := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
		teamBravo := uuid.MustParse("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
		teamOrphan := uuid.MustParse("cccccccc-cccc-cccc-cccc-cccccccccccc")

		mock := &mockDB{
			GetCircuitFunc: func(_ context.Context, id uuid.UUID, _ circuits.ReadConsistency) (circuits.Circuit, error) {
				require.Equal(t, circuit.ID, id)
				return circuit, nil
			},
			ListEventsForCircuitFunc: func(_ context.Context, circuitID uuid.UUID) ([]events.Event, error) {
				require.Equal(t, circuit.ID, circuitID)
				return []events.Event{{ID: eventOne}, {ID: eventTwo}}, nil
			},
			ListTeamEventResultsFunc: func(_ context.Context, circuitID uuid.UUID, _ circuits.ReadConsistency) ([]circuits.TeamEventResult, error) {
				require.Equal(t, circuit.ID, circuitID)
				return []circuits.TeamEventResult{
					{EventID: eventOne, TeamID: teamAlpha, FrozenTeamName: "Alpha", Placement: ptr.Int(1), Points: 100},
					{EventID: eventTwo, TeamID: teamAlpha, FrozenTeamName: "Alpha", Placement: ptr.Int(3), Points: 60},
					{EventID: eventOne, TeamID: teamBravo, FrozenTeamName: "Bravo", Placement: ptr.Int(2), Points: 80},
					{EventID: orphanEvent, TeamID: teamOrphan, FrozenTeamName: "Orphan", Placement: ptr.Int(1), Points: 500},
				}, nil
			},
		}

		resp, err := newAPI(mock).GetEventsV1CircuitsByIdCircuitIdStandings(
			ctxWithLogger(context.Background(), noopLogger),
			GetEventsV1CircuitsByIdCircuitIdStandingsRequestObject{CircuitId: circuit.ID},
		)
		require.NoError(t, err)
		assert.Equal(t, GetEventsV1CircuitsByIdCircuitIdStandings200JSONResponse{
			Standings: []CircuitStanding{
				{
					TeamId: teamAlpha, TeamName: "Alpha", Points: 160, BestPlacement: ptr.Int(1),
					Events: &[]CircuitStandingEvent{
						{EventId: eventOne, Placement: ptr.Int(1), Points: 100},
						{EventId: eventTwo, Placement: ptr.Int(3), Points: 60},
					},
				},
				{
					TeamId: teamBravo, TeamName: "Bravo", Points: 80, BestPlacement: ptr.Int(2),
					Events: &[]CircuitStandingEvent{
						{EventId: eventOne, Placement: ptr.Int(2), Points: 80},
					},
				},
			},
		}, resp)
	})

	t.Run("missing circuit is a 404", func(t *testing.T) {
		mock := &mockDB{
			GetCircuitFunc: func(_ context.Context, _ uuid.UUID, _ circuits.ReadConsistency) (circuits.Circuit, error) {
				return circuits.Circuit{}, circuits.NewCircuitDoesNotExistError("missing", nil)
			},
		}

		resp, err := newAPI(mock).GetEventsV1CircuitsByIdCircuitIdStandings(
			ctxWithLogger(context.Background(), noopLogger),
			GetEventsV1CircuitsByIdCircuitIdStandingsRequestObject{CircuitId: uuid.New()},
		)
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1CircuitsByIdCircuitIdStandings404JSONResponse:
			assert.Equal(t, NotFound, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("malformed circuit id is a 400", func(t *testing.T) {
		api := newAPI(&mockDB{})
		handler := newFullMuxHandler(t, api)

		req := httptest.NewRequest(http.MethodGet, "/events/v1/circuits/by-id/not-a-uuid/standings", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	})
}
