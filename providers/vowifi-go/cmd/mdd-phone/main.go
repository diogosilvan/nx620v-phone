// SPDX-License-Identifier: AGPL-3.0-only

// mdd-phone is mdd-sip, mdd-volte, mdd-vowifi and mdd-aka-at in one file, for routers with little
// space: they share almost all of their code. It acts as the program whose name it is called by, as
// with a symbolic link, or whose name is the first argument: mdd-phone mdd-sip CONFIG.json
//
// Each one still runs in its own process.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/program/engine"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/program/extension"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/program/modemline"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/program/simbridge"
)

var programs = map[string]func(){
	"mdd-sip":    extension.Main,
	"mdd-volte":  modemline.Main,
	"mdd-vowifi": engine.Main,
	"mdd-aka-at": simbridge.Main,
}

// choose returns the program to run and the arguments it must see.
func choose(args []string) (func(), []string) {
	for i := 0; i < len(args) && i < 2; i++ {
		if run := programs[filepath.Base(args[i])]; run != nil {
			return run, args[i:]
		}
	}
	return nil, args
}

func main() {
	run, args := choose(os.Args)
	if run == nil {
		fmt.Fprintln(os.Stderr, "usage: mdd-phone mdd-sip|mdd-volte|mdd-vowifi|mdd-aka-at ARGUMENTS")
		os.Exit(2)
	}
	os.Args = args
	run()
}
