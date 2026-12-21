//go:build !race

package app

// raceSlowdown is 1 without the race detector: budgets stand as stated.
const raceSlowdown = 1
