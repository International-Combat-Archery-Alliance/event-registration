package dynamo

import "testing"

func TestEventMutationUpdate(t *testing.T) {
	tests := []struct {
		name        string
		extraSet    []string
		extraRemove []string
		keepPending bool
		want        string
	}{
		{
			name: "standard competitive write",
			want: "SET Version = Version + :one REMOVE PendingQualifyingWrite",
		},
		{
			name:     "extra set field",
			extraSet: []string{"LastGameNo = :gameNo"},
			want:     "SET LastGameNo = :gameNo, Version = Version + :one REMOVE PendingQualifyingWrite",
		},
		{
			name:        "champion clear",
			extraRemove: []string{"ChampionTeamID"},
			want:        "SET Version = Version + :one REMOVE ChampionTeamID, PendingQualifyingWrite",
		},
		{
			name:        "begin keeps the pending write",
			extraSet:    []string{"PendingQualifyingWrite = :pending"},
			keepPending: true,
			want:        "SET PendingQualifyingWrite = :pending, Version = Version + :one",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := eventMutationUpdate(tc.extraSet, tc.extraRemove, tc.keepPending); got != tc.want {
				t.Fatalf("eventMutationUpdate() = %q, want %q", got, tc.want)
			}
		})
	}
}
