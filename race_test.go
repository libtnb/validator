//go:build race

package validator

// The race detector makes sync.Pool drop a quarter of its Puts, so allocation
// counts depend on how many pooled objects a call cycles through.
func init() { raceEnabled = true }
