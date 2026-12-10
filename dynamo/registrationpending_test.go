package dynamo

import (
	"context"
	"testing"
	"time"

	"github.com/International-Combat-Archery-Alliance/event-registration/events"
	"github.com/International-Combat-Archery-Alliance/event-registration/games"
	"github.com/International-Combat-Archery-Alliance/event-registration/registration"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistrationFullPutClearsPendingGeneration(t *testing.T) {
	ctx := context.Background()
	resetTable(ctx)

	eventID := uuid.New()
	seedGameEvent(t, ctx, eventID, events.EventPhaseQualifying)
	createActiveGames(t, ctx, eventID, []games.Game{
		testGame(eventID, 1, games.GamePhaseQualifying, 1, 1),
	})

	_, pending := beginPending(t, ctx, eventID, 10)
	require.NoError(t, db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
		testGame(eventID, 2, games.GamePhaseQualifying, 2, 1),
	}))

	// A registration flow full-Puts the event it read. The pending record is
	// read state only: the full put represents an accepted active mutation and
	// must remove it.
	event, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	require.NotNil(t, event.PendingQualifyingWrite)
	event.Version++

	reg := &registration.IndividualRegistration{
		ID:           uuid.New(),
		Version:      1,
		EventID:      eventID,
		RegisteredAt: time.Now().UTC(),
		HomeCity:     "Test City",
		Email:        "archer@example.com",
	}
	require.NoError(t, db.CreateRegistration(ctx, reg, event))

	after, err := db.GetEvent(ctx, eventID)
	require.NoError(t, err)
	assert.Nil(t, after.PendingQualifyingWrite, "the accepted registration mutation supersedes the generation")
	assert.Equal(t, event.Version, after.Version)
	assert.Equal(t, pending.BaseRevision, after.ActiveQualifyingRevision)
	assert.Equal(t, 1, after.LastGameNo)

	require.Error(t, db.CommitQualifyingWrite(ctx, eventID, pending))
	require.Error(t, db.StageQualifyingGames(ctx, eventID, pending, []games.Game{
		testGame(eventID, 3, games.GamePhaseQualifying, 3, 1),
	}))
	assert.ElementsMatch(t, []int{1}, gameNumbers(activeGames(t, ctx, eventID)))
}
