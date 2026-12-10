package dbmetrics_test

import (
	"bytes"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/sloghuman"
	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbmetrics"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/testutil"
)

func TestInTxMetrics(t *testing.T) {
	t.Parallel()

	successLabels := prometheus.Labels{
		"success": "true",
		"tx_id":   "unlabeled",
	}
	const inTxHistMetricName = "coderd_db_tx_duration_seconds"
	const inTxCountMetricName = "coderd_db_tx_executions_count"
	t.Run("QueryMetrics", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		reg := prometheus.NewRegistry()
		db = dbmetrics.NewQueryMetrics(db, testutil.Logger(t), reg)

		err := db.InTx(func(s database.Store) error {
			return nil
		}, nil)
		require.NoError(t, err)

		// Check that the metrics are registered
		inTxMetric := promhelp.HistogramValue(t, reg, inTxHistMetricName, successLabels)
		require.NotNil(t, inTxMetric)
		require.Equal(t, uint64(1), inTxMetric.GetSampleCount())
	})

	t.Run("DBMetrics", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		reg := prometheus.NewRegistry()
		db = dbmetrics.NewDBMetrics(db, testutil.Logger(t), reg)

		err := db.InTx(func(s database.Store) error {
			return nil
		}, nil)
		require.NoError(t, err)

		// Check that the metrics are registered
		inTxMetric := promhelp.HistogramValue(t, reg, inTxHistMetricName, successLabels)
		require.NotNil(t, inTxMetric)
		require.Equal(t, uint64(1), inTxMetric.GetSampleCount())
	})

	// Test log output and metrics on failures
	// Log example:
	//  [erro]  database transaction hit serialization error and had to retry  success=false  executions=2  id=foobar_factory
	t.Run("SerializationError", func(t *testing.T) {
		t.Parallel()

		var output bytes.Buffer
		logger := slog.Make(sloghuman.Sink(&output))

		reg := prometheus.NewRegistry()
		db, _ := dbtestutil.NewDB(t)
		db = dbmetrics.NewDBMetrics(db, logger, reg)
		const id = "foobar_factory"

		txOpts := database.DefaultTXOptions().WithID(id)
		database.IncrementExecutionCount(txOpts) // 2 executions

		err := db.InTx(func(s database.Store) error {
			return xerrors.Errorf("some dumb error")
		}, txOpts)
		require.Error(t, err)

		// Check that the metrics are registered
		inTxHistMetric := promhelp.HistogramValue(t, reg, inTxHistMetricName, prometheus.Labels{
			"success": "false",
			"tx_id":   id,
		})
		require.NotNil(t, inTxHistMetric)
		require.Equal(t, uint64(1), inTxHistMetric.GetSampleCount())

		inTxCountMetric := promhelp.CounterValue(t, reg, inTxCountMetricName, prometheus.Labels{
			"success": "false",
			"retries": "1",
			"tx_id":   id,
		})
		require.NotNil(t, inTxCountMetric)
		require.Equal(t, 1, inTxCountMetric)

		// Also check the logs
		require.Contains(t, output.String(), "some dumb error")
		require.Contains(t, output.String(), "database transaction hit serialization error and had to retry")
		require.Contains(t, output.String(), "success=false")
		require.Contains(t, output.String(), "executions=2")
		require.Contains(t, output.String(), "id="+id)
	})
}

func TestQueryMetricsRouteLabels(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	reg := prometheus.NewRegistry()
	db = dbmetrics.NewQueryMetrics(db, testutil.Logger(t), reg)

	ctx := testutil.Context(t, testutil.WaitShort)
	workerCtx := httpmw.WithHTTPRoute(ctx, "chatd/worker", "INTERNAL")

	_, err := db.Ping(workerCtx)
	require.NoError(t, err)

	count := promhelp.CounterValue(t, reg, "coderd_db_query_counts_total", prometheus.Labels{
		"route":  "chatd/worker",
		"method": "INTERNAL",
		"query":  "Ping",
	})
	require.Equal(t, 1, count)
}

func TestQueryMetricsInTx(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	reg := prometheus.NewRegistry()
	db = dbmetrics.NewQueryMetrics(db, testutil.Logger(t), reg)

	ctx := testutil.Context(t, testutil.WaitShort)
	genCtx := httpmw.WithHTTPRoute(ctx, "chatd/generation", "INTERNAL")

	const txID = "nested_tx_test"
	err := db.InTx(func(tx database.Store) error {
		_, err := tx.GetDefaultOrganization(genCtx)
		if err != nil {
			return err
		}
		// Nested InTx must reuse the active transaction without double-recording
		// transaction metrics while still recording per-query metrics.
		return tx.InTx(func(nested database.Store) error {
			_, err := nested.GetDefaultOrganization(genCtx)
			return err
		}, database.DefaultTXOptions().WithID("nested_inner"))
	}, database.DefaultTXOptions().WithID(txID))
	require.NoError(t, err)

	count := promhelp.CounterValue(t, reg, "coderd_db_query_counts_total", prometheus.Labels{
		"route":  "chatd/generation",
		"method": "INTERNAL",
		"query":  "GetDefaultOrganization",
	})
	require.Equal(t, 2, count)

	txExecCount := promhelp.CounterValue(t, reg, "coderd_db_tx_executions_count", prometheus.Labels{
		"success": "true",
		"retries": "0",
		"tx_id":   txID,
	})
	require.Equal(t, 1, txExecCount)

	// Nested InTx must not emit its own transaction metric series.
	nestedTxMetric := promhelp.MetricValue(t, reg, "coderd_db_tx_executions_count", prometheus.Labels{
		"success": "true",
		"retries": "0",
		"tx_id":   "nested_inner",
	})
	require.Nil(t, nestedTxMetric)

	// Verify writes made through both outer and nested wrapped tx handles roll
	// back together when the transaction fails.
	outerOrgID := uuid.New()
	nestedOrgID := uuid.New()
	now := time.Now().UTC()
	sentinelErr := xerrors.New("force rollback")
	err = db.InTx(func(tx database.Store) error {
		_, err := tx.InsertOrganization(genCtx, database.InsertOrganizationParams{
			ID:                    outerOrgID,
			Name:                  "outer-" + outerOrgID.String(),
			CreatedAt:             now,
			UpdatedAt:             now,
			DefaultOrgMemberRoles: []string{},
		})
		if err != nil {
			return err
		}
		if err := tx.InTx(func(nested database.Store) error {
			_, err := nested.InsertOrganization(genCtx, database.InsertOrganizationParams{
				ID:                    nestedOrgID,
				Name:                  "nested-" + nestedOrgID.String(),
				CreatedAt:             now,
				UpdatedAt:             now,
				DefaultOrgMemberRoles: []string{},
			})
			return err
		}, database.DefaultTXOptions().WithID("rollback_nested")); err != nil {
			return err
		}
		return sentinelErr
	}, database.DefaultTXOptions().WithID("rollback_outer"))
	require.ErrorIs(t, err, sentinelErr)

	_, err = db.GetOrganizationByID(ctx, outerOrgID)
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = db.GetOrganizationByID(ctx, nestedOrgID)
	require.ErrorIs(t, err, sql.ErrNoRows)
}
