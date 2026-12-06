package dynamo

import (
	"errors"
	"testing"

	"github.com/International-Combat-Archery-Alliance/event-registration/teams"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func cancellationReasonsAt(index int, code string) []types.CancellationReason {
	reasons := make([]types.CancellationReason, index+1)
	reasons[index] = types.CancellationReason{Code: aws.String(code)}
	return reasons
}

func TestCancellationConflictClassification(t *testing.T) {
	reasons := []types.CancellationReason{
		{Code: aws.String("ConditionalCheckFailed")},
		{Code: aws.String("TransactionConflict")},
		{Code: nil},
		{},
	}

	assert.True(t, cancellationFailed(reasons, 0))
	assert.False(t, cancellationFailed(reasons, 1), "TransactionConflict is not a failed condition")

	assert.True(t, cancellationConflict(reasons, 0), "a failed condition is a conflict")
	assert.True(t, cancellationConflict(reasons, 1), "TransactionConflict is a retryable conflict")
	assert.False(t, cancellationConflict(reasons, 2))
	assert.False(t, cancellationConflict(reasons, 3))
	assert.False(t, cancellationConflict(reasons, 4), "an out-of-range index is not a conflict")
}

func TestCancellationConflictBetween(t *testing.T) {
	reasons := []types.CancellationReason{
		{Code: aws.String("ConditionalCheckFailed")},
		{Code: aws.String("TransactionConflict")},
		{Code: aws.String("Unknown")},
	}

	assert.True(t, cancellationConflictBetween(reasons, 0, 1))
	assert.False(t, cancellationConflictBetween(reasons, 1, 1))
	assert.True(t, cancellationConflictBetween(reasons, 1, 3))
	assert.False(t, cancellationConflictBetween(reasons, 2, 3))
	assert.False(t, cancellationConflictBetween(reasons, 3, 10), "out-of-range actions are not conflicts")
}

func TestClassifyScheduleUpdateCancellation(t *testing.T) {
	cases := []struct {
		name   string
		index  int
		code   string
		moving bool
		want   scheduleUpdateCancellation
	}{
		{"event conditional", 0, "ConditionalCheckFailed", true, scheduleUpdateCancellationEvent},
		{"event race", 0, "TransactionConflict", true, scheduleUpdateCancellationEvent},
		{"moving source conditional", 1, "ConditionalCheckFailed", true, scheduleUpdateCancellationSource},
		{"moving source race", 1, "TransactionConflict", true, scheduleUpdateCancellationSource},
		{"moving destination conditional", 2, "ConditionalCheckFailed", true, scheduleUpdateCancellationDestinationOccupied},
		{"moving destination race", 2, "TransactionConflict", true, scheduleUpdateCancellationDestinationRaced},
		{"non-moving source conditional", 1, "ConditionalCheckFailed", false, scheduleUpdateCancellationSource},
		{"non-moving source race", 1, "TransactionConflict", false, scheduleUpdateCancellationSource},
		{"unknown reason", 1, "ValidationException", false, scheduleUpdateCancellationUnknown},
		{"unknown destination", 2, "ValidationException", true, scheduleUpdateCancellationUnknown},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyScheduleUpdateCancellation(cancellationReasonsAt(tc.index, tc.code), tc.moving)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestParticipationRowConflictClassification(t *testing.T) {
	conditional := errors.New("conditional")

	t.Run("conditional failure keeps caller semantics", func(t *testing.T) {
		assert.Equal(t, conditional,
			participationRowConflict(cancellationReasonsAt(0, "ConditionalCheckFailed"), conditional, nil))
	})

	t.Run("participation transaction conflict is retryable", func(t *testing.T) {
		err := participationRowConflict(cancellationReasonsAt(0, "TransactionConflict"), conditional, nil)
		require.Error(t, err)
		var teamErr *teams.Error
		require.ErrorAs(t, err, &teamErr)
		assert.Equal(t, teams.REASON_VERSION_CONFLICT, teamErr.Reason)
	})

	t.Run("history delete transaction conflict is retryable", func(t *testing.T) {
		err := participationRowConflict(cancellationReasonsAt(1, "TransactionConflict"), conditional, nil)
		require.Error(t, err)
		var teamErr *teams.Error
		require.ErrorAs(t, err, &teamErr)
		assert.Equal(t, teams.REASON_VERSION_CONFLICT, teamErr.Reason)
	})

	t.Run("unknown reason falls through to failed write", func(t *testing.T) {
		assert.NoError(t, participationRowConflict(cancellationReasonsAt(1, "ValidationException"), conditional, nil))
	})
}
