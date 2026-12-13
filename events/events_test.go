package events

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Rhymond/go-money"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/International-Combat-Archery-Alliance/event-registration/circuits"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/ptr"
	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
)

type mockRepository struct {
	GetEventFunc                   func(ctx context.Context, id uuid.UUID) (Event, error)
	GetEventConsistentFunc         func(ctx context.Context, id uuid.UUID) (Event, error)
	GetEventsFunc                  func(ctx context.Context, limit int32, cursor *string) (GetEventsResponse, error)
	CreateEventFunc                func(ctx context.Context, event Event) error
	UpdateEventFunc                func(ctx context.Context, event Event) error
	ListGamesForEventFunc          func(ctx context.Context, eventID uuid.UUID) ([]games.Game, error)
	ListParticipationsForEventFunc func(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error)
	GetTeamFunc                    func(ctx context.Context, id uuid.UUID) (teams.Team, error)
	ReplaceBracketFunc             func(ctx context.Context, eventID uuid.UUID, expectedVersion int, expectedPhase EventPhase, snapshot games.BracketSnapshot, lastGameNo int, bracket []games.Game) error
	GetBracketSnapshotFunc         func(ctx context.Context, eventID uuid.UUID) (games.BracketSnapshot, bool, error)
	FinalizeEventFunc              func(ctx context.Context, event Event, expectedVersion int, expectedPhase EventPhase, standings games.FinalStandings, results []circuits.TeamEventResult) error
	GetFinalStandingsFunc          func(ctx context.Context, eventID uuid.UUID, consistency circuits.ReadConsistency) (games.FinalStandings, bool, error)
	ListEventsForCircuitFunc       func(ctx context.Context, circuitID uuid.UUID) ([]Event, error)
}

func (m *mockRepository) GetEvent(ctx context.Context, id uuid.UUID) (Event, error) {
	return m.GetEventFunc(ctx, id)
}

func (m *mockRepository) GetEventConsistent(ctx context.Context, id uuid.UUID) (Event, error) {
	if m.GetEventConsistentFunc != nil {
		return m.GetEventConsistentFunc(ctx, id)
	}
	return m.GetEvent(ctx, id)
}

func (m *mockRepository) GetEvents(ctx context.Context, limit int32, cursor *string) (GetEventsResponse, error) {
	return m.GetEventsFunc(ctx, limit, cursor)
}

func (m *mockRepository) CreateEvent(ctx context.Context, event Event) error {
	return m.CreateEventFunc(ctx, event)
}

func (m *mockRepository) UpdateEvent(ctx context.Context, event Event) error {
	return m.UpdateEventFunc(ctx, event)
}

func (m *mockRepository) ListGamesForEvent(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
	if m.ListGamesForEventFunc != nil {
		return m.ListGamesForEventFunc(ctx, eventID)
	}
	return nil, nil
}

func (m *mockRepository) ListGamesForEventConsistent(ctx context.Context, eventID uuid.UUID) ([]games.Game, error) {
	return m.ListGamesForEvent(ctx, eventID)
}

func (m *mockRepository) ReplaceBracket(ctx context.Context, eventID uuid.UUID, expectedVersion int, expectedPhase EventPhase, snapshot games.BracketSnapshot, lastGameNo int, bracket []games.Game) error {
	if m.ReplaceBracketFunc != nil {
		return m.ReplaceBracketFunc(ctx, eventID, expectedVersion, expectedPhase, snapshot, lastGameNo, bracket)
	}
	return nil
}

func (m *mockRepository) GetBracketSnapshot(ctx context.Context, eventID uuid.UUID) (games.BracketSnapshot, bool, error) {
	if m.GetBracketSnapshotFunc != nil {
		return m.GetBracketSnapshotFunc(ctx, eventID)
	}
	return games.BracketSnapshot{}, false, nil
}

func (m *mockRepository) ListParticipationsForEventConsistent(ctx context.Context, eventID uuid.UUID) ([]teams.Participation, error) {
	if m.ListParticipationsForEventFunc != nil {
		return m.ListParticipationsForEventFunc(ctx, eventID)
	}
	return nil, nil
}

func (m *mockRepository) GetTeam(ctx context.Context, id uuid.UUID) (teams.Team, error) {
	if m.GetTeamFunc != nil {
		return m.GetTeamFunc(ctx, id)
	}
	return teams.Team{}, teams.NewTeamDoesNotExistError("team not found", nil)
}

func (m *mockRepository) FinalizeEvent(ctx context.Context, event Event, expectedVersion int, expectedPhase EventPhase, standings games.FinalStandings, results []circuits.TeamEventResult) error {
	if m.FinalizeEventFunc != nil {
		return m.FinalizeEventFunc(ctx, event, expectedVersion, expectedPhase, standings, results)
	}
	return nil
}

func (m *mockRepository) GetFinalStandings(ctx context.Context, eventID uuid.UUID, consistency circuits.ReadConsistency) (games.FinalStandings, bool, error) {
	if m.GetFinalStandingsFunc != nil {
		return m.GetFinalStandingsFunc(ctx, eventID, consistency)
	}
	return games.FinalStandings{}, false, nil
}

func (m *mockRepository) ListEventsForCircuit(ctx context.Context, circuitID uuid.UUID) ([]Event, error) {
	if m.ListEventsForCircuitFunc != nil {
		return m.ListEventsForCircuitFunc(ctx, circuitID)
	}
	return nil, nil
}

func TestUpdateEvent(t *testing.T) {
	// Test data setup
	eventID := uuid.New()
	startTime := time.Now().Add(24 * time.Hour)
	endTime := time.Now().Add(48 * time.Hour)
	regCloseTime := time.Now().Add(12 * time.Hour)
	location := Location{
		Name: "Test Venue",
		LocAddress: Address{
			Street:     "123 Main St",
			City:       "Test City",
			State:      "TS",
			PostalCode: "12345",
			Country:    "USA",
		},
	}
	rulesLink := "https://example.com/rules"
	imageName := "test-image.jpg"

	t.Run("successful update", func(t *testing.T) {
		tz, _ := time.LoadLocation("America/Denver")
		existingEvent := Event{
			ID:                 eventID,
			Version:            1,
			Name:               "Original Event",
			TimeZone:           tz,
			NumTeams:           5,
			NumRosteredPlayers: 25,
			NumTotalPlayers:    30,
		}

		updatedTz, _ := time.LoadLocation("Europe/Berlin")
		updatedEventData := Event{
			Name:                  "Updated Event Name",
			TimeZone:              updatedTz,
			EventLocation:         location,
			StartTime:             startTime,
			EndTime:               endTime,
			RegistrationCloseTime: regCloseTime,
			RegistrationOptions: []EventRegistrationOption{
				{RegType: BY_INDIVIDUAL, Price: money.New(5000, "USD")},
			},
			AllowedTeamSizeRange: Range{Min: 1, Max: 5},
			RulesDocLink:         &rulesLink,
			ImageName:            &imageName,
		}

		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				assert.Equal(t, eventID, id)
				return existingEvent, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				assert.Equal(t, eventID, event.ID)
				assert.Equal(t, 2, event.Version)
				assert.Equal(t, "Updated Event Name", event.Name)
				assert.Equal(t, "Europe/Berlin", event.TimeZone.String())
				assert.Equal(t, location, event.EventLocation)
				assert.Equal(t, startTime, event.StartTime)
				assert.Equal(t, endTime, event.EndTime)
				assert.Equal(t, regCloseTime, event.RegistrationCloseTime)
				assert.Equal(t, 1, len(event.RegistrationOptions))
				assert.Equal(t, BY_INDIVIDUAL, event.RegistrationOptions[0].RegType)
				assert.Equal(t, Range{Min: 1, Max: 5}, event.AllowedTeamSizeRange)
				assert.Equal(t, &rulesLink, event.RulesDocLink)
				assert.Equal(t, &imageName, event.ImageName)
				// Verify existing stats are preserved
				assert.Equal(t, 5, event.NumTeams)
				assert.Equal(t, 25, event.NumRosteredPlayers)
				assert.Equal(t, 30, event.NumTotalPlayers)
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, updatedEventData)

		assert.NoError(t, err)
		assert.Equal(t, eventID, result.ID)
		assert.Equal(t, 2, result.Version)
		assert.Equal(t, "Updated Event Name", result.Name)
		assert.Equal(t, "Europe/Berlin", result.TimeZone.String())
		assert.Equal(t, 5, result.NumTeams)
		assert.Equal(t, 25, result.NumRosteredPlayers)
		assert.Equal(t, 30, result.NumTotalPlayers)
	})

	t.Run("event does not exist", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{}, &Error{Reason: REASON_EVENT_DOES_NOT_EXIST}
			},
		}

		updatedEventData := Event{Name: "Test Event"}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, updatedEventData)

		assert.Error(t, err)
		assert.Equal(t, Event{}, result)
		var eventErr *Error
		assert.True(t, errors.As(err, &eventErr))
		assert.Equal(t, REASON_EVENT_DOES_NOT_EXIST, eventErr.Reason)
	})

	t.Run("GetEvent repository error", func(t *testing.T) {
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return Event{}, errors.New("database connection failed")
			},
		}

		updatedEventData := Event{Name: "Test Event"}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, updatedEventData)

		assert.Error(t, err)
		assert.Equal(t, Event{}, result)
		assert.Contains(t, err.Error(), "database connection failed")
	})

	t.Run("UpdateEvent repository error", func(t *testing.T) {
		existingEvent := Event{
			ID:      eventID,
			Version: 1,
			Name:    "Original Event",
		}

		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return existingEvent, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				return errors.New("update failed")
			},
		}

		updatedEventData := Event{Name: "Updated Event"}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, updatedEventData)

		assert.Error(t, err)
		assert.Equal(t, Event{}, result)
		assert.Contains(t, err.Error(), "update failed")
	})

	t.Run("version increment", func(t *testing.T) {
		existingEvent := Event{
			ID:      eventID,
			Version: 42,
			Name:    "Original Event",
		}

		var capturedEvent Event
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return existingEvent, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				capturedEvent = event
				return nil
			},
		}

		updatedEventData := Event{Name: "Updated Event"}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, updatedEventData)

		assert.NoError(t, err)
		assert.Equal(t, 43, result.Version)
		assert.Equal(t, 43, capturedEvent.Version)
	})

	t.Run("existing stats preserved", func(t *testing.T) {
		existingEvent := Event{
			ID:                 eventID,
			Version:            1,
			Name:               "Original Event",
			NumTeams:           10,
			NumRosteredPlayers: 50,
			NumTotalPlayers:    60,
		}

		var capturedEvent Event
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return existingEvent, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				capturedEvent = event
				return nil
			},
		}

		updatedEventData := Event{
			Name:               "Updated Event",
			NumTeams:           999, // These should be ignored
			NumRosteredPlayers: 999, // These should be ignored
			NumTotalPlayers:    999, // These should be ignored
		}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, updatedEventData)

		assert.NoError(t, err)
		// Verify the result has existing stats, not the new ones
		assert.Equal(t, 10, result.NumTeams)
		assert.Equal(t, 50, result.NumRosteredPlayers)
		assert.Equal(t, 60, result.NumTotalPlayers)
		// Verify the captured event also has existing stats
		assert.Equal(t, 10, capturedEvent.NumTeams)
		assert.Equal(t, 50, capturedEvent.NumRosteredPlayers)
		assert.Equal(t, 60, capturedEvent.NumTotalPlayers)
	})

	t.Run("bracket phase is server state and locks competitive inputs", func(t *testing.T) {
		fieldSize := 8
		existingEvent := Event{
			ID:               eventID,
			Version:          1,
			Name:             "Original Event",
			Phase:            EventPhasePlayoffs,
			PlayoffFieldSize: &fieldSize,
		}

		var capturedEvent Event
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return existingEvent, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				capturedEvent = event
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, Event{Name: "Updated Event", PlayoffFieldSize: &fieldSize})
		assert.NoError(t, err)
		assert.Equal(t, EventPhasePlayoffs, result.Phase)
		assert.Equal(t, EventPhasePlayoffs, capturedEvent.Phase)

		other := 4
		_, err = UpdateEvent(context.Background(), repo, nil, eventID, Event{Name: "Updated Event", PlayoffFieldSize: &other})
		assert.Error(t, err)
		var eventErr *Error
		assert.ErrorAs(t, err, &eventErr)
		assert.Equal(t, REASON_FINALIZE_PRECONDITION, eventErr.Reason)
	})

	t.Run("champion is server state", func(t *testing.T) {
		champion := uuid.New()
		existingEvent := Event{
			ID:             eventID,
			Version:        1,
			Name:           "Original Event",
			ChampionTeamID: &champion,
		}

		var capturedEvent Event
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return existingEvent, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				capturedEvent = event
				return nil
			},
		}

		// A PATCH body can never set or clear the champion.
		other := uuid.New()
		result, err := UpdateEvent(context.Background(), repo, nil, eventID, Event{Name: "Updated Event", ChampionTeamID: &other})

		assert.NoError(t, err)
		if assert.NotNil(t, result.ChampionTeamID) {
			assert.Equal(t, champion, *result.ChampionTeamID)
		}
		if assert.NotNil(t, capturedEvent.ChampionTeamID) {
			assert.Equal(t, champion, *capturedEvent.ChampionTeamID)
		}
	})
}

func TestUpdateEventMedia(t *testing.T) {
	eventID := uuid.New()
	existingMedia := []EventMediaItem{
		{ID: uuid.New(), Type: MediaTypeAssetFolder, Source: "/images/events/boston-2026", Title: ptr.String("Photos")},
		{ID: uuid.New(), Type: MediaTypeVideo, Source: "https://www.youtube.com/watch?v=abc123", DisplayMode: ptr.To(MediaDisplayModeEmbed)},
	}

	runUpdate := func(t *testing.T, existing Event, update Event) Event {
		t.Helper()

		var captured Event
		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return existing, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				captured = event
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, update)
		assert.NoError(t, err)
		assert.Equal(t, captured.Media, result.Media)

		return result
	}

	t.Run("omitted media clears the existing list", func(t *testing.T) {
		existing := Event{ID: eventID, Version: 1, Media: existingMedia}

		result := runUpdate(t, existing, Event{Name: "Updated"})

		assert.Nil(t, result.Media)
	})

	t.Run("provided media replaces the existing list", func(t *testing.T) {
		existing := Event{ID: eventID, Version: 1, Media: existingMedia}
		replacement := []EventMediaItem{
			{ID: uuid.New(), Type: MediaTypeExternalLink, Source: "https://example.com/bracket.pdf", Icon: ptr.To(MediaIconPDF)},
		}

		result := runUpdate(t, existing, Event{Name: "Updated", Media: replacement})

		assert.Equal(t, replacement, result.Media)
	})

	t.Run("empty media clears the existing list", func(t *testing.T) {
		existing := Event{ID: eventID, Version: 1, Media: existingMedia}

		result := runUpdate(t, existing, Event{Name: "Updated", Media: []EventMediaItem{}})

		assert.Empty(t, result.Media)
	})

	t.Run("media order is preserved", func(t *testing.T) {
		existing := Event{ID: eventID, Version: 1}
		ordered := []EventMediaItem{
			{ID: uuid.New(), Type: MediaTypeVideo, Source: "https://www.youtube.com/watch?v=third"},
			{ID: uuid.New(), Type: MediaTypeAssetFolder, Source: "/images/events/first"},
			{ID: uuid.New(), Type: MediaTypeExternalLink, Source: "https://example.com/second"},
		}

		result := runUpdate(t, existing, Event{Name: "Updated", Media: ordered})

		assert.Equal(t, ordered, result.Media)
	})
}

func TestUpdateEventTimeZone(t *testing.T) {
	eventID := uuid.New()

	t.Run("timezone is updated correctly", func(t *testing.T) {
		originalTz, _ := time.LoadLocation("America/New_York")
		existingEvent := Event{
			ID:       eventID,
			Version:  1,
			Name:     "Original Event",
			TimeZone: originalTz,
		}

		newTz, _ := time.LoadLocation("Pacific/Auckland")
		updatedEventData := Event{
			Name:     "Updated Event",
			TimeZone: newTz,
		}

		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				assert.Equal(t, eventID, id)
				return existingEvent, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				assert.Equal(t, eventID, event.ID)
				assert.Equal(t, 2, event.Version)
				assert.Equal(t, "Pacific/Auckland", event.TimeZone.String())
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, updatedEventData)

		assert.NoError(t, err)
		assert.Equal(t, eventID, result.ID)
		assert.Equal(t, 2, result.Version)
		assert.Equal(t, "Pacific/Auckland", result.TimeZone.String())
	})

	t.Run("nil timezone passed through as nil", func(t *testing.T) {
		existingEvent := Event{
			ID:       eventID,
			Version:  1,
			Name:     "Original Event",
			TimeZone: time.UTC,
		}

		updatedEventData := Event{
			Name:     "Updated Event",
			TimeZone: nil, // Explicitly nil timezone
		}

		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return existingEvent, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				assert.Nil(t, event.TimeZone)
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, updatedEventData)

		assert.NoError(t, err)
		assert.Nil(t, result.TimeZone)
	})

	t.Run("explicit timezone update", func(t *testing.T) {
		originalTz, _ := time.LoadLocation("Europe/London")
		existingEvent := Event{
			ID:       eventID,
			Version:  1,
			Name:     "Original Event",
			TimeZone: originalTz,
		}

		newTz, _ := time.LoadLocation("Asia/Tokyo")
		updatedEventData := Event{
			Name:     "Updated Event Name",
			TimeZone: newTz, // Explicit timezone change
		}

		repo := &mockRepository{
			GetEventFunc: func(ctx context.Context, id uuid.UUID) (Event, error) {
				return existingEvent, nil
			},
			UpdateEventFunc: func(ctx context.Context, event Event) error {
				assert.Equal(t, "Asia/Tokyo", event.TimeZone.String())
				return nil
			},
		}

		result, err := UpdateEvent(context.Background(), repo, nil, eventID, updatedEventData)

		assert.NoError(t, err)
		assert.Equal(t, "Asia/Tokyo", result.TimeZone.String())
	})
}
