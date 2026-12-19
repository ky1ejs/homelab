//go:build race

package main

// raceEnabled is true under -race, which slows derive about tenfold.
const raceEnabled = true
