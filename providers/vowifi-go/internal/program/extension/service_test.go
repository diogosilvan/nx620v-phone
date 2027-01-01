// SPDX-License-Identifier: AGPL-3.0-only

package extension

import "testing"

func TestServiceNumbers(t *testing.T) {
	c := config{Listen: "192.168.0.1:5062", User: "home", Password: "long-enough-password", AreaCode: "11",
		ServiceNumbers: []string{"10315"}, ServiceContext: "ims.mnc011.mcc724.3gppnetwork.org"}
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"10315":       "tel:10315;phone-context=ims.mnc011.mcc724.3gppnetwork.org",
		"11987654321": "+5511987654321",
		"10316":       "", // not in the list
		"190":         "", "192": "", "193": "", "112": "", "911": "", "0900123456": "", "08001234567": "",
	} {
		if got, _ := c.callee(in); got != want {
			t.Errorf("%s became %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"190", "192", "193", "112", "911", "0900123456", "1031", "103155"} {
		c.ServiceNumbers = []string{bad}
		if c.validate() == nil {
			t.Errorf("%s accepted as a service number", bad)
		}
	}
	c.ServiceNumbers, c.ServiceContext = []string{"10315"}, ""
	if c.validate() == nil {
		t.Error("accepted without a context")
	}
}
