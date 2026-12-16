// Package authzcov defines the file format in which test servers record the
// authorization checks each route makes. coderdtest writes it and
// scripts/scopecoverage reads it. The package has no dependencies so the
// reader does not link the test harness.
package authzcov

// DirEnv names the environment variable that turns recording on. When it
// holds an absolute path, every test server writes one JSON Lines file of
// Record values into that directory.
const DirEnv = "CODER_AUTHZ_COVERAGE_DIR"

// Record aggregates the requests one test server served for a method, route
// pattern, and outcome.
type Record struct {
	Method string `json:"method"`
	Route  string `json:"route"`
	// OK is true when the response status was below 400. Only those requests
	// ran to completion, so only they show every check a route makes.
	OK       bool    `json:"ok"`
	Requests int     `json:"requests"`
	Checks   []Check `json:"checks"`
}

// Check is a distinct authorization check and the number of requests it was
// seen in.
type Check struct {
	SubjectType string `json:"subject_type"`
	Resource    string `json:"resource"`
	Action      string `json:"action"`
	// Prepared is true for a check prepared as a SQL filter or evaluated per
	// object later, rather than decided on the spot.
	Prepared   bool `json:"prepared,omitempty"`
	Authorized bool `json:"authorized"`
	Requests   int  `json:"requests"`
}
