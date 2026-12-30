//go:build !darwin

package main

// keepAwake is only needed on macOS (App Nap).
func keepAwake() (release func()) { return func() {} }
