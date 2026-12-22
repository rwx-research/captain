package remote

import (
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/rwx-research/captain-cli/internal/errors"
	"github.com/rwx-research/captain-cli/internal/providers"
)

const AccessTokenHelp = "If you run Captain in CI, we recommend using a service account. " +
	"Create one in Organization Settings at https://cloud.rwx.com/. " +
	"For local use, you can create a personal access token at https://cloud.rwx.com/_/personal_access_tokens."

// ClientConfig is the configuration object for the Captain API client
type ClientConfig struct {
	Debug    bool
	Host     string
	Insecure bool
	Log      *zap.SugaredLogger
	Token    string
	Provider providers.Provider
	NewUUID  func() (uuid.UUID, error)
}

// Validate checks the configuration for errors
func (cfg ClientConfig) Validate() error {
	if cfg.Log == nil {
		return errors.NewInternalError("missing logger")
	}

	if cfg.Token == "" {
		return errors.NewConfigurationError(
			"Missing API token",
			"To use Captain Cloud, set the RWX_ACCESS_TOKEN environment variable.",
			AccessTokenHelp,
		)
	}

	return nil
}

// WithDefaults returns a copy of the configuration with defaults applied where necessary.
func (cfg ClientConfig) WithDefaults() ClientConfig {
	if cfg.Host == "" {
		cfg.Host = defaultHost
	}

	if cfg.NewUUID == nil {
		cfg.NewUUID = uuid.NewRandom
	}

	return cfg
}
