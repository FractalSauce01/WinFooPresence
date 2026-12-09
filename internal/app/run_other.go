//go:build !windows

package app

// Run starts the program. It only runs on Windows; this stub lets the shared logic be
// tested (and the cmd folders built) elsewhere.
func Run(e Edition) {}
