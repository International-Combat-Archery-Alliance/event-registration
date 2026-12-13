package circuits

// ResolvePoints maps a final placement to circuit points. A nil placement
// (DNS/unplaced) scores 0 with source DEFAULT. When override is non-nil it
// replaces the circuit's PointsPerPosition for this event; a placement beyond
// the table's largest key scores 0. PointsSource records which table produced
// the row.
func ResolvePoints(placement *int, defaults PointsPerPosition, override *PointsPerPosition) (points int, source PointsSource) {
	if placement == nil {
		return 0, PointsSourceDefault
	}
	if override != nil {
		return (*override)[*placement], PointsSourceOverride
	}
	return defaults[*placement], PointsSourceDefault
}
