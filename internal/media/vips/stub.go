//go:build !libvips || !cgo

// Package vips exposes native media build availability. Ordinary app and test
// builds need neither generated bindings nor system libvips headers.
package vips

// Available reports whether the generated native bindings are compiled in.
func Available() bool { return false }
