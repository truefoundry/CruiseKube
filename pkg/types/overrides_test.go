package types

import (
	"reflect"
	"testing"
)

func boolPtr(b bool) *bool { return &b }

func TestOverridesDisruptionWindowsEnabled(t *testing.T) {
	tests := []struct {
		name      string
		overrides *Overrides
		want      bool
	}{
		{name: "nil", overrides: nil, want: false},
		{name: "empty", overrides: &Overrides{}, want: false},
		{name: "recommend", overrides: &Overrides{Enabled: boolPtr(false)}, want: false},
		{name: "cruise", overrides: &Overrides{Enabled: boolPtr(true)}, want: true},
		{name: "disruption-only", overrides: &Overrides{DisruptionOnly: boolPtr(true)}, want: true},
		{name: "cruise and disruption-only", overrides: &Overrides{Enabled: boolPtr(true), DisruptionOnly: boolPtr(true)}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.overrides.DisruptionWindowsEnabled(); got != tt.want {
				t.Fatalf("DisruptionWindowsEnabled() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOverridesMergeFromKeepsUnsetFields(t *testing.T) {
	ranking := EvictionRankingHigh
	windows := []DisruptionWindow{{StartCron: "0 1 * * *", EndCron: "0 3 * * *"}}
	existing := &Overrides{
		EvictionRanking:   &ranking,
		Enabled:           boolPtr(false),
		DisruptionOnly:    boolPtr(true),
		DisruptionWindows: windows,
	}

	existing.MergeFrom(&Overrides{Enabled: boolPtr(true)})

	if existing.Enabled == nil || !*existing.Enabled {
		t.Fatalf("expected Enabled to be updated to true")
	}
	if existing.DisruptionOnly == nil || !*existing.DisruptionOnly {
		t.Fatalf("expected DisruptionOnly to be preserved")
	}
	if existing.EvictionRanking == nil || *existing.EvictionRanking != EvictionRankingHigh {
		t.Fatalf("expected EvictionRanking to be preserved")
	}
	if !reflect.DeepEqual(existing.DisruptionWindows, windows) {
		t.Fatalf("expected DisruptionWindows to be preserved, got %v", existing.DisruptionWindows)
	}
}

func TestOverridesWithDefaultsIncludesDisruptionOnly(t *testing.T) {
	w := &WorkloadInCluster{Overrides: &Overrides{DisruptionOnly: boolPtr(true)}}
	eff := w.OverridesWithDefaults()
	if eff.Enabled || !eff.DisruptionOnly || !eff.DisruptionWindowsEnabled() {
		t.Fatalf("unexpected effective overrides: %+v", eff)
	}
}
