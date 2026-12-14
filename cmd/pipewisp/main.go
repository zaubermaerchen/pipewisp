// Package main is the thin pipewisp executable adapter.
package main

import (
	"os"

	"github.com/zaubermaerchen/pipewisp/internal/pipewisp"
)

func main() {
	// Before anything is written to stdout or stderr, so a closed reader
	// surfaces as EPIPE instead of killing the process (SPEC §8.1).
	pipewisp.SubscribeSIGPIPE()
	os.Exit(pipewisp.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
