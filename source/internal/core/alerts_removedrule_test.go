package core

import "testing"

// The rule "Log pattern matched" is gone.  A configuration that still has a setting of it loads; an unknown rule is refused.
func TestRemovedLogPatternRule(t *testing.T) {
	if _, ok := AlertDefByID("log_pattern"); ok {
		t.Fatal("log_pattern is still a rule")
	}
	off := false
	c := &AlertsConfig{Rules: map[string]AlertRule{"log_pattern": {Enabled: &off, Severity: "critical"}, "cpu_high": {Severity: "info"}}}
	if err := c.Validate(); err != nil {
		t.Fatalf("a saved setting of the removed rule: %v", err)
	}
	if c.Rules["cpu_high"].Severity != "info" {
		t.Error("the setting of another rule was lost")
	}
	c = &AlertsConfig{Rules: map[string]AlertRule{"no_such_rule": {}}}
	if c.Validate() == nil {
		t.Error("an unknown rule was accepted")
	}
}
