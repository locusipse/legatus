// Package price holds what every cost estimate of lgts assumes, in one place.
// An estimate is not a price: what enforces a cost is the limit a run is
// given.
package price

const (
	// HostTokens is what an agent host sends with a turn whatever the task.
	HostTokens = 10_000
	// WriteTokens is what a turn is assumed to write.
	WriteTokens = 4_000
	// ReadUSD and WriteUSD are the price of a token read and written.
	ReadUSD  = 3.0 / 1e6
	WriteUSD = 15.0 / 1e6
	// BytesPerToken turns the size of a text into tokens.
	BytesPerToken = 4
)

// Turn is the estimated cost of a model turn that is given bytes of text.
func Turn(bytes int) float64 {
	return float64(HostTokens+bytes/BytesPerToken)*ReadUSD + WriteTokens*WriteUSD
}
