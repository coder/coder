package coderdtest

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/coder/coder/v2/coderd/coderdtest/authzcov"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
)

type authzCoverageRoute struct {
	method string
	route  string
	ok     bool
}

type authzCoverageRouteStats struct {
	requests int
	checks   map[rbac.AuthzCheck]int
}

type authzCoverage struct {
	mu     sync.Mutex
	routes map[authzCoverageRoute]*authzCoverageRouteStats
}

// enableAuthzCoverage returns a sink that aggregates the checks of every
// request and writes them to dir when the test ends. It returns nil when
// authorizer cannot be made to record checks.
func enableAuthzCoverage(t testing.TB, dir string, authorizer rbac.Authorizer) func(httpmw.AuthzRequestRecord) {
	t.Helper()

	// Tests assert on the concrete *RecordingAuthorizer, so the recorder goes
	// inside it. Any other authorizer is a test double whose decisions say
	// nothing about what a route requires.
	recording, ok := authorizer.(*RecordingAuthorizer)
	if !ok {
		return nil
	}
	recording.Wrapped = rbac.Recorder(recording.Wrapped)

	coverage := &authzCoverage{routes: make(map[authzCoverageRoute]*authzCoverageRouteStats)}
	t.Cleanup(func() {
		if err := coverage.write(dir); err != nil {
			t.Errorf("write authz coverage: %v", err)
		}
	})
	return coverage.record
}

func (c *authzCoverage) record(record httpmw.AuthzRequestRecord) {
	if record.RoutePattern == "" {
		return
	}
	key := authzCoverageRoute{
		method: record.Method,
		route:  record.RoutePattern,
		ok:     record.Status < 400,
	}
	seen := make(map[rbac.AuthzCheck]struct{}, len(record.Checks))
	for _, check := range record.Checks {
		seen[check] = struct{}{}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	stats, ok := c.routes[key]
	if !ok {
		stats = &authzCoverageRouteStats{checks: make(map[rbac.AuthzCheck]int)}
		c.routes[key] = stats
	}
	stats.requests++
	for check := range seen {
		stats.checks[check]++
	}
}

func (c *authzCoverage) write(dir string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.routes) == 0 {
		return nil
	}

	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "authz-*.jsonl")
	if err != nil {
		return err
	}
	defer file.Close()

	w := bufio.NewWriter(file)
	enc := json.NewEncoder(w)
	for key, stats := range c.routes {
		record := authzcov.Record{
			Method:   key.method,
			Route:    key.route,
			OK:       key.ok,
			Requests: stats.requests,
			Checks:   make([]authzcov.Check, 0, len(stats.checks)),
		}
		for check, requests := range stats.checks {
			record.Checks = append(record.Checks, authzcov.Check{
				SubjectType: string(check.SubjectType),
				Resource:    check.ObjectType,
				Action:      string(check.Action),
				Prepared:    check.Prepared,
				Authorized:  check.Authorized,
				Requests:    requests,
			})
		}
		if err := enc.Encode(record); err != nil {
			return err
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return file.Close()
}

// authzCoverageDir returns the absolute directory to write coverage to, or ""
// when recording is off. Tests run with their package directory as the working
// directory, so a relative path would scatter files across the tree.
func authzCoverageDir() string {
	dir := os.Getenv(authzcov.DirEnv)
	if dir == "" || !filepath.IsAbs(dir) {
		return ""
	}
	return dir
}
