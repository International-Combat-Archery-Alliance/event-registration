package events

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEventPhaseValid(t *testing.T) {
	assert.True(t, EventPhaseSetup.Valid())
	assert.True(t, EventPhaseQualifying.Valid())
	assert.True(t, EventPhasePlayoffs.Valid())
	assert.True(t, EventPhaseFinalized.Valid())
	assert.False(t, EventPhase("").Valid())
	assert.False(t, EventPhase("OPENED").Valid())
	assert.False(t, EventPhase("BOGUS").Valid())
}

func TestEventPhaseNormalizeDefault(t *testing.T) {
	assert.Equal(t, EventPhaseSetup, EventPhase("").NormalizeDefault())
	assert.Equal(t, EventPhaseSetup, EventPhaseSetup.NormalizeDefault())
	assert.Equal(t, EventPhaseQualifying, EventPhaseQualifying.NormalizeDefault())
	assert.Equal(t, EventPhasePlayoffs, EventPhasePlayoffs.NormalizeDefault())
	assert.Equal(t, EventPhaseFinalized, EventPhaseFinalized.NormalizeDefault())
}

func TestAllowedTransition(t *testing.T) {
	t.Run("same is a no-op", func(t *testing.T) {
		assert.True(t, AllowedTransition(EventPhaseSetup, EventPhaseSetup))
		assert.True(t, AllowedTransition(EventPhaseQualifying, EventPhaseQualifying))
		assert.True(t, AllowedTransition(EventPhasePlayoffs, EventPhasePlayoffs))
		assert.True(t, AllowedTransition(EventPhaseFinalized, EventPhaseFinalized))
	})

	t.Run("empty means SETUP", func(t *testing.T) {
		assert.True(t, AllowedTransition("", ""))
		assert.True(t, AllowedTransition("", EventPhaseSetup))
		assert.True(t, AllowedTransition(EventPhaseSetup, ""))
	})

	t.Run("forward transitions allowed", func(t *testing.T) {
		assert.True(t, AllowedTransition(EventPhaseSetup, EventPhaseQualifying))
		assert.True(t, AllowedTransition(EventPhaseQualifying, EventPhasePlayoffs))
		assert.True(t, AllowedTransition(EventPhaseQualifying, EventPhaseFinalized))
		assert.True(t, AllowedTransition(EventPhasePlayoffs, EventPhaseFinalized))
	})

	t.Run("no direct setup finalize", func(t *testing.T) {
		assert.False(t, AllowedTransition(EventPhaseSetup, EventPhaseFinalized))
		assert.False(t, AllowedTransition(EventPhaseSetup, EventPhasePlayoffs))
	})

	t.Run("backward transitions rejected", func(t *testing.T) {
		assert.False(t, AllowedTransition(EventPhaseQualifying, EventPhaseSetup))
		assert.False(t, AllowedTransition(EventPhasePlayoffs, EventPhaseSetup))
		assert.False(t, AllowedTransition(EventPhasePlayoffs, EventPhaseQualifying))
		assert.False(t, AllowedTransition(EventPhaseFinalized, EventPhaseSetup))
		assert.False(t, AllowedTransition(EventPhaseFinalized, EventPhaseQualifying))
		assert.False(t, AllowedTransition(EventPhaseFinalized, EventPhasePlayoffs))
	})

	t.Run("invalid values rejected", func(t *testing.T) {
		assert.False(t, AllowedTransition(EventPhase("BOGUS"), EventPhase("BOGUS")))
		assert.False(t, AllowedTransition(EventPhaseSetup, EventPhase("BOGUS")))
		assert.False(t, AllowedTransition(EventPhase("BOGUS"), EventPhaseSetup))
	})
}

func TestRequiresFinalStandings(t *testing.T) {
	assert.False(t, Event{}.RequiresFinalStandings(), "empty phase is SETUP")
	assert.False(t, Event{Phase: EventPhaseSetup}.RequiresFinalStandings())
	assert.False(t, Event{Phase: EventPhaseQualifying}.RequiresFinalStandings())
	assert.False(t, Event{Phase: EventPhasePlayoffs}.RequiresFinalStandings())
	assert.True(t, Event{Phase: EventPhaseFinalized}.RequiresFinalStandings())
}

func TestAllowedPatchTransition(t *testing.T) {
	assert.True(t, AllowedPatchTransition(EventPhaseSetup, EventPhaseQualifying))
	assert.True(t, AllowedPatchTransition(EventPhaseQualifying, EventPhaseFinalized))
	assert.True(t, AllowedPatchTransition(EventPhasePlayoffs, EventPhaseFinalized))
	assert.True(t, AllowedPatchTransition(EventPhasePlayoffs, EventPhasePlayoffs))
	assert.False(t, AllowedPatchTransition(EventPhaseQualifying, EventPhasePlayoffs),
		"entering PLAYOFFS belongs to the bracket commit")
	assert.False(t, AllowedPatchTransition(EventPhaseSetup, EventPhaseFinalized))
	assert.True(t, AllowedPatchTransition(EventPhaseFinalized, EventPhaseFinalized))
	assert.False(t, AllowedPatchTransition(EventPhasePlayoffs, EventPhaseQualifying))
}
