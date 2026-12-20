package gui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
	"github.com/thedavidweng/rainforest/internal/credstore"
)

type DoctorCheckDTO struct {
	Grade   int    `json:"grade"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	Hint    string `json:"hint,omitempty"`
}

type DoctorReportDTO struct {
	Healthy      bool             `json:"healthy"`
	Unconfigured bool             `json:"unconfigured,omitempty"`
	Region       string           `json:"region,omitempty"`
	Evidence     string           `json:"evidence,omitempty"`
	Checks       []DoctorCheckDTO `json:"checks"`
}

type DoctorOptions struct {
	WriteProbe bool `json:"writeProbe,omitempty"`
	Confirm    bool `json:"confirm,omitempty"`
}

func (s *Settings) Doctor(ctx context.Context) (*DoctorReportDTO, error) {
	return s.runDoctor(ctx, false)
}

func (s *Settings) DoctorWithWriteProbe(ctx context.Context, confirm bool) (*DoctorReportDTO, error) {
	if !confirm {
		return nil, newError(ErrValidationFailed, "write probe requires explicit confirmation before creating and trashing a temporary remote folder", map[string]any{"field": "confirm"})
	}
	return s.runDoctor(ctx, true)
}

func (s *Settings) runDoctor(ctx context.Context, writeProbe bool) (*DoctorReportDTO, error) {
	st, _, err := s.state.deps()
	if err != nil {
		return nil, err
	}
	cs, err := s.state.credVault()
	if err != nil {
		return nil, err
	}
	s.state.mu.RLock()
	opts := s.state.opts
	s.state.mu.RUnlock()

	var checks []DoctorCheckDTO
	vaultPath := cs.Path()
	if _, statErr := os.Stat(vaultPath); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			checks = append(checks, doctorCheck(1, "vault_permissions", "skipped", true, fmt.Sprintf("credential vault %s not yet created", vaultPath), ""))
		} else {
			checks = append(checks, doctorCheck(1, "vault_permissions", "fail", false, aphotos.Redact(statErr.Error()), ""))
			return doctorReport(false, "", "", checks, false), nil
		}
	} else {
		permOK, msg, hint := cs.CheckPermissions()
		status := "pass"
		if !permOK {
			status = "warn"
		}
		checks = append(checks, doctorCheck(1, "vault_permissions", status, permOK, aphotos.Redact(msg), aphotos.Redact(hint)))
	}

	cfg, _ := st.GetSettings(ctx)
	creds, credErr := cs.Load()
	if credErr != nil {
		if errors.Is(credErr, credstore.ErrNotConfigured) {
			checks = append(checks, doctorCheck(2, "credentials_and_region", "warn", false,
				"No Amazon Photos credentials configured.",
				"Import browser cookies in Settings -> Account to connect your account."))
			for _, offline := range []struct {
				grade int
				name  string
			}{
				{3, "account_root_and_usage"},
				{4, "search_read_probe"},
				{5, "write_probe"},
			} {
				checks = append(checks, doctorCheck(offline.grade, offline.name, "skipped", true, "Skipped while offline.", ""))
			}
			return doctorReport(false, cfg.Region, "", checks, true), nil
		}

		checks = append(checks, doctorCheck(2, "credentials_and_region", "fail", false,
			aphotos.Redact(credErr.Error()),
			"Re-import valid session cookies and select your explicit Amazon marketplace region."))
		return doctorReport(false, cfg.Region, "", checks, false), nil
	}

	client, clientErr := aphotos.NewClient(aphotos.Options{
		Region:                 creds.Region,
		Cookies:                creds.Cookies,
		DriveURL:               creds.DriveURL,
		UploadURL:              creds.UploadURL,
		ThumbnailURL:           creds.ThumbnailURL,
		HTTPClient:             opts.HTTPClient,
		Transport:              opts.Transport,
		MaxMetadataConcurrency: cfg.MaxMetadataConcurrency,
		MaxUploadConcurrency:   cfg.MaxUploadConcurrency,
	})
	if clientErr != nil {
		checks = append(checks, doctorCheck(2, "credentials_and_region", "fail", false, aphotos.Redact(clientErr.Error()), ""))
		return doctorReport(false, string(creds.Region), "", checks, false), nil
	}
	defer func() { _ = client.Close() }()

	rc := client.RegionConfig()
	region := string(rc.Region)
	evidence := string(rc.Evidence)
	failedReport := func(grade int, name string, probeErr error) (*DoctorReportDTO, error) {
		checks = append(checks, doctorCheck(grade, name, "fail", false, aphotos.Redact(probeErr.Error()), doctorHintForError(probeErr)))
		return doctorReport(false, region, evidence, checks, false), nil
	}

	checks = append(checks, doctorCheck(2, "credentials_and_region", "pass", true,
		fmt.Sprintf("Region %s (%s) routed to %s with %d required cookies.", rc.Region, rc.Evidence, rc.Domain, len(rc.RequiredCookies)), ""))

	root, rootErr := client.GetRoot(ctx)
	if rootErr != nil {
		return failedReport(3, "account_root_and_usage", rootErr)
	}
	usage, usageErr := client.GetUsage(ctx)
	if usageErr != nil {
		return failedReport(3, "account_root_and_usage", usageErr)
	}
	checks = append(checks, doctorCheck(3, "account_root_and_usage", "pass", true,
		fmt.Sprintf("Root node %s verified (photos: %d, videos: %d).", root.ID, usage.Photo.Total.Count, usage.Video.Total.Count), ""))

	searchPage, searchErr := client.Search(ctx, aphotos.SearchOptions{Limit: 1})
	if searchErr != nil {
		return failedReport(4, "search_read_probe", searchErr)
	}
	checks = append(checks, doctorCheck(4, "search_read_probe", "pass", true,
		fmt.Sprintf("Search read probe succeeded (totalCount=%d).", searchPage.TotalCount), ""))

	if !writeProbe {
		checks = append(checks, doctorCheck(5, "write_probe", "skipped", true,
			"Write probe skipped (enable opt-in write probe with confirmation to test remote folder creation and trash).", ""))
		return doctorReport(true, region, evidence, checks, false), nil
	}

	probeName := fmt.Sprintf(".rainforest-doctor-probe-%d", time.Now().UTC().Unix())
	created, createErr := client.CreateFolder(ctx, probeName, root.ID)
	if createErr != nil {
		return failedReport(5, "write_probe", createErr)
	}
	if trashErr := client.MoveToTrash(ctx, []string{created.ID}); trashErr != nil {
		return failedReport(5, "write_probe", trashErr)
	}
	checks = append(checks, doctorCheck(5, "write_probe", "pass", true,
		fmt.Sprintf("Created and trashed temporary probe folder %s.", created.ID), ""))
	return doctorReport(true, region, evidence, checks, false), nil
}

func doctorCheck(grade int, name, status string, ok bool, message, hint string) DoctorCheckDTO {
	return DoctorCheckDTO{
		Grade:   grade,
		Name:    name,
		Status:  status,
		OK:      ok,
		Message: message,
		Hint:    hint,
	}
}

func doctorReport(healthy bool, region, evidence string, checks []DoctorCheckDTO, unconfigured bool) *DoctorReportDTO {
	return &DoctorReportDTO{
		Healthy:      healthy,
		Unconfigured: unconfigured,
		Region:       region,
		Evidence:     evidence,
		Checks:       checks,
	}
}

func doctorHintForError(err error) string {
	if _, ok := errors.AsType[*aphotos.AuthenticationError](err); ok {
		return "Session cookies were rejected (HTTP 401). Export fresh cookies from an active browser session and import them in Settings."
	}
	if _, ok := errors.AsType[*aphotos.PermissionError](err); ok {
		return "Access denied (HTTP 403). Verify that your account matches the configured Amazon marketplace region."
	}
	if _, ok := errors.AsType[*aphotos.RateLimitError](err); ok {
		return "Rate limited by Amazon Photos (HTTP 429). Wait for the Retry-After window and reduce concurrency."
	}
	if _, ok := errors.AsType[*aphotos.RemoteProtocolError](err); ok {
		return "Unexpected response shape from the unofficial Amazon Photos Web API; the remote endpoint contract may have changed."
	}
	return ""
}
