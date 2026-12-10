package chatd

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmetrics"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestServer_DBMetricsRouteAttribution(t *testing.T) {
	t.Parallel()

	t.Run("BackgroundContexts", func(t *testing.T) {
		t.Parallel()

		db, ps := dbtestutil.NewDB(t)
		reg := prometheus.NewRegistry()
		meteredDB := dbmetrics.NewQueryMetrics(db, testutil.Logger(t), reg)

		clk := quartz.NewMock(t)

		srv, err := New(ps, Config{
			Database: meteredDB,
			Logger:   testutil.Logger(t),
			Clock:    clk,
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, srv.Close())
		})

		// Server root context and config cache use chatd/worker.
		require.Equal(t, dbMetricRouteWorker, httpmw.ExtractHTTPRoute(srv.ctx))
		require.Equal(t, dbMetricMethodInternal, httpmw.ExtractHTTPMethod(srv.ctx))
		require.Equal(t, dbMetricRouteWorker, httpmw.ExtractHTTPRoute(srv.configCache.ctx))
		require.Equal(t, dbMetricMethodInternal, httpmw.ExtractHTTPMethod(srv.configCache.ctx))

		// Stream sync poller uses chatd/stream.
		require.Equal(t, dbMetricRouteStream, httpmw.ExtractHTTPRoute(srv.streamSyncPoller.ctx))
		require.Equal(t, dbMetricMethodInternal, httpmw.ExtractHTTPMethod(srv.streamSyncPoller.ctx))

		// Verify a stream sync poll query is attributed to chatd/stream.
		_, unregister := srv.streamSyncPoller.Register(uuid.New())
		t.Cleanup(unregister)
		srv.streamSyncPoller.pollOnce()
		require.Equal(t, 1, promhelp.CounterValue(t, reg, "coderd_db_query_counts_total", prometheus.Labels{
			"route":  dbMetricRouteStream,
			"method": dbMetricMethodInternal,
			"query":  "GetChatStreamSyncRows",
		}))

		// Verify detached inflight context uses chatd/background rather than
		// inheriting an originating HTTP route.
		httpCtx := httpmw.WithHTTPRoute(context.Background(), "/api/experimental/chats/{chat}/messages", http.MethodPost)
		inflightCtx, stop := srv.inflightContext(httpCtx)
		t.Cleanup(stop)
		require.Equal(t, dbMetricRouteBackground, httpmw.ExtractHTTPRoute(inflightCtx))
		require.Equal(t, dbMetricMethodInternal, httpmw.ExtractHTTPMethod(inflightCtx))
	})

	t.Run("HTTPCallerRoutePreserved", func(t *testing.T) {
		t.Parallel()

		db, ps := dbtestutil.NewDB(t)
		reg := prometheus.NewRegistry()
		meteredDB := dbmetrics.NewQueryMetrics(db, testutil.Logger(t), reg)

		srv, err := New(ps, Config{
			Database: meteredDB,
			Logger:   testutil.Logger(t),
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, srv.Close())
		})

		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
			OrganizationID: org.ID,
			IsDefault:      true,
		})
		chat := dbgen.Chat(t, db, database.Chat{
			OwnerID:           user.ID,
			OrganizationID:    org.ID,
			LastModelConfigID: model.ID,
			Title:             "before",
		})

		const httpRoute = "/api/experimental/chats/{chat}"
		httpCtx := httpmw.WithHTTPRoute(testutil.Context(t, testutil.WaitShort), httpRoute, http.MethodPatch)

		_, wrote, err := srv.RenameChatTitle(httpCtx, chat.ID, "after")
		require.NoError(t, err)
		require.True(t, wrote)

		require.GreaterOrEqual(t, promhelp.CounterValue(t, reg, "coderd_db_query_counts_total", prometheus.Labels{
			"route":  httpRoute,
			"method": http.MethodPatch,
			"query":  "UpdateChatTitleByID",
		}), 1)
	})

	t.Run("WorkerGenerationAndMaintenanceLabels", func(t *testing.T) {
		t.Parallel()

		db, ps := dbtestutil.NewDB(t)
		reg := prometheus.NewRegistry()
		meteredDB := dbmetrics.NewQueryMetrics(db, testutil.Logger(t), reg)

		anthropicURL := chattest.NewAnthropic(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse(`{"label":"Responded"}`)
			}
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("hello")...)
		})

		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		provider := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderTypeAnthropic}, func(params *database.InsertAIProviderParams) {
			params.BaseUrl = anthropicURL
		})
		dbgen.AIProviderKey(t, db, database.AIProviderKey{ProviderID: provider.ID})
		model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
			Model:          "claude-sonnet-4-20250514",
			IsDefault:      true,
			AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
			OrganizationID: org.ID,
		})

		var transportFactory atomic.Pointer[aibridge.TransportFactory]
		var mockTransport aibridge.TransportFactory = chattest.NewMockAIBridgeTransport(t, anthropicURL, chattest.WithPreservePath())
		transportFactory.Store(&mockTransport)

		// Seed a chat before Start so the startup probe observes HasChats=true
		// and runs the initial auto-archive pass.
		dbgen.Chat(t, db, database.Chat{
			OwnerID:           user.ID,
			OrganizationID:    org.ID,
			LastModelConfigID: model.ID,
			Title:             "existing chat",
		})

		srv, err := New(ps, Config{
			Database:                 meteredDB,
			Logger:                   testutil.Logger(t),
			PrometheusRegistry:       reg,
			AIBridgeTransportFactory: &transportFactory,
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, srv.Close())
		})
		srv.Start()

		ctx := testutil.Context(t, testutil.WaitShort)
		created, err := srv.CreateChat(ctx, CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			CreatedBy:          user.ID,
			Title:              "test chat",
			TitleSource:        database.ChatTitleSourceUser,
			ModelConfigID:      model.ID,
			ClientType:         database.ChatClientTypeApi,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hi")},
		})
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			c, err := db.GetChatByID(ctx, created.ID)
			return err == nil && c.Status == database.ChatStatusWaiting
		}, testutil.WaitShort, testutil.IntervalFast)
		require.NoError(t, WaitUntilIdleForTest(ctx, srv))

		// Acquisition ran under chatd/worker.
		require.GreaterOrEqual(t, promhelp.CounterValue(t, reg, "coderd_db_query_counts_total", prometheus.Labels{
			"route":  dbMetricRouteWorker,
			"method": dbMetricMethodInternal,
			"query":  "GetChatWorkerAcquisitionCandidates",
		}), 1)

		// Generation ran under chatd/generation (both direct and transactional queries).
		require.GreaterOrEqual(t, promhelp.CounterValue(t, reg, "coderd_db_query_counts_total", prometheus.Labels{
			"route":  dbMetricRouteGeneration,
			"method": dbMetricMethodInternal,
			"query":  "GetChatMessagesForPromptByChatID",
		}), 1)
		require.GreaterOrEqual(t, promhelp.CounterValue(t, reg, "coderd_db_query_counts_total", prometheus.Labels{
			"route":  dbMetricRouteGeneration,
			"method": dbMetricMethodInternal,
			"query":  "InsertChatMessages",
		}), 1)

		// Post-turn background summary/status work ran under chatd/background.
		require.GreaterOrEqual(t, promhelp.CounterValue(t, reg, "coderd_db_query_counts_total", prometheus.Labels{
			"route":  dbMetricRouteBackground,
			"method": dbMetricMethodInternal,
			"query":  "UpdateChatLastTurnSummary",
		}), 1)

		// Auto-archive loop runs its initial pass asynchronously under chatd/maintenance.
		require.Eventually(t, func() bool {
			m := promhelp.MetricValue(t, reg, "coderd_db_query_counts_total", prometheus.Labels{
				"route":  dbMetricRouteMaintenance,
				"method": dbMetricMethodInternal,
				"query":  "GetChatAutoArchiveDays",
			})
			return m != nil && m.GetCounter().GetValue() >= 1
		}, testutil.WaitShort, testutil.IntervalFast)
	})
}
