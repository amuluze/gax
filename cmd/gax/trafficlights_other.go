//go:build desktop && !darwin

package main

// alignWindowTrafficLights is a no-op off macOS; native window buttons are not AppKit views.
func alignWindowTrafficLights(string, float64) {}
