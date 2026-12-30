package crm

import (
	"strings"
	"testing"
	"time"
)

func TestIntakeRetentionConfiguration(t *testing.T) {
	m := &Module{}
	if err := m.SetIntakeRetention(48 * time.Hour); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		env  string
		want time.Duration
	}{
		{"", 48 * time.Hour},
		{"7d", 7 * 24 * time.Hour},
		{"0", 0},
	} {
		t.Setenv("CRM_INTAKE_RETENTION", tc.env)
		if err := m.ValidateIntakeRetention(); err != nil {
			t.Fatal(err)
		}
		if got := m.IntakeRetention(); got != tc.want {
			t.Errorf("env %q: got %v, want %v", tc.env, got, tc.want)
		}
	}
	t.Setenv("CRM_INTAKE_RETENTION", "-1h")
	if err := m.ValidateIntakeRetention(); err == nil || !strings.Contains(err.Error(), "CRM_INTAKE_RETENTION") {
		t.Errorf("invalid retention error = %v", err)
	}
	t.Setenv("CRM_INTAKE_RETENTION", "")
	if got := (&Module{}).IntakeRetention(); got != DefaultIntakeRetention {
		t.Errorf("default retention = %v", got)
	}
}
