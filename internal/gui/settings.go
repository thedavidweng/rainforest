package gui

import (
	"context"
	"fmt"
	"strings"

	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
	"github.com/thedavidweng/rainforest/internal/store"
)

type Settings struct {
	state *appState
}

type SettingsDTO struct {
	Region                 string `json:"region"`
	Evidence               string `json:"evidence,omitempty"`
	MaxMetadataConcurrency int    `json:"maxMetadataConcurrency"`
	MaxUploadConcurrency   int    `json:"maxUploadConcurrency"`
	DefaultConflictPolicy  string `json:"defaultConflictPolicy"`
	LaunchAtLogin          bool   `json:"launchAtLogin"`
	CloseToTray            bool   `json:"closeToTray"`
	NotificationsEnabled   bool   `json:"notificationsEnabled"`
	BackupsStopped         bool   `json:"backupsStopped"`
}

type SettingsInput struct {
	Region                 *string `json:"region,omitempty"`
	MaxMetadataConcurrency *int    `json:"maxMetadataConcurrency,omitempty"`
	MaxUploadConcurrency   *int    `json:"maxUploadConcurrency,omitempty"`
	DefaultConflictPolicy  *string `json:"defaultConflictPolicy,omitempty"`
	LaunchAtLogin          *bool   `json:"launchAtLogin,omitempty"`
	CloseToTray            *bool   `json:"closeToTray,omitempty"`
	NotificationsEnabled   *bool   `json:"notificationsEnabled,omitempty"`
	BackupsStopped         *bool   `json:"backupsStopped,omitempty"`
}

func (s *Settings) Get(ctx context.Context) (*SettingsDTO, error) {
	st, _, err := s.state.deps()
	if err != nil {
		return nil, err
	}
	cfg, ok := s.state.settingsSnapshot()
	if !ok {
		var err error
		cfg, err = st.GetSettings(ctx)
		if err != nil {
			return nil, toError(err)
		}
		s.state.cacheSettings(cfg)
	}
	if cfg.Region == "" {
		if cs, cErr := s.state.credVault(); cErr == nil {
			if creds, lErr := cs.Load(); lErr == nil && creds.Region != "" {
				cfg.Region = string(creds.Region)
			}
		}
	}
	return toSettingsDTO(cfg), nil
}

func (s *Settings) Update(ctx context.Context, in SettingsInput) (*SettingsDTO, error) {
	st, _, err := s.state.deps()
	if err != nil {
		return nil, err
	}
	cfg, ok := s.state.settingsSnapshot()
	if !ok {
		cfg, err = st.GetSettings(ctx)
		if err != nil {
			return nil, toError(err)
		}
	}

	regionChanged := false
	concurrencyChanged := false

	if in.Region != nil {
		r := strings.ToLower(strings.TrimSpace(*in.Region))
		if r != "" {
			if _, rErr := aphotos.ResolveRegion(aphotos.Region(r)); rErr != nil {
				return nil, toError(rErr)
			}
		}
		if r != cfg.Region {
			cfg.Region = r
			regionChanged = true
		}
	}

	if in.MaxMetadataConcurrency != nil {
		if *in.MaxMetadataConcurrency < 1 || *in.MaxMetadataConcurrency > 16 {
			return nil, newError(ErrValidationFailed, "maxMetadataConcurrency must be between 1 and 16", map[string]any{"field": "maxMetadataConcurrency"})
		}
		if *in.MaxMetadataConcurrency != cfg.MaxMetadataConcurrency {
			cfg.MaxMetadataConcurrency = *in.MaxMetadataConcurrency
			concurrencyChanged = true
		}
	}

	if in.MaxUploadConcurrency != nil {
		if *in.MaxUploadConcurrency < 1 || *in.MaxUploadConcurrency > 8 {
			return nil, newError(ErrValidationFailed, "maxUploadConcurrency must be between 1 and 8", map[string]any{"field": "maxUploadConcurrency"})
		}
		if *in.MaxUploadConcurrency != cfg.MaxUploadConcurrency {
			cfg.MaxUploadConcurrency = *in.MaxUploadConcurrency
			concurrencyChanged = true
		}
	}

	if in.DefaultConflictPolicy != nil {
		pol := aphotos.ConflictPolicy(strings.ToLower(strings.TrimSpace(*in.DefaultConflictPolicy)))
		switch pol {
		case aphotos.ConflictSkip, aphotos.ConflictRename, aphotos.ConflictFail:
			cfg.DefaultConflictPolicy = pol
		default:
			return nil, newError(ErrValidationFailed, fmt.Sprintf("invalid conflict policy %q", *in.DefaultConflictPolicy), map[string]any{"field": "defaultConflictPolicy"})
		}
	}

	if in.LaunchAtLogin != nil && *in.LaunchAtLogin != cfg.LaunchAtLogin {
		s.state.mu.RLock()
		hook := s.state.launchAtLoginFn
		s.state.mu.RUnlock()
		if hook != nil {
			if hErr := hook(*in.LaunchAtLogin); hErr != nil {
				return nil, toError(hErr)
			}
		}
		cfg.LaunchAtLogin = *in.LaunchAtLogin
	}

	if in.CloseToTray != nil {
		cfg.CloseToTray = *in.CloseToTray
	}
	if in.NotificationsEnabled != nil {
		cfg.NotificationsEnabled = *in.NotificationsEnabled
	}
	if in.BackupsStopped != nil {
		cfg.BackupsStopped = *in.BackupsStopped
	}

	if err := st.UpdateSettings(ctx, cfg); err != nil {
		s.state.invalidateSettingsCache()
		return nil, toError(err)
	}
	s.state.cacheSettings(cfg)

	if regionChanged && cfg.Region != "" {
		if cs, cErr := s.state.credVault(); cErr == nil {
			if creds, lErr := cs.Load(); lErr == nil {
				creds.Region = aphotos.Region(cfg.Region)
				if saveErr := cs.Save(creds); saveErr == nil {
					_ = s.state.reopen(ctx)
				}
			}
		}
	} else if concurrencyChanged {
		_ = s.state.reopen(ctx)
	}

	return toSettingsDTO(cfg), nil
}

func toSettingsDTO(cfg store.Settings) *SettingsDTO {
	dto := &SettingsDTO{
		Region:                 cfg.Region,
		MaxMetadataConcurrency: cfg.MaxMetadataConcurrency,
		MaxUploadConcurrency:   cfg.MaxUploadConcurrency,
		DefaultConflictPolicy:  string(cfg.DefaultConflictPolicy),
		LaunchAtLogin:          cfg.LaunchAtLogin,
		CloseToTray:            cfg.CloseToTray,
		NotificationsEnabled:   cfg.NotificationsEnabled,
		BackupsStopped:         cfg.BackupsStopped,
	}
	if cfg.Region != "" {
		if rc, err := aphotos.ResolveRegion(aphotos.Region(strings.ToLower(strings.TrimSpace(cfg.Region)))); err == nil {
			dto.Evidence = string(rc.Evidence)
		}
	}
	return dto
}
