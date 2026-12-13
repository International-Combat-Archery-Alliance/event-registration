package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const circuitCreateBody = `{"name":"Spring Circuit","startDate":"2026-03-01T00:00:00Z","endDate":"2026-10-01T00:00:00Z","defaultPoints":{"1":100,"2":80}}`

// circuitEventPatchBody returns a complete Event PATCH body assigning the event
// to circuitID. extraProperties is placed inside the object after circuitId and
// must start with a comma when non-empty.
func circuitEventPatchBody(circuitID uuid.UUID, extraProperties string) string {
	return `{
		"name": "Spring Tournament",
		"location": {
			"name": "Test Venue",
			"address": {
				"street": "123 Main St",
				"city": "Anytown",
				"state": "CA",
				"postalCode": "90210",
				"country": "USA"
			}
		},
		"startTime": "2026-04-01T12:00:00.000Z",
		"endTime": "2026-04-01T18:00:00.000Z",
		"registrationCloseTime": "2026-03-30T12:00:00.000Z",
		"registrationOptions": [
			{"registrationType": "ByIndividual", "price": {"currency": "USD", "amount": 0}}
		],
		"allowedTeamSizeRange": {"min": 1, "max": 5},
		"circuitId": "` + circuitID.String() + `"` + extraProperties + `
	}`
}

func newCircuitTestHandler(t *testing.T, mock *mockDB) http.Handler {
	t.Helper()
	api := NewAPI(mock, noopLogger, LOCAL, newTestTokenValidator(), &mockCaptchaValidator{}, &mockEmailSender{}, &mockSubscriberManager{}, &mockCheckoutManager{}, func(context.Context) error { return nil })
	return newFullMuxHandler(t, api)
}

func doCircuitRequest(handler http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestCircuitMutationsRequireAdmin(t *testing.T) {
	circuit := testAPICircuit()
	eventID := uuid.MustParse("44444444-4444-4444-4444-444444444444")

	newHandler := func(t *testing.T, called *bool) http.Handler {
		t.Helper()
		updated := circuit
		updated.Version = circuit.Version + 1
		mock := &mockDB{
			CreateCircuitFunc: func(context.Context, circuits.Circuit) error {
				*called = true
				return nil
			},
			GetCircuitFunc: func(context.Context, uuid.UUID, circuits.ReadConsistency) (circuits.Circuit, error) {
				*called = true
				return circuit, nil
			},
			UpdateCircuitFunc: func(context.Context, circuits.Circuit, int) (circuits.Circuit, error) {
				*called = true
				return updated, nil
			},
			UpdateEventFunc: func(context.Context, events.Event) error {
				*called = true
				return nil
			},
		}
		return newCircuitTestHandler(t, mock)
	}

	mutations := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{
			name:   "create circuit",
			method: http.MethodPost,
			path:   "/events/v1/circuits",
			body:   circuitCreateBody,
		},
		{
			name:   "update circuit",
			method: http.MethodPatch,
			path:   "/events/v1/circuits/by-id/" + circuit.ID.String(),
			body:   `{"version":4}`,
		},
		{
			name:   "assign event to circuit",
			method: http.MethodPatch,
			path:   "/events/v1/" + eventID.String(),
			body:   circuitEventPatchBody(circuit.ID, ""),
		},
	}

	callers := []struct {
		name       string
		token      string
		wantStatus int
		wantCalled bool
	}{
		{
			name:       "admin",
			token:      generateTestToken("admin@example.com", true),
			wantStatus: http.StatusOK,
			wantCalled: true,
		},
		{
			name:       "non-admin",
			token:      generateTestToken("user@example.com", false),
			wantStatus: http.StatusUnauthorized,
		},
		{
			name:       "anonymous",
			wantStatus: http.StatusUnauthorized,
		},
	}

	for _, mutation := range mutations {
		for _, caller := range callers {
			t.Run(mutation.name+" as "+caller.name, func(t *testing.T) {
				var called bool
				rec := doCircuitRequest(newHandler(t, &called), mutation.method, mutation.path, mutation.body, caller.token)
				require.Equal(t, caller.wantStatus, rec.Code, rec.Body.String())
				assert.Equal(t, caller.wantCalled, called)
			})
		}
	}
}

func TestCircuitMalformedRequests(t *testing.T) {
	circuit := testAPICircuit()
	eventID := uuid.MustParse("44444444-4444-4444-4444-444444444444")
	handler := newCircuitTestHandler(t, &mockDB{})
	adminToken := generateTestToken("admin@example.com", true)
	circuitPath := "/events/v1/circuits/by-id/" + circuit.ID.String()

	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{
			name:   "malformed circuit id on update",
			method: http.MethodPatch,
			path:   "/events/v1/circuits/by-id/not-a-uuid",
			body:   `{"version":1}`,
		},
		{
			name:   "malformed json on create",
			method: http.MethodPost,
			path:   "/events/v1/circuits",
			body:   `{`,
		},
		{
			name:   "malformed json on update",
			method: http.MethodPatch,
			path:   circuitPath,
			body:   `{`,
		},
		{
			name:   "non-integer default points on create",
			method: http.MethodPost,
			path:   "/events/v1/circuits",
			body:   `{"name":"Spring Circuit","startDate":"2026-03-01T00:00:00Z","endDate":"2026-10-01T00:00:00Z","defaultPoints":{"1":1.5}}`,
		},
		{
			name:   "non-integer circuit points override on event update",
			method: http.MethodPatch,
			path:   "/events/v1/" + eventID.String(),
			body:   circuitEventPatchBody(circuit.ID, `, "circuitPointsOverride": {"1": 1.5}`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doCircuitRequest(handler, tc.method, tc.path, tc.body, adminToken)
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		})
	}
}

func TestCircuitPatchStaleVersionConflict(t *testing.T) {
	circuit := testAPICircuit()
	mutated := false
	mock := &mockDB{
		GetCircuitFunc: func(context.Context, uuid.UUID, circuits.ReadConsistency) (circuits.Circuit, error) {
			return circuit, nil
		},
		UpdateCircuitFunc: func(context.Context, circuits.Circuit, int) (circuits.Circuit, error) {
			mutated = true
			return circuit, nil
		},
	}
	handler := newCircuitTestHandler(t, mock)

	rec := doCircuitRequest(
		handler,
		http.MethodPatch,
		"/events/v1/circuits/by-id/"+circuit.ID.String(),
		`{"version":1,"name":"Renamed Circuit"}`,
		generateTestToken("admin@example.com", true),
	)

	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	var body Error
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, Conflict, body.Code)
	assert.False(t, mutated, "a stale-version patch must not reach the write")
}
