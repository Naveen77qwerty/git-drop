//go:build race

package cli

// raceEnabled is true under -race, where every gitdrop the random-history
// test starts is a race-instrumented binary and runs many times slower.
const raceEnabled = true
