package audit_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/propagation"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/testutil"
)

func TestBaggage(t *testing.T) {
	t.Parallel()
	prop := propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	)

	expected := audit.WorkspaceBuildBaggage{
		IP: "127.0.0.1",
	}

	ctx, err := audit.BaggageToContext(context.Background(), expected)
	require.NoError(t, err)

	carrier := propagation.MapCarrier{}
	prop.Inject(ctx, carrier)
	bCtx := prop.Extract(ctx, carrier)
	got := audit.BaggageFromContext(bCtx)

	require.Equal(t, expected, got)
}

func TestResourceTarget_ChatTitleNotLeaked(t *testing.T) {
	t.Parallel()

	chat := database.Chat{
		ID:    uuid.UUID{1},
		Title: "sensitive-project-name",
	}
	target := audit.ResourceTarget(chat)
	require.NotContains(t, target, chat.Title,
		"ResourceTarget for Chat must not contain the title; it should use a UUID prefix")
}

func TestResourceTarget_MCPServerConfigSlugFallback(t *testing.T) {
	t.Parallel()

	config := database.MCPServerConfig{
		ID:          uuid.UUID{1},
		DisplayName: "GitHub MCP",
		Slug:        "github",
	}
	require.Equal(t, "GitHub MCP", audit.ResourceTarget(config))

	config.DisplayName = ""
	require.Equal(t, "github", audit.ResourceTarget(config))

	config.Slug = ""
	require.Equal(t, config.ID.String(), audit.ResourceTarget(config))
}

func TestInitRequest_APIKeyID(t *testing.T) {
	t.Parallel()

	key := database.APIKey{
		ID:        "abcdef1234",
		UserID:    uuid.UUID{1},
		ExpiresAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
	}
	expired := key
	expired.ExpiresAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name             string
		action           database.AuditAction
		status           int
		old              database.APIKey
		newVal           database.APIKey
		additionalFields any
		want             string
	}{
		{
			name:   "Create",
			action: database.AuditActionCreate,
			status: http.StatusCreated,
			newVal: key,
			want:   `{"api_key_id": "abcdef1234"}`,
		},
		{
			name:   "Login",
			action: database.AuditActionLogin,
			status: http.StatusCreated,
			newVal: key,
			want:   `{"api_key_id": "abcdef1234"}`,
		},
		{
			name:   "Logout",
			action: database.AuditActionLogout,
			status: http.StatusOK,
			old:    key,
			want:   `{"api_key_id": "abcdef1234"}`,
		},
		{
			// Expiring a key doesn't change its ID, so the diff never has it.
			name:   "Write",
			action: database.AuditActionWrite,
			status: http.StatusNoContent,
			old:    key,
			newVal: expired,
			want:   `{"api_key_id": "abcdef1234"}`,
		},
		{
			name:   "Delete",
			action: database.AuditActionDelete,
			status: http.StatusNoContent,
			old:    key,
			want:   `{"api_key_id": "abcdef1234"}`,
		},
		{
			name:             "KeepsAdditionalFields",
			action:           database.AuditActionCreate,
			status:           http.StatusCreated,
			newVal:           key,
			additionalFields: map[string]string{"foo": "bar"},
			want:             `{"api_key_id": "abcdef1234", "foo": "bar"}`,
		},
		{
			// A failed login never creates a key, so there's no ID to record.
			name:   "FailedLogin",
			action: database.AuditActionLogin,
			status: http.StatusUnauthorized,
			want:   `{}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			auditor := audit.NewMock()
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r = r.WithContext(httpmw.WithRequestID(r.Context(), uuid.UUID{2}))
			rw := &tracing.StatusWriter{ResponseWriter: httptest.NewRecorder()}

			aReq, commitAudit := audit.InitRequest[database.APIKey](rw, &audit.RequestParams{
				Audit:            auditor,
				Log:              slogtest.Make(t, nil),
				Request:          r,
				Action:           tt.action,
				AdditionalFields: tt.additionalFields,
			})
			aReq.Old = tt.old
			aReq.New = tt.newVal
			aReq.UserID = key.UserID
			rw.WriteHeader(tt.status)
			commitAudit()

			logs := auditor.AuditLogs()
			require.Len(t, logs, 1)
			require.JSONEq(t, tt.want, string(logs[0].AdditionalFields))
		})
	}
}

func TestInitRequest_OtherResourceHasNoAPIKeyID(t *testing.T) {
	t.Parallel()

	auditor := audit.NewMock()
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r = r.WithContext(httpmw.WithRequestID(r.Context(), uuid.UUID{2}))
	rw := &tracing.StatusWriter{ResponseWriter: httptest.NewRecorder()}

	aReq, commitAudit := audit.InitRequest[database.User](rw, &audit.RequestParams{
		Audit:   auditor,
		Log:     slogtest.Make(t, nil),
		Request: r,
		Action:  database.AuditActionCreate,
	})
	aReq.New = database.User{ID: uuid.UUID{1}, Username: "alice"}
	aReq.UserID = uuid.UUID{1}
	rw.WriteHeader(http.StatusCreated)
	commitAudit()

	logs := auditor.AuditLogs()
	require.Len(t, logs, 1)
	require.JSONEq(t, `{}`, string(logs[0].AdditionalFields))
}

func TestBackgroundAudit_APIKeyID(t *testing.T) {
	t.Parallel()

	auditor := audit.NewMock()
	ctx := testutil.Context(t, testutil.WaitShort)
	audit.BackgroundAudit(ctx, &audit.BackgroundAuditParams[database.APIKey]{
		Audit:            auditor,
		Log:              slogtest.Make(t, nil),
		UserID:           uuid.UUID{1},
		Status:           http.StatusNoContent,
		Action:           database.AuditActionDelete,
		AdditionalFields: json.RawMessage(`{"automatic_actor": "coder"}`),
		Old:              database.APIKey{ID: "abcdef1234", UserID: uuid.UUID{1}},
	})

	logs := auditor.AuditLogs()
	require.Len(t, logs, 1)
	require.JSONEq(t, `{"api_key_id": "abcdef1234", "automatic_actor": "coder"}`, string(logs[0].AdditionalFields))
}
