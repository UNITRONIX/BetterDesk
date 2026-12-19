package config

import "testing"

func TestParseHelpdeskClientListenersPrimary(t *testing.T) {
	listeners, err := ParseHelpdeskClientListeners("Acme", 5444, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(listeners) != 1 || listeners[0].Company != "acme" || listeners[0].Port != 5444 {
		t.Fatalf("listeners = %+v", listeners)
	}
}

func TestParseHelpdeskClientListenersTenants(t *testing.T) {
	listeners, err := ParseHelpdeskClientListeners("", 5444, "acme:5444, globex=5445")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(listeners) != 2 || listeners[0].Company != "acme" || listeners[0].Port != 5444 ||
		listeners[1].Company != "globex" || listeners[1].Port != 5445 {
		t.Fatalf("listeners = %+v", listeners)
	}
}

func TestParseHelpdeskClientListenersRejectsInvalid(t *testing.T) {
	cases := []string{
		"acme",
		"acme:notaport",
		"acme:0",
		"acme:5444,acme:5445",
		"acme:5444,globex:5444",
		"../evil:5444",
	}
	for _, raw := range cases {
		if _, err := ParseHelpdeskClientListeners("", 5444, raw); err == nil {
			t.Errorf("ParseHelpdeskClientListeners(%q) succeeded, want error", raw)
		}
	}
}
