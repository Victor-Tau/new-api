//go:build !relay_rust

// Package engine supplies Relay's execution state and receive buffers.
package engine

func Buffer(n int) ([]byte, func()) { return make([]byte, n), func() {} }
func Version() string               { return "go" }
