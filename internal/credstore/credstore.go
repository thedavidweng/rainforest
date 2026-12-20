package credstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
)

var ErrNotConfigured = errors.New("credentials not configured")

type HostOverrides struct {
	DriveURL     string `json:"driveUrl,omitempty"`
	UploadURL    string `json:"uploadUrl,omitempty"`
	ThumbnailURL string `json:"thumbnailUrl,omitempty"`
}

type Credentials struct {
	Region       aphotos.Region    `json:"region"`
	Cookies      map[string]string `json:"cookies"`
	DriveURL     string            `json:"driveUrl,omitempty"`
	UploadURL    string            `json:"uploadUrl,omitempty"`
	ThumbnailURL string            `json:"thumbnailUrl,omitempty"`
}

type Store interface {
	Load() (Credentials, error)
	Save(creds Credentials) error
	ImportCookies(rawInput, explicitRegion string, overrides HostOverrides) (Credentials, error)
	ImportCookieFile(path, explicitRegion string, overrides HostOverrides) (Credentials, error)
	Clear() error
	CheckPermissions() (ok bool, msg, hint string)
	Path() string
}

type FileStore struct {
	mu         sync.Mutex
	path       string
	cached     Credentials
	cacheMtime int64
	cacheSize  int64
	cacheValid bool
}

func NewFileStore(path string) *FileStore {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		cleaned = DefaultVaultPath()
	}
	if cleaned != "" {
		cleaned = filepath.Clean(cleaned)
	}
	return &FileStore{path: cleaned}
}

func ResolveDataDir(primary string, configDirFn, homeDirFn func() (string, error)) (string, error) {
	var raw string
	if strings.TrimSpace(primary) != "" {
		raw = strings.TrimSpace(primary)
	} else {
		if configDirFn == nil {
			configDirFn = os.UserConfigDir
		}
		if homeDirFn == nil {
			homeDirFn = os.UserHomeDir
		}
		if cfgDir, err := configDirFn(); err == nil && strings.TrimSpace(cfgDir) != "" {
			raw = filepath.Join(strings.TrimSpace(cfgDir), "rainforest")
		} else if homeDir, hErr := homeDirFn(); hErr == nil && strings.TrimSpace(homeDir) != "" {
			raw = filepath.Join(strings.TrimSpace(homeDir), ".config", "rainforest")
		}
	}
	if raw == "" {
		return "", errors.New("cannot resolve persistent user data directory: neither user config directory nor home directory is available")
	}
	cleaned := filepath.Clean(raw)
	if !filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("refusing non-absolute user data directory %q", cleaned)
	}
	tmpClean := filepath.Clean(os.TempDir())
	if tmpClean != "" && tmpClean != "." && tmpClean != string(filepath.Separator) {
		rel, rErr := filepath.Rel(tmpClean, cleaned)
		if rErr == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
			return "", fmt.Errorf("refusing temporary directory %q for persistent credentials and state", cleaned)
		}
	}
	if err := os.MkdirAll(cleaned, 0o700); err != nil {
		return "", fmt.Errorf("create persistent user data directory: %w", err)
	}
	if err := enforceDirPermissions(cleaned); err != nil {
		return "", fmt.Errorf("secure persistent user data directory: %w", err)
	}
	return cleaned, nil
}

func DefaultDataDir() string {
	if dir, err := ResolveDataDir("", os.UserConfigDir, os.UserHomeDir); err == nil {
		return dir
	}
	if dir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(dir) != "" {
		return filepath.Join(strings.TrimSpace(dir), "rainforest")
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(strings.TrimSpace(home), ".config", "rainforest")
	}
	return ""
}

func DefaultVaultPath() string {
	dir := DefaultDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "credentials.json")
}

func (s *FileStore) Path() string {
	return s.path
}

func (s *FileStore) Load() (Credentials, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.path == "" {
		return Credentials{}, errors.New("credential vault path is not configured: persistent user data directory unavailable")
	}
	if s.cacheValid {
		if info, err := os.Stat(s.path); err == nil && info.ModTime().UnixNano() == s.cacheMtime && info.Size() == s.cacheSize {
			return cloneCredentials(s.cached), nil
		}
		s.cacheValid = false
		s.cached = Credentials{}
	}
	before, beforeErr := os.Stat(s.path)
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Credentials{}, ErrNotConfigured
		}
		return Credentials{}, fmt.Errorf("read credential vault: %s", aphotos.Redact(err.Error()))
	}

	var stored Credentials
	if err := json.Unmarshal(data, &stored); err != nil {
		return Credentials{}, fmt.Errorf("parse credential vault: %s", aphotos.Redact(err.Error()))
	}
	normalized, err := ValidateAndNormalize(stored.Cookies, string(stored.Region), HostOverrides{
		DriveURL:     stored.DriveURL,
		UploadURL:    stored.UploadURL,
		ThumbnailURL: stored.ThumbnailURL,
	})
	if err != nil {
		return Credentials{}, err
	}
	if after, statErr := os.Stat(s.path); statErr == nil && beforeErr == nil &&
		before.ModTime().UnixNano() == after.ModTime().UnixNano() && before.Size() == after.Size() {
		s.cached = cloneCredentials(normalized)
		s.cacheMtime = after.ModTime().UnixNano()
		s.cacheSize = after.Size()
		s.cacheValid = true
	}
	return normalized, nil
}

func (s *FileStore) Save(creds Credentials) error {
	normalized, err := ValidateAndNormalize(creds.Cookies, string(creds.Region), HostOverrides{
		DriveURL:     creds.DriveURL,
		UploadURL:    creds.UploadURL,
		ThumbnailURL: creds.ThumbnailURL,
	})
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.cacheValid = false
	s.cached = Credentials{}

	if s.path == "" {
		return errors.New("credential vault path is not configured: persistent user data directory unavailable")
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create credential directory: %w", err)
	}
	if err := enforceDirPermissions(dir); err != nil {
		return fmt.Errorf("secure credential directory: %w", err)
	}

	payload, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal credentials: %w", err)
	}
	payload = append(payload, '\n')

	tmpFile, err := os.CreateTemp(dir, ".credentials-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp credential file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := func() {
		_ = os.Remove(tmpPath)
	}

	if err := enforceFilePermissions(tmpPath); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return fmt.Errorf("secure temp credential file: %w", err)
	}
	if _, err := tmpFile.Write(payload); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return fmt.Errorf("write temp credential file: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		cleanup()
		return fmt.Errorf("sync temp credential file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close temp credential file: %w", err)
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		cleanup()
		return fmt.Errorf("commit credential file: %w", err)
	}
	if err := enforceFilePermissions(s.path); err != nil {
		return fmt.Errorf("secure credential file: %w", err)
	}
	return nil
}

func (s *FileStore) ImportCookies(rawInput, explicitRegion string, overrides HostOverrides) (Credentials, error) {
	parsed, err := ParseCookiesData([]byte(rawInput))
	if err != nil {
		return Credentials{}, err
	}
	return s.importParsedCookies(parsed, explicitRegion, overrides)
}

func (s *FileStore) ImportCookieFile(path, explicitRegion string, overrides HostOverrides) (Credentials, error) {
	parsed, err := ParseCookieFile(path)
	if err != nil {
		return Credentials{}, err
	}
	return s.importParsedCookies(parsed, explicitRegion, overrides)
}

func (s *FileStore) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cacheValid = false
	s.cached = Credentials{}

	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove credential vault: %w", err)
	}
	return nil
}

func (s *FileStore) CheckPermissions() (ok bool, msg, hint string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return checkVaultPermissions(s.path)
}

func ValidateAndNormalize(rawCookies map[string]string, explicitRegion string, overrides HostOverrides) (Credentials, error) {
	if len(rawCookies) == 0 {
		return Credentials{}, &aphotos.ConfigError{
			Field:   "cookies",
			Message: "no cookies provided",
		}
	}

	normalized := make(map[string]string, len(rawCookies))
	for k, v := range rawCookies {
		ck := aphotos.CanonicalCookieKey(k)
		val := strings.TrimSpace(v)
		if ck != "" && val != "" {
			normalized[ck] = val
		}
	}
	if len(normalized) == 0 {
		return Credentials{}, &aphotos.ConfigError{
			Field:   "cookies",
			Message: "no valid cookies provided",
		}
	}

	region := aphotos.Region(strings.ToLower(strings.TrimSpace(explicitRegion)))
	if region == "" {
		inferred, err := aphotos.InferRegionFromCookies(normalized)
		if err != nil {
			return Credentials{}, redactError(err)
		}
		region = inferred
	}

	rc, err := aphotos.ResolveRegion(region)
	if err != nil {
		return Credentials{}, redactError(err)
	}

	canonicalCookies := make(map[string]string, len(rc.RequiredCookies))
	for _, reqCookie := range rc.RequiredCookies {
		val := strings.TrimSpace(normalized[reqCookie])
		if val == "" {
			return Credentials{}, &aphotos.ConfigError{
				Field:   "cookies",
				Message: fmt.Sprintf("missing required cookie %q for region %q", reqCookie, rc.Region),
			}
		}
		canonicalCookies[reqCookie] = val
	}

	opts := aphotos.Options{
		Region:       rc.Region,
		Cookies:      canonicalCookies,
		DriveURL:     strings.TrimSpace(overrides.DriveURL),
		UploadURL:    strings.TrimSpace(overrides.UploadURL),
		ThumbnailURL: strings.TrimSpace(overrides.ThumbnailURL),
	}
	client, err := aphotos.NewClient(opts)
	if err != nil {
		return Credentials{}, redactError(err)
	}
	_ = client.Close()

	return Credentials{
		Region:       rc.Region,
		Cookies:      canonicalCookies,
		DriveURL:     opts.DriveURL,
		UploadURL:    opts.UploadURL,
		ThumbnailURL: opts.ThumbnailURL,
	}, nil
}

func redactError(err error) error {
	if err == nil {
		return nil
	}
	if cfgErr, ok := errors.AsType[*aphotos.ConfigError](err); ok {
		return &aphotos.ConfigError{
			Field:   cfgErr.Field,
			Message: aphotos.Redact(cfgErr.Message),
		}
	}
	return errors.New(aphotos.Redact(err.Error()))
}

func cloneCredentials(in Credentials) Credentials {
	out := in
	if in.Cookies != nil {
		out.Cookies = make(map[string]string, len(in.Cookies))
		for k, v := range in.Cookies {
			out.Cookies[k] = v
		}
	}
	return out
}
