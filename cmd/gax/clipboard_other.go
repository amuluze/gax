//go:build desktop && !darwin

package main

// readClipboardImage is nil-equivalent off macOS (image clipboard paste is macOS-only in Batch 2).
func readClipboardImage() ([]byte, string, bool) { return nil, "", false }
