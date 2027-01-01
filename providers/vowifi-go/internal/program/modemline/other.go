// SPDX-License-Identifier: AGPL-3.0-only

//go:build !linux

package modemline

import "github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/volte"

func hardware() (volte.Modem, volte.Card) { panic("mdd-volte runs on the router only") }
