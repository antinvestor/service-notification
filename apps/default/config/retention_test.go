package config

import (
	"testing"
	"time"

	"github.com/pitabwire/frame/v3/config"
	"github.com/stretchr/testify/require"
)

func TestValidateRetention(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		age     time.Duration
		batch   int
		wantErr bool
	}{
		{name: "default", age: 720 * time.Hour, batch: 5000},
		{name: "one day", age: 24 * time.Hour, batch: 1},
		{name: "under a day", age: 23 * time.Hour, batch: 5000, wantErr: true},
		{name: "zero age", age: 0, batch: 5000, wantErr: true},
		{name: "max batch", age: 720 * time.Hour, batch: 10000},
		{name: "batch too large", age: 720 * time.Hour, batch: 10001, wantErr: true},
		{name: "no batch", age: 720 * time.Hour, batch: 0, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := (&NotificationConfig{RetentionAge: tc.age, RetentionBatch: tc.batch}).ValidateRetention()
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestRetentionCallersDefaultsToTrustage(t *testing.T) {
	cfg, err := config.FromEnv[NotificationConfig]()
	require.NoError(t, err)
	require.Equal(t, []string{"service_trustage"}, cfg.RetentionCallers)
}
