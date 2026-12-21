//go:build race

package app

// raceSlowdown is how much slower the race detector makes the code a CPU
// budget measures: its documented 2 to 20 times, at the high end.
const raceSlowdown = 20
