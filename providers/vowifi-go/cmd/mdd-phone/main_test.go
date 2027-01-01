// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"reflect"
	"slices"
	"testing"
)

func TestChoose(t *testing.T) {
	for _, c := range []struct {
		args, want []string
		name       string
	}{
		{[]string{"/usr/bin/mdd-sip", "sip.json"}, []string{"/usr/bin/mdd-sip", "sip.json"}, "mdd-sip"},
		{[]string{"/data/mdd-phone", "mdd-volte", "volte.json"}, []string{"mdd-volte", "volte.json"}, "mdd-volte"},
		{[]string{"mdd-aka-at", "-config", "mdd-sip"}, []string{"mdd-aka-at", "-config", "mdd-sip"}, "mdd-aka-at"},
		{[]string{"mdd-phone", "mdd-vowifi", "-config", "x"}, []string{"mdd-vowifi", "-config", "x"}, "mdd-vowifi"},
		{[]string{"mdd-phone"}, nil, ""},
		{[]string{"mdd-phone", "x", "mdd-sip"}, nil, ""},
		{nil, nil, ""},
	} {
		run, args := choose(c.args)
		if c.name == "" {
			if run != nil {
				t.Errorf("%q ran something", c.args)
			}
			continue
		}
		if run == nil || reflect.ValueOf(run).Pointer() != reflect.ValueOf(programs[c.name]).Pointer() || !slices.Equal(args, c.want) {
			t.Errorf("%q: %q, want %s with %q", c.args, args, c.name, c.want)
		}
	}
}
