package workspacetraffic

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/scaletest/harness"
)

// Keep this allowlist separate from RunResult. Logs, error strings, headers and
// workspace names can all contain sensitive or arbitrarily large values.
type failureRecord struct {
	Case        int       `json:"case"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	AgentID     uuid.UUID `json:"agent_id"`
	Method      string    `json:"method"`
	Route       string    `json:"route"`
	Phase       string    `json:"phase"`
	Reason      string    `json:"reason"`
	StartedAt   time.Time `json:"started_at"`
	ElapsedMS   int64     `json:"elapsed_ms"`
	PTYHash     string    `json:"pty_hash,omitempty"`
}

// WriteFailureReport emits one bounded JSON line per failed traffic case and a
// final count for detecting incomplete captures. Call after the harness joins,
// with the original runners indexed by their decimal case IDs. Skipped IDs may
// be nil. The route is the configured entry point, not a measured network hop.
func WriteFailureReport(w io.Writer, results harness.Results, runners []*Runner) error {
	failures := 0
	for _, run := range results.Runs {
		if run.Error == nil {
			continue
		}
		i, err := strconv.Atoi(run.ID)
		if err != nil || i < 0 || i >= len(runners) || runners[i] == nil {
			return xerrors.New("missing traffic runner for failed case")
		}
		r := runners[i]
		phase := r.phase
		if phase == "" {
			phase = "unknown"
		}
		record := failureRecord{
			Case: i, WorkspaceID: r.cfg.WorkspaceID, AgentID: r.cfg.AgentID,
			Method: r.cfg.method(), Route: r.cfg.route(), Phase: phase,
			Reason: failureReason(run.Error), StartedAt: run.StartedAt.UTC(), ElapsedMS: run.DurationMS,
		}
		// Join to a fingerprint of the agent's message_id, not the raw
		// reconnect identifier. Other methods have no PTY session.
		if record.Method == connectionMethodWebTerminal && r.reconnect != uuid.Nil {
			sum := sha256.Sum256([]byte(r.reconnect.String()))
			record.PTYHash = hex.EncodeToString(sum[:16])
		}
		data, err := json.Marshal(record)
		if err != nil {
			return xerrors.Errorf("marshal traffic evidence: %w", err)
		}
		if _, err := fmt.Fprintf(w, "traffic-evidence %s\n", data); err != nil {
			return xerrors.Errorf("write traffic evidence: %w", err)
		}
		failures++
	}
	if failures != results.TotalFail || len(results.Runs) != results.TotalRuns || results.TotalPass+failures != results.TotalRuns {
		return xerrors.New("traffic evidence does not reconcile with harness totals")
	}
	_, err := fmt.Fprintf(w, "traffic-summary {\"total\":%d,\"passed\":%d,\"failed\":%d}\n", results.TotalRuns, results.TotalPass, failures)
	return err
}

func (c Config) method() string {
	switch {
	case c.App.Name != "":
		return connectionMethodApp
	case c.SSH:
		return connectionMethodSSH
	default:
		return connectionMethodWebTerminal
	}
}

func (c Config) route() string {
	switch {
	case c.SSH && c.DisableDirect:
		return "ssh_derp"
	case c.SSH:
		return "ssh"
	case c.WebClient != nil:
		return "proxy"
	default:
		return "primary"
	}
}

func failureReason(err error) string {
	switch {
	case errors.Is(err, errNoData):
		return "no_data"
	case errors.Is(err, errConnectionClosedEarly):
		return "closed"
	case errors.Is(err, syscall.EPIPE):
		return "broken_pipe"
	case errors.Is(err, syscall.ECONNRESET):
		return "reset"
	case errors.Is(err, net.ErrClosed), errors.Is(err, io.ErrClosedPipe):
		return "closed"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "unexpected_eof"
	case errors.Is(err, io.EOF):
		return "eof"
	default:
		return connectionFailureReason(err)
	}
}
