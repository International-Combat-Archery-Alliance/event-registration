package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/ptr"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testAPICircuit() circuits.Circuit {
	return circuits.Circuit{
		ID:            uuid.MustParse("22222222-2222-2222-2222-222222222222"),
		Version:       4,
		Name:          "New England Circuit",
		Description:   "A regional series.",
		StartDate:     time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
		EndDate:       time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
		DefaultPoints: circuits.PointsPerPosition{1: 100, 2: 80},
	}
}

func testAPICircuitEvent(circuitID uuid.UUID) events.Event {
	return events.Event{
		ID:                    uuid.MustParse("33333333-3333-3333-3333-333333333333"),
		Version:               2,
		Name:                  "Spring Tournament",
		TimeZone:              time.UTC,
		StartTime:             time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC),
		EndTime:               time.Date(2026, 4, 1, 18, 0, 0, 0, time.UTC),
		RegistrationCloseTime: time.Date(2026, 3, 30, 12, 0, 0, 0, time.UTC),
		Phase:                 events.EventPhaseQualifying,
		CircuitID:             &circuitID,
	}
}

func TestCircuitsMuxRoutes(t *testing.T) {
	circuit := testAPICircuit()
	circuitEvent := testAPICircuitEvent(circuit.ID)
	var gotCircuitID uuid.UUID
	mock := &mockDB{
		GetCircuitFunc: func(_ context.Context, id uuid.UUID, _ circuits.ReadConsistency) (circuits.Circuit, error) {
			gotCircuitID = id
			return circuit, nil
		},
		ListCircuitsFunc: func(_ context.Context) ([]circuits.Circuit, error) {
			return []circuits.Circuit{circuit}, nil
		},
		ListEventsForCircuitFunc: func(_ context.Context, circuitID uuid.UUID) ([]events.Event, error) {
			assert.Equal(t, circuit.ID, circuitID)
			return []events.Event{circuitEvent}, nil
		},
	}
	api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })

	var handler http.Handler
	require.NotPanics(t, func() {
		handler = newFullMuxHandler(t, api)
	}, "registering the full generated route table on net/http.ServeMux must not panic")

	t.Run("circuit detail request reaches the handler", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/events/v1/circuits/by-id/"+circuit.ID.String(), nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, circuit.ID, gotCircuitID)

		var body struct {
			Circuit Circuit `json:"circuit"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.NotNil(t, body.Circuit.Id)
		assert.Equal(t, circuit.ID, *body.Circuit.Id)
		require.NotNil(t, body.Circuit.Events)
		require.Len(t, *body.Circuit.Events, 1)
		assert.Equal(t, circuitEvent.ID, *(*body.Circuit.Events)[0].Id)
		require.NotNil(t, (*body.Circuit.Events)[0].CircuitId)
		assert.Equal(t, circuit.ID, *(*body.Circuit.Events)[0].CircuitId)
	})

	t.Run("circuit standings request reaches the handler", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/events/v1/circuits/by-id/"+circuit.ID.String()+"/standings", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var body struct {
			Standings []CircuitStanding `json:"standings"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Empty(t, body.Standings)
	})

	t.Run("circuit list request reaches the handler", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/events/v1/circuits", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var body struct {
			Circuits []Circuit `json:"circuits"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Len(t, body.Circuits, 1)
		assert.Equal(t, circuit.Name, body.Circuits[0].Name)
		assert.Nil(t, body.Circuits[0].Events)
	})
}

func TestCircuitsThroughShippedValidator(t *testing.T) {
	newHandler := func(t *testing.T, mock *mockDB) http.Handler {
		t.Helper()
		api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })
		return newFullMuxHandler(t, api)
	}

	postCircuit := func(t *testing.T, handler http.Handler, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/events/v1/circuits", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+generateTestToken("admin@example.com", true))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	const createBody = `{"name":"Spring Circuit","startDate":"2026-03-01T00:00:00Z","endDate":"2026-10-01T00:00:00Z","defaultPoints":{"1":100,"2":80}}`

	t.Run("admin create succeeds", func(t *testing.T) {
		var created circuits.Circuit
		mock := &mockDB{
			CreateCircuitFunc: func(_ context.Context, circuit circuits.Circuit) error {
				created = circuit
				return nil
			},
		}
		rec := postCircuit(t, newHandler(t, mock), createBody)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, "Spring Circuit", created.Name)
		assert.Equal(t, circuits.PointsPerPosition{1: 100, 2: 80}, created.DefaultPoints)
	})

	t.Run("public list does not require a token", func(t *testing.T) {
		mock := &mockDB{
			ListCircuitsFunc: func(_ context.Context) ([]circuits.Circuit, error) {
				return []circuits.Circuit{testAPICircuit()}, nil
			},
		}
		req := httptest.NewRequest(http.MethodGet, "/events/v1/circuits", nil)
		rec := httptest.NewRecorder()
		newHandler(t, mock).ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})

	t.Run("public detail does not require a token", func(t *testing.T) {
		circuit := testAPICircuit()
		mock := &mockDB{
			GetCircuitFunc: func(_ context.Context, _ uuid.UUID, _ circuits.ReadConsistency) (circuits.Circuit, error) {
				return circuit, nil
			},
		}
		req := httptest.NewRequest(http.MethodGet, "/events/v1/circuits/by-id/"+circuit.ID.String(), nil)
		rec := httptest.NewRecorder()
		newHandler(t, mock).ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})

	t.Run("public standings does not require a token", func(t *testing.T) {
		circuit := testAPICircuit()
		mock := &mockDB{
			GetCircuitFunc: func(_ context.Context, _ uuid.UUID, _ circuits.ReadConsistency) (circuits.Circuit, error) {
				return circuit, nil
			},
		}
		req := httptest.NewRequest(http.MethodGet, "/events/v1/circuits/by-id/"+circuit.ID.String()+"/standings", nil)
		rec := httptest.NewRecorder()
		newHandler(t, mock).ServeHTTP(rec, req)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	})

	t.Run("malformed circuit id is a 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/events/v1/circuits/by-id/not-a-uuid", nil)
		rec := httptest.NewRecorder()
		newHandler(t, &mockDB{}).ServeHTTP(rec, req)

		require.Equal(t, http.StatusBadRequest, rec.Code)
	})
}

func TestCircuitStatusDerived(t *testing.T) {
	circuit := testAPICircuit()
	eventWithPhase := func(phase events.EventPhase) events.Event {
		e := testAPICircuitEvent(circuit.ID)
		e.Phase = phase
		return e
	}

	tests := []struct {
		name       string
		events     []events.Event
		wantStatus CircuitStatus
	}{
		{
			name:       "no events is PLANNED",
			events:     nil,
			wantStatus: CircuitStatusPLANNED,
		},
		{
			name: "any unfinalized event is ACTIVE",
			events: []events.Event{
				eventWithPhase(events.EventPhaseSetup),
				eventWithPhase(events.EventPhaseQualifying),
				eventWithPhase(events.EventPhaseFinalized),
			},
			wantStatus: CircuitStatusACTIVE,
		},
		{
			name: "empty phase normalizes to setup and is ACTIVE",
			events: []events.Event{
				eventWithPhase(""),
				eventWithPhase(events.EventPhaseFinalized),
			},
			wantStatus: CircuitStatusACTIVE,
		},
		{
			name: "all events finalized is COMPLETED",
			events: []events.Event{
				eventWithPhase(events.EventPhaseFinalized),
				eventWithPhase(events.EventPhaseFinalized),
			},
			wantStatus: CircuitStatusCOMPLETED,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockDB{
				GetCircuitFunc: func(_ context.Context, _ uuid.UUID, _ circuits.ReadConsistency) (circuits.Circuit, error) {
					return circuit, nil
				},
				ListEventsForCircuitFunc: func(_ context.Context, circuitID uuid.UUID) ([]events.Event, error) {
					assert.Equal(t, circuit.ID, circuitID)
					return tt.events, nil
				},
			}
			rec := doCircuitRequest(newCircuitTestHandler(t, mock), http.MethodGet, "/events/v1/circuits/by-id/"+circuit.ID.String(), "", "")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

			var body struct {
				Circuit Circuit `json:"circuit"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, tt.wantStatus, body.Circuit.Status)
		})
	}
}

func TestCircuitImageNameRoundTrip(t *testing.T) {
	t.Run("create maps the image name to the domain and response", func(t *testing.T) {
		var created circuits.Circuit
		mock := &mockDB{
			CreateCircuitFunc: func(_ context.Context, circuit circuits.Circuit) error {
				created = circuit
				return nil
			},
		}
		body := `{"name":"Spring Circuit","startDate":"2026-03-01T00:00:00Z","endDate":"2026-10-01T00:00:00Z","defaultPoints":{"1":100},"imageName":"spring-circuit.jpg"}`
		rec := doCircuitRequest(newCircuitTestHandler(t, mock), http.MethodPost, "/events/v1/circuits", body, generateTestToken("admin@example.com", true))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NotNil(t, created.ImageName)
		assert.Equal(t, "spring-circuit.jpg", *created.ImageName)

		var resp Circuit
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.NotNil(t, resp.ImageName)
		assert.Equal(t, "spring-circuit.jpg", *resp.ImageName)
	})

	t.Run("patch sets and clears the image name", func(t *testing.T) {
		circuit := testAPICircuit()
		mock := &mockDB{
			GetCircuitFunc: func(_ context.Context, _ uuid.UUID, _ circuits.ReadConsistency) (circuits.Circuit, error) {
				return circuit, nil
			},
			UpdateCircuitFunc: func(_ context.Context, circuit circuits.Circuit, _ int) (circuits.Circuit, error) {
				return circuit, nil
			},
		}
		handler := newCircuitTestHandler(t, mock)
		path := "/events/v1/circuits/by-id/" + circuit.ID.String()
		token := generateTestToken("admin@example.com", true)

		rec := doCircuitRequest(handler, http.MethodPatch, path, `{"version":4,"imageName":"new-logo.jpg"}`, token)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var resp Circuit
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.NotNil(t, resp.ImageName)
		assert.Equal(t, "new-logo.jpg", *resp.ImageName)

		rec = doCircuitRequest(handler, http.MethodPatch, path, `{"version":4,"imageName":""}`, token)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		resp = Circuit{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Nil(t, resp.ImageName)
		assert.NotContains(t, rec.Body.String(), "imageName")
	})
}

func TestCircuitRulesDocLinkRoundTrip(t *testing.T) {
	handler := func(t *testing.T, mock *mockDB) http.Handler {
		t.Helper()
		return newCircuitTestHandler(t, mock)
	}
	token := generateTestToken("admin@example.com", true)

	t.Run("create maps the rules doc link to the domain and response", func(t *testing.T) {
		var created circuits.Circuit
		mock := &mockDB{
			CreateCircuitFunc: func(_ context.Context, circuit circuits.Circuit) error {
				created = circuit
				return nil
			},
		}
		body := `{"name":"Spring Circuit","startDate":"2026-03-01T00:00:00Z","endDate":"2026-10-01T00:00:00Z","defaultPoints":{"1":100},"rulesDocLink":"https://example.com/rules"}`
		rec := doCircuitRequest(handler(t, mock), http.MethodPost, "/events/v1/circuits", body, token)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NotNil(t, created.RulesDocLink)
		assert.Equal(t, "https://example.com/rules", *created.RulesDocLink)

		assert.Contains(t, rec.Body.String(), `"rulesDocLink":"https://example.com/rules"`)
		var resp Circuit
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.NotNil(t, resp.RulesDocLink)
		assert.Equal(t, "https://example.com/rules", *resp.RulesDocLink)
	})

	t.Run("get returns the rules doc link", func(t *testing.T) {
		circuit := testAPICircuit()
		circuit.RulesDocLink = ptr.String("https://example.com/rules")
		mock := &mockDB{
			GetCircuitFunc: func(_ context.Context, _ uuid.UUID, _ circuits.ReadConsistency) (circuits.Circuit, error) {
				return circuit, nil
			},
			ListEventsForCircuitFunc: func(_ context.Context, _ uuid.UUID) ([]events.Event, error) {
				return nil, nil
			},
		}
		rec := doCircuitRequest(handler(t, mock), http.MethodGet, "/events/v1/circuits/by-id/"+circuit.ID.String(), "", "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"rulesDocLink":"https://example.com/rules"`)
		var body struct {
			Circuit Circuit `json:"circuit"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.NotNil(t, body.Circuit.RulesDocLink)
		assert.Equal(t, "https://example.com/rules", *body.Circuit.RulesDocLink)
	})

	t.Run("patch sets and clears the rules doc link", func(t *testing.T) {
		circuit := testAPICircuit()
		mock := &mockDB{
			GetCircuitFunc: func(_ context.Context, _ uuid.UUID, _ circuits.ReadConsistency) (circuits.Circuit, error) {
				return circuit, nil
			},
			UpdateCircuitFunc: func(_ context.Context, circuit circuits.Circuit, _ int) (circuits.Circuit, error) {
				return circuit, nil
			},
		}
		h := handler(t, mock)
		path := "/events/v1/circuits/by-id/" + circuit.ID.String()

		rec := doCircuitRequest(h, http.MethodPatch, path, `{"version":4,"rulesDocLink":"https://example.com/new-rules"}`, token)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"rulesDocLink":"https://example.com/new-rules"`)
		var resp Circuit
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		require.NotNil(t, resp.RulesDocLink)
		assert.Equal(t, "https://example.com/new-rules", *resp.RulesDocLink)

		rec = doCircuitRequest(h, http.MethodPatch, path, `{"version":4,"rulesDocLink":""}`, token)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		resp = Circuit{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Nil(t, resp.RulesDocLink)
		assert.NotContains(t, rec.Body.String(), "rulesDocLink")
	})
}

func TestCircuitHandlerErrors(t *testing.T) {
	newAPI := func(mock *mockDB) *API {
		return NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })
	}

	t.Run("create rejects empty default points", func(t *testing.T) {
		reqBody := CircuitCreateRequest{
			Name:          "Spring Circuit",
			StartDate:     timeFixture(),
			EndDate:       timeFixture().Add(time.Hour),
			DefaultPoints: CircuitPoints{},
		}
		resp, err := newAPI(&mockDB{}).PostEventsV1Circuits(ctxWithLogger(context.Background(), noopLogger), PostEventsV1CircuitsRequestObject{Body: &reqBody})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PostEventsV1Circuits400JSONResponse:
			assert.Equal(t, InvalidBody, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("get missing circuit is a 404", func(t *testing.T) {
		mock := &mockDB{
			GetCircuitFunc: func(_ context.Context, _ uuid.UUID, _ circuits.ReadConsistency) (circuits.Circuit, error) {
				return circuits.Circuit{}, circuits.NewCircuitDoesNotExistError("missing", nil)
			},
		}
		resp, err := newAPI(mock).GetEventsV1CircuitsByIdCircuitId(ctxWithLogger(context.Background(), noopLogger), GetEventsV1CircuitsByIdCircuitIdRequestObject{CircuitId: uuid.New()})
		require.NoError(t, err)
		switch r := resp.(type) {
		case GetEventsV1CircuitsByIdCircuitId404JSONResponse:
			assert.Equal(t, NotFound, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})

	t.Run("patch version conflict is a 409", func(t *testing.T) {
		mock := &mockDB{
			GetCircuitFunc: func(_ context.Context, _ uuid.UUID, _ circuits.ReadConsistency) (circuits.Circuit, error) {
				return testAPICircuit(), nil
			},
			UpdateCircuitFunc: func(_ context.Context, circuit circuits.Circuit, _ int) (circuits.Circuit, error) {
				return circuits.Circuit{}, circuits.NewVersionConflictError("stale", nil)
			},
		}
		reqBody := CircuitUpdateRequest{Version: 1}
		resp, err := newAPI(mock).PatchEventsV1CircuitsByIdCircuitId(ctxWithLogger(context.Background(), noopLogger), PatchEventsV1CircuitsByIdCircuitIdRequestObject{
			CircuitId: testAPICircuit().ID,
			Body:      &reqBody,
		})
		require.NoError(t, err)
		switch r := resp.(type) {
		case PatchEventsV1CircuitsByIdCircuitId409JSONResponse:
			assert.Equal(t, Conflict, r.Code)
		default:
			t.Fatalf("unexpected response type: %T", resp)
		}
	})
}
