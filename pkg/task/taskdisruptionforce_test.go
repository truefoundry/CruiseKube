package task

import (
	"context"
	"testing"
	"time"

	"github.com/truefoundry/cruisekube/pkg/types"
)

func boolPtr(b bool) *bool { return &b }

func TestDisruptionForceDesiredState(t *testing.T) {
	// "* * * * *" for both start and end means the window is always active.
	alwaysOn := []types.DisruptionWindow{{StartCron: "* * * * *", EndCron: "* * * * *"}}

	tests := []struct {
		name      string
		overrides *types.Overrides
		want      ReconcileState
	}{
		{name: "no overrides", overrides: nil, want: StateOut},
		{name: "cruise without windows", overrides: &types.Overrides{Enabled: boolPtr(true)}, want: StateOut},
		{name: "recommend mode with windows", overrides: &types.Overrides{Enabled: boolPtr(false), DisruptionWindows: alwaysOn}, want: StateOut},
		{name: "cruise mode with windows", overrides: &types.Overrides{Enabled: boolPtr(true), DisruptionWindows: alwaysOn}, want: StateIn},
		{name: "disruption-only mode with windows", overrides: &types.Overrides{Enabled: boolPtr(false), DisruptionOnly: boolPtr(true), DisruptionWindows: alwaysOn}, want: StateIn},
	}

	task := &DisruptionForceTask{config: &DisruptionForceTaskConfig{}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := task.desiredState(context.Background(), time.Now(), 5*time.Minute, tt.overrides)
			if got != tt.want {
				t.Fatalf("desiredState() = %v, want %v", got, tt.want)
			}
		})
	}
}
