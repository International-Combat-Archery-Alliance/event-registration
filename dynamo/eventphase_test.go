package dynamo

import (
	"context"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/Rhymond/go-money"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEventPhaseRoundTrip(t *testing.T) {
	ctx := context.Background()

	t.Run("phase persists through create and get", func(t *testing.T) {
		resetTable(ctx)
		event := events.Event{
			ID:                    uuid.New(),
			Name:                  "Phase Event",
			TimeZone:              time.UTC,
			StartTime:             time.Now().UTC().Truncate(time.Second),
			EndTime:               time.Now().Add(time.Hour).UTC().Truncate(time.Second),
			RegistrationCloseTime: time.Now().UTC().Truncate(time.Second),
			RegistrationOptions:   []events.EventRegistrationOption{{RegType: events.BY_INDIVIDUAL, Price: money.New(1000, "USD")}},
			Version:               1,
			Phase:                 events.EventPhaseQualifying,
		}
		require.NoError(t, db.CreateEvent(ctx, event))

		got, err := db.GetEvent(ctx, event.ID)
		require.NoError(t, err)
		assert.Equal(t, events.EventPhaseQualifying, got.Phase)
	})

	t.Run("empty phase defaults to SETUP on write and read", func(t *testing.T) {
		resetTable(ctx)
		event := events.Event{
			ID:                    uuid.New(),
			Name:                  "Default Phase Event",
			TimeZone:              time.UTC,
			StartTime:             time.Now().UTC().Truncate(time.Second),
			EndTime:               time.Now().Add(time.Hour).UTC().Truncate(time.Second),
			RegistrationCloseTime: time.Now().UTC().Truncate(time.Second),
			RegistrationOptions:   []events.EventRegistrationOption{{RegType: events.BY_INDIVIDUAL, Price: money.New(1000, "USD")}},
			Version:               1,
		}
		require.NoError(t, db.CreateEvent(ctx, event))

		got, err := db.GetEvent(ctx, event.ID)
		require.NoError(t, err)
		assert.Equal(t, events.EventPhaseSetup, got.Phase)
	})

	t.Run("pre-phase row without attribute reads as SETUP", func(t *testing.T) {
		resetTable(ctx)
		id := uuid.New()
		// Write a legacy item with no Phase attribute at all.
		legacy := map[string]any{
			"PK":                    eventPK(id),
			"SK":                    eventSK(id),
			"GSI1PK":                eventEntityName,
			"GSI1SK":                "EVENT#2024-01-01T00:00:00Z#" + id.String(),
			"ID":                    id.String(),
			"Version":               1,
			"Name":                  "Legacy Event",
			"EventLocation":         map[string]any{"Name": "V", "LocAddress": map[string]any{}},
			"StartTime":             time.Now().UTC(),
			"EndTime":               time.Now().Add(time.Hour).UTC(),
			"RegistrationCloseTime": time.Now().UTC(),
			"RegistrationOptions":   []any{},
			"AllowedTeamSizeRange":  map[string]any{"Min": 1, "Max": 5},
		}
		item, err := attributevalue.MarshalMap(legacy)
		require.NoError(t, err)
		_, err = dynamoClient.PutItem(ctx, &dynamodb.PutItemInput{
			TableName: aws.String(tableName),
			Item:      item,
		})
		require.NoError(t, err)

		got, err := db.GetEvent(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, events.EventPhaseSetup, got.Phase)
	})

	t.Run("phase persists through update", func(t *testing.T) {
		resetTable(ctx)
		event := events.Event{
			ID:                    uuid.New(),
			Name:                  "Update Phase Event",
			TimeZone:              time.UTC,
			StartTime:             time.Now().UTC().Truncate(time.Second),
			EndTime:               time.Now().Add(time.Hour).UTC().Truncate(time.Second),
			RegistrationCloseTime: time.Now().UTC().Truncate(time.Second),
			RegistrationOptions:   []events.EventRegistrationOption{{RegType: events.BY_INDIVIDUAL, Price: money.New(1000, "USD")}},
			Version:               1,
			Phase:                 events.EventPhaseSetup,
		}
		require.NoError(t, db.CreateEvent(ctx, event))

		event.Phase = events.EventPhaseFinalized
		event.Version++
		require.NoError(t, db.UpdateEvent(ctx, event))

		got, err := db.GetEvent(ctx, event.ID)
		require.NoError(t, err)
		assert.Equal(t, events.EventPhaseFinalized, got.Phase)
		assert.Equal(t, 2, got.Version)
	})
}
