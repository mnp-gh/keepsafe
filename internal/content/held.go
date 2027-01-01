package content

// Holding is what one account holds of some Versions (#470).
type Holding struct {
	Bytes int64 `json:"bytes"`
	// Pieces counts erasure-coded pieces.
	Pieces int `json:"pieces,omitempty"`
	// Copies counts whole copies.
	Copies int `json:"copies,omitempty"`
}

// Held sums what each account holds of versions' stored objects, by
// account. "" is the drive's own Content Store on Telegram, as it is for a
// Place.
func Held(versions []Version) map[string]Holding {
	held := map[string]Holding{}
	for _, version := range versions {
		for _, chunk := range version.Objects() {
			pieces := chunk.Placed() && chunk.Scheme.Data > 0
			for _, place := range chunk.Locations() {
				holding := held[place.Account]
				if pieces {
					holding.Bytes += chunk.PieceSize()
					holding.Pieces++
				} else {
					holding.Bytes += chunk.Size
					holding.Copies++
				}
				held[place.Account] = holding
			}
		}
	}
	return held
}
