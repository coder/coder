package codersdk

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/xerrors"
)

// DebugProfileDurationMax is the maximum duration the server will accept
// for a profile collection. Callers should ensure their context deadline
// exceeds this to avoid premature cancellation.
const DebugProfileDurationMax = 60 * time.Second

// DebugProfileOptions are options for collecting debug profiles from the
// server via the consolidated /debug/profile endpoint.
type DebugProfileOptions struct {
	// Duration controls how long time-based profiles (cpu, trace) run.
	// Zero uses the server default (10s).
	Duration time.Duration
	// Profiles is the list of profile types to collect. Nil or empty uses
	// the server default (cpu, heap, allocs, block, mutex, goroutine).
	Profiles []string
}

// DebugCollectProfile fetches a tar.gz archive of pprof profiles from the
// server. The caller is responsible for closing the returned ReadCloser.
func (c *Client) DebugCollectProfile(ctx context.Context, opts DebugProfileOptions) (io.ReadCloser, error) {
	qp := url.Values{}
	if opts.Duration > 0 {
		qp.Set("duration", opts.Duration.String())
	}
	if len(opts.Profiles) > 0 {
		qp.Set("profiles", strings.Join(opts.Profiles, ","))
	}

	reqPath := "/api/v2/debug/profile"
	if len(qp) > 0 {
		reqPath += "?" + qp.Encode()
	}

	resp, err := c.Request(ctx, http.MethodPost, reqPath, nil)
	if err != nil {
		return nil, xerrors.Errorf("request debug profile: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, ReadBodyAsError(resp)
	}

	return resp.Body, nil
}

// HealthSection is a section of the deployment health report.
type HealthSection string

// If you add another const below, make sure to add it to HealthSections!
const (
	HealthSectionDERP               HealthSection = "DERP"
	HealthSectionAccessURL          HealthSection = "AccessURL"
	HealthSectionWebsocket          HealthSection = "Websocket"
	HealthSectionDatabase           HealthSection = "Database"
	HealthSectionWorkspaceProxy     HealthSection = "WorkspaceProxy"
	HealthSectionProvisionerDaemons HealthSection = "ProvisionerDaemons"
	HealthSectionPubsub             HealthSection = "Pubsub"
)

// HealthSections lists every section that can be dismissed.
var HealthSections = []HealthSection{
	HealthSectionDERP,
	HealthSectionAccessURL,
	HealthSectionWebsocket,
	HealthSectionDatabase,
	HealthSectionWorkspaceProxy,
	HealthSectionProvisionerDaemons,
	HealthSectionPubsub,
}

// HealthSettings holds the health sections that administrators dismissed.
type HealthSettings struct {
	DismissedHealthchecks []HealthSection `json:"dismissed_healthchecks"`
}

// UpdateHealthSettings is the request to replace the dismissed health sections.
type UpdateHealthSettings struct {
	DismissedHealthchecks []HealthSection `json:"dismissed_healthchecks"`
}

// HealthSettings returns the health sections that administrators dismissed.
func (c *Client) HealthSettings(ctx context.Context) (HealthSettings, error) {
	res, err := c.Request(ctx, http.MethodGet, "/api/v2/debug/health/settings", nil)
	if err != nil {
		return HealthSettings{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return HealthSettings{}, ReadBodyAsError(res)
	}
	var settings HealthSettings
	return settings, ReadBodyAsJSON(res, &settings)
}

// PutHealthSettings replaces the dismissed health sections. It returns an error
// if settings equal the current ones.
func (c *Client) PutHealthSettings(ctx context.Context, settings HealthSettings) error {
	res, err := c.Request(ctx, http.MethodPut, "/api/v2/debug/health/settings", settings)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode == http.StatusNoContent {
		return xerrors.New("health settings not modified")
	}
	if res.StatusCode != http.StatusOK {
		return ReadBodyAsError(res)
	}
	return nil
}
