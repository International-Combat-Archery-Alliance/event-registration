package circuits

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResolvePoints(t *testing.T) {
	defaults := PointsPerPosition{1: 100, 2: 80, 3: 60}
	override := PointsPerPosition{1: 10, 2: 5}

	first := 1
	third := 3
	beyond := 9

	tests := []struct {
		name       string
		placement  *int
		defaults   PointsPerPosition
		override   *PointsPerPosition
		wantPoints int
		wantSource PointsSource
	}{
		{name: "nil placement scores zero as default", placement: nil, defaults: defaults, wantPoints: 0, wantSource: PointsSourceDefault},
		{name: "default table hit", placement: &first, defaults: defaults, wantPoints: 100, wantSource: PointsSourceDefault},
		{name: "default table miss scores zero", placement: &beyond, defaults: defaults, wantPoints: 0, wantSource: PointsSourceDefault},
		{name: "override takes precedence", placement: &first, defaults: defaults, override: &override, wantPoints: 10, wantSource: PointsSourceOverride},
		{name: "override miss scores zero", placement: &third, defaults: defaults, override: &override, wantPoints: 0, wantSource: PointsSourceOverride},
		{name: "nil placement ignores override", placement: nil, defaults: defaults, override: &override, wantPoints: 0, wantSource: PointsSourceDefault},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			points, source := ResolvePoints(tt.placement, tt.defaults, tt.override)
			assert.Equal(t, tt.wantPoints, points)
			assert.Equal(t, tt.wantSource, source)
		})
	}
}
