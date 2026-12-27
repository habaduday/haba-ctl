package domain_test

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/domain"
)

func unsetEnv(t *testing.T, keys ...string) {
	t.Helper()

	for _, key := range keys {
		value, ok := os.LookupEnv(key)
		require.NoError(t, os.Unsetenv(key))
		t.Cleanup(func() {
			if ok {
				_ = os.Setenv(key, value)
				return
			}
			_ = os.Unsetenv(key)
		})
	}
}

// TestLoadAgentConfig_LoadsFromEnvironment is serial: every member arranges
// the process environment.
//
//nolint:paralleltest // t.Setenv cannot run in parallel tests
func TestLoadAgentConfig_LoadsFromEnvironment(t *testing.T) {
	t.Run("when_only_the_token_is_set_then_defaults_are_applied", func(t *testing.T) {
		// Given
		unsetEnv(t,
			"HABAPA_LISTEN_ADDR",
			"HABAPA_JOB_RETENTION",
			"HABAPA_JOB_MAX",
			"HABAPA_OUTPUT_LIMIT",
		)
		t.Setenv("HABAPA_API_TOKEN", "secret-token")

		// When
		cfg, err := domain.LoadAgentConfig()

		// Then
		require.NoError(t, err)
		require.NotNil(t, cfg)
		assert.Equal(t, "127.0.0.1:7700", cfg.ListenAddr)
		assert.Equal(t, "secret-token", cfg.APIToken)
		assert.Equal(t, time.Hour, cfg.JobRetention)
		assert.Equal(t, 1000, cfg.JobMax)
		assert.Equal(t, 1048576, cfg.OutputLimit)
	})

	t.Run("when_overrides_are_set_then_the_overrides_are_applied", func(t *testing.T) {
		// Given
		t.Setenv("HABAPA_API_TOKEN", "secret-token")
		t.Setenv("HABAPA_LISTEN_ADDR", "127.0.0.1:9000")
		t.Setenv("HABAPA_JOB_RETENTION", "30m")
		t.Setenv("HABAPA_JOB_MAX", "42")
		t.Setenv("HABAPA_OUTPUT_LIMIT", "512")
		t.Setenv("LOGGING_LEVEL", "debug")

		// When
		cfg, err := domain.LoadAgentConfig()

		// Then
		require.NoError(t, err)
		require.NotNil(t, cfg)
		assert.Equal(t, "127.0.0.1:9000", cfg.ListenAddr)
		assert.Equal(t, 30*time.Minute, cfg.JobRetention)
		assert.Equal(t, 42, cfg.JobMax)
		assert.Equal(t, 512, cfg.OutputLimit)
		assert.Equal(t, "debug", cfg.Level)
	})

	t.Run("when_the_token_is_missing_then_token_required_is_returned", func(t *testing.T) {
		// Given
		unsetEnv(t, "HABAPA_API_TOKEN")

		// When
		cfg, err := domain.LoadAgentConfig()

		// Then
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrTokenRequired)
		assert.Nil(t, cfg)
	})

	t.Run("when_the_token_is_present_then_the_config_loads", func(t *testing.T) {
		// Given
		t.Setenv("HABAPA_API_TOKEN", "token")

		// When
		cfg, err := domain.LoadAgentConfig()

		// Then
		require.NoError(t, err)
		require.NotNil(t, cfg)
		assert.Equal(t, "token", cfg.APIToken)
	})
}

func TestAgentConfig_Validate_RejectsInvalidConfig(t *testing.T) {
	t.Parallel()

	t.Run("when_the_listen_address_is_not_loopback_then_an_error_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		cfg := &domain.AgentConfig{
			ListenAddr:   "0.0.0.0:7700",
			APIToken:     "token",
			JobRetention: time.Hour,
			JobMax:       10,
			OutputLimit:  1024,
		}

		// When
		err := cfg.Validate()

		// Then
		require.Error(t, err)
		assert.NotErrorIs(t, err, domain.ErrTokenRequired)
	})

	t.Run("when_the_token_is_empty_then_token_required_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		cfg := &domain.AgentConfig{
			ListenAddr:   "127.0.0.1:7700",
			JobRetention: time.Hour,
			JobMax:       10,
			OutputLimit:  1024,
		}

		// When
		err := cfg.Validate()

		// Then
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrTokenRequired)
	})
}

// TestAgentConfig_GoLibConfig_WhenLoaded_ThenSafeDefaultsApplied is serial:
// it arranges the process environment with t.Setenv.
//
//nolint:paralleltest // t.Setenv cannot run in parallel tests
func TestAgentConfig_GoLibConfig_WhenLoaded_ThenSafeDefaultsApplied(t *testing.T) {
	// Given
	t.Setenv("HABAPA_API_TOKEN", "token")

	cfg, err := domain.LoadAgentConfig()
	require.NoError(t, err)

	// When
	goLibCfg := cfg.GoLibConfig()

	// Then
	assert.False(t, goLibCfg.Metrics.Enabled)
	assert.False(t, goLibCfg.Telemetry.Enabled)
	assert.False(t, goLibCfg.Debug)
	assert.Equal(t, "127.0.0.1", goLibCfg.API.Host)
	assert.Equal(t, 7700, goLibCfg.API.Port)
}
