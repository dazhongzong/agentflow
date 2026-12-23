package main

import (
	"strings"
	"testing"
)

func TestConfiguredMembers(t *testing.T) {
	members, err := configuredMembers("east.1=2,west-2=1")
	if err != nil || len(members) != 2 || members[0].weight != 2 || members[1].id != "west-2" {
		t.Fatal(members, err)
	}
	for _, raw := range []string{"", "a=1,a=2", "a=0", "a=1001", "../a=1", "a=1,", strings.Repeat("x", 49) + "=1"} {
		if _, err := configuredMembers(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}
