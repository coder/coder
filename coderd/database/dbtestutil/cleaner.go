package dbtestutil

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/sloghuman"
	"github.com/coder/retry"
)

const (
	cleanerRespOK        = "OK"
	envCleanerParentUUID = "DB_CLEANER_PARENT_UUID"
	envCleanerDSN        = "DB_CLEANER_DSN"
	envCleanerMagic      = "DB_CLEANER_MAGIC"
	envCleanerMagicValue = "XEHdJqWehWek8AaWwopy" // 20 random characters to make this collision resistant
	envCleanerParallel   = "DB_CLEANER_PARALLEL"
	// envPoolMax overrides how many databases the cleaner keeps cloned ahead
	// of demand. 0 disables the pool.
	envPoolMax = "CODER_TEST_DB_POOL_MAX"

	// The broker sends the cleaner one request per line on stdin: the request
	// name, a space, and a database name.
	//
	// cleanerReqDrop asks the cleaner to drop a test database the test no
	// longer uses. The cleaner writes one byte to stdout when it is done, so
	// the broker can bound how many drops are outstanding.
	cleanerReqDrop = "drop"
	// cleanerReqTake reports that a test claimed a copy of the named template
	// from the pool.
	cleanerReqTake = "take"
	// cleanerReqMiss reports that a test found no copy of the named template
	// in the pool and created one itself.
	cleanerReqMiss = "miss"
)

func init() {
	// We are hijacking the init() function here to do something very non-standard.
	//
	// We want to be able to run the cleaner as a subprocess of the test process so that it can outlive the test binary
	// and still clean up, even if the test process times out or is killed. So, what we do is in startCleaner() below,
	// which is called in the parent process, we exec our own binary and set a collision-resistant environment variable.
	// Then here in the init(), which will run before main() and therefore before executing tests, we check for the
	// environment variable, and if present we know this is the child process and we exec the cleaner. Instead of
	// returning normally from init() we call os.Exit(). This prevents tests from being re-run in the child process (and
	// recursion).
	//
	// If the magic value is not present, we know we are the parent process and init() returns normally.
	magicValue := os.Getenv(envCleanerMagic)
	if magicValue == envCleanerMagicValue {
		RunCleaner()
		os.Exit(0)
	}
}

// startCleaner starts the cleaner in a subprocess. holdThis is an opaque reference that needs to be kept from being
// garbage collected until we are done with all test databases (e.g. the end of the process).
func startCleaner(ctx context.Context, _ TBSubset, parentUUID uuid.UUID, dsn string, parallel int) (holdThis io.WriteCloser, acks io.Reader, err error) {
	bin, err := os.Executable()
	if err != nil {
		return nil, nil, xerrors.Errorf("could not get executable path: %w", err)
	}
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("%s=%s", envCleanerParentUUID, parentUUID.String()),
		fmt.Sprintf("%s=%s", envCleanerDSN, dsn),
		fmt.Sprintf("%s=%s", envCleanerMagic, envCleanerMagicValue),
		fmt.Sprintf("%s=%d", envCleanerParallel, parallel),
	)

	// The broker sends requests over the stdin pipe and reads drop
	// acknowledgements from the stdout pipe. When this process exits, the pipe is closed by the OS and this
	// triggers the cleaner to drop every database that is left. We need to hang on to a reference to it so that it
	// doesn't get garbage collected and trigger cleanup early.
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, xerrors.Errorf("failed to open stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, xerrors.Errorf("failed to open stdout pipe: %w", err)
	}
	// uncomment this to see log output from the cleaner
	// cmd.Stderr = os.Stderr
	err = cmd.Start()
	if err != nil {
		return nil, nil, xerrors.Errorf("failed to start broker: %w", err)
	}
	outCh := make(chan []byte, 1)
	errCh := make(chan error, 1)
	go func() {
		buf := make([]byte, 1024)
		n, readErr := stdout.Read(buf)
		if readErr != nil {
			errCh <- readErr
			return
		}
		outCh <- buf[:n]
	}()
	select {
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		return nil, nil, ctx.Err()
	case err := <-errCh:
		return nil, nil, xerrors.Errorf("failed to read db test cleaner output: %w", err)
	case out := <-outCh:
		if string(out) != cleanerRespOK {
			return nil, nil, xerrors.Errorf("db test cleaner error: %s", string(out))
		}
		return stdin, stdout, nil
	}
}

type cleaner struct {
	parentUUID uuid.UUID
	logger     slog.Logger
	db         *sql.DB
	// acks receives a byte for every drop request handled.
	acks io.Writer
	// copyClause is the STRATEGY clause for cloning templates.
	copyClause string
	poolMax    int

	dropWG  sync.WaitGroup
	dropSem chan struct{}
	fillWG  sync.WaitGroup
	fillSem chan struct{}

	mu       sync.Mutex
	stopping bool
	pools    map[string]*templatePool
}

// templatePool tracks the copies of one template that the cleaner keeps
// cloned ahead of demand, so that tests can claim one instead of waiting for
// CREATE DATABASE.
type templatePool struct {
	// target is how many copies to keep. Every test that finds the pool empty
	// after the first raises it by one, up to poolMax. A package that creates
	// few databases wastes few copies at exit, and one that runs many tests
	// in parallel grows the pool to match.
	target int
	misses int
	// available counts the copies that are ready or being cloned.
	available int
}

// cleanerIdentifier matches the database names the broker creates, which the
// cleaner interpolates into SQL.
var cleanerIdentifier = regexp.MustCompile(`^[a-z0-9_]+$`)

func (c *cleaner) init(ctx context.Context) error {
	var err error
	dsn := os.Getenv(envCleanerDSN)
	if dsn == "" {
		return xerrors.Errorf("DSN not set via env %s: %w", envCleanerDSN, err)
	}
	parentUUIDStr := os.Getenv(envCleanerParentUUID)
	c.parentUUID, err = uuid.Parse(parentUUIDStr)
	if err != nil {
		return xerrors.Errorf("failed to parse parent UUID '%s': %w", parentUUIDStr, err)
	}
	c.logger = slog.Make(sloghuman.Sink(os.Stderr)).
		Named("dbtestcleaner").
		Leveled(slog.LevelDebug).
		With(slog.F("parent_uuid", parentUUIDStr))

	parallel, err := strconv.Atoi(os.Getenv(envCleanerParallel))
	if err != nil || parallel < 1 {
		return xerrors.Errorf("invalid parallelism %q in env %s", os.Getenv(envCleanerParallel), envCleanerParallel)
	}
	c.poolMax = poolMax(parallel)
	// Drop up to as many databases at once as the tests could when they
	// dropped their own, so that drops keep up and few databases are left
	// when the parent exits. Clone fewer at once: the pool only has to keep
	// ahead of the tests, and each clone competes with the tests' queries.
	c.dropSem = make(chan struct{}, parallel)
	c.fillSem = make(chan struct{}, max(parallel/4, 1))
	c.pools = make(map[string]*templatePool)

	c.db, err = sql.Open("postgres", dsn)
	if err != nil {
		return xerrors.Errorf("couldn't open DB: %w", err)
	}
	pinged := false
	for r := retry.New(10*time.Millisecond, 500*time.Millisecond); r.Wait(ctx); {
		err = c.db.PingContext(ctx)
		if err == nil {
			pinged = true
			break
		}
		c.logger.Error(ctx, "failed to ping DB", slog.Error(err))
	}
	if !pinged {
		return ctx.Err()
	}
	var versionNum int
	if err := c.db.QueryRowContext(ctx, "SELECT current_setting('server_version_num')::int").Scan(&versionNum); err != nil {
		// Without the version, clone with the server default strategy.
		c.logger.Error(ctx, "failed to read the server version", slog.Error(err))
	} else {
		c.copyClause = copyStrategyClauseForVersion(versionNum)
	}
	return nil
}

// serve handles the broker's requests until stdin closes, which happens when
// the parent process exits. It then waits for the clones and drops in flight
// so that the final sweep sees every database.
func (c *cleaner) serve(stdin io.Reader) {
	ctx := context.Background()
	scanner := bufio.NewScanner(stdin)
	for scanner.Scan() {
		req, name, ok := strings.Cut(scanner.Text(), " ")
		if !ok || !cleanerIdentifier.MatchString(name) {
			c.logger.Error(ctx, "invalid cleaner request", slog.F("request", scanner.Text()))
			continue
		}
		switch req {
		case cleanerReqDrop:
			c.dropWG.Add(1)
			go func() {
				defer c.dropWG.Done()
				c.dropSem <- struct{}{}
				defer func() { <-c.dropSem }()
				c.drop(ctx, name)
			}()
		case cleanerReqTake:
			c.poolTaken(name)
		case cleanerReqMiss:
			c.poolMissed(name)
		default:
			c.logger.Error(ctx, "unknown cleaner request", slog.F("request", scanner.Text()))
		}
	}
	c.logger.Debug(ctx, "stdin closed")

	c.mu.Lock()
	c.stopping = true
	c.mu.Unlock()
	c.fillWG.Wait()
	c.dropWG.Wait()
}

// drop drops a test database after the test closed its connections. A
// failure leaves the database for the sweep at exit.
func (c *cleaner) drop(ctx context.Context, name string) {
	// Close can return before PostgreSQL finishes disconnecting. If DROP
	// sees a backend still exiting, CountOtherDBBackends waits 100ms
	// before checking again. Give it a few round trips to exit, but
	// always let DROP report any remaining connections.
	for range 5 {
		var backends int
		err := c.db.QueryRowContext(ctx, "SELECT pg_stat_get_db_numbackends(oid) FROM pg_database WHERE datname = $1", name).Scan(&backends)
		if err != nil || backends == 0 {
			break
		}
	}
	// Acknowledge failures too: the broker only counts outstanding requests.
	// The write fails once the parent has exited, which is harmless.
	defer func() {
		if _, err := c.acks.Write([]byte{'.'}); err != nil {
			c.logger.Debug(ctx, "failed to acknowledge drop", slog.Error(err), slog.F("name", name))
		}
	}()
	if _, err := c.db.ExecContext(ctx, "DROP DATABASE "+name); err != nil {
		c.logger.Error(ctx, "error dropping database", slog.Error(err), slog.F("name", name))
		return
	}
	if _, err := c.db.ExecContext(ctx, "UPDATE test_databases SET dropped_at = CURRENT_TIMESTAMP WHERE name = $1", name); err != nil {
		c.logger.Error(ctx, "error marking database dropped", slog.Error(err), slog.F("name", name))
	}
}

// poolTaken records that a test claimed a copy of templateName from the
// pool and starts cloning a replacement.
func (c *cleaner) poolTaken(templateName string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pool(templateName)
	p.available = max(p.available-1, 0)
	c.topUp(templateName, p)
}

// poolMissed records that a test found no copy of templateName in the pool,
// grows the pool, and starts cloning until it reaches its target.
func (c *cleaner) poolMissed(templateName string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pool(templateName)
	p.misses++
	p.target = min(c.poolMax, p.misses-1)
	c.topUp(templateName, p)
}

// pool returns the pool state for templateName. c.mu must be held.
func (c *cleaner) pool(templateName string) *templatePool {
	p, ok := c.pools[templateName]
	if !ok {
		p = &templatePool{}
		c.pools[templateName] = p
	}
	return p
}

// topUp starts cloning templateName until the pool reaches its target. c.mu
// must be held.
func (c *cleaner) topUp(templateName string, p *templatePool) {
	if c.stopping || c.poolMax <= 0 {
		return
	}
	for ; p.available < p.target; p.available++ {
		c.fillWG.Add(1)
		go c.fill(templateName, p)
	}
}

// fill clones templateName into a new database that a test can claim. The
// test_databases row is inserted first so that the sweep drops the database
// even if cloning is interrupted.
func (c *cleaner) fill(templateName string, p *templatePool) {
	defer c.fillWG.Done()
	c.fillSem <- struct{}{}
	defer func() { <-c.fillSem }()

	ready := false
	defer func() {
		if !ready {
			c.mu.Lock()
			p.available--
			c.mu.Unlock()
		}
	}()
	c.mu.Lock()
	stopping := c.stopping
	c.mu.Unlock()
	if stopping {
		return
	}

	ctx := context.Background()
	name, err := newTestDatabaseName()
	if err != nil {
		c.logger.Error(ctx, "failed to name database", slog.Error(err))
		return
	}
	if _, err := c.db.ExecContext(ctx, "INSERT INTO test_databases (name, process_uuid) VALUES ($1, $2)", name, c.parentUUID); err != nil {
		c.logger.Error(ctx, "error inserting test_database row", slog.Error(err), slog.F("name", name))
		return
	}
	if _, err := c.db.ExecContext(ctx, "CREATE DATABASE "+name+" WITH TEMPLATE "+templateName+c.copyClause); err != nil {
		c.logger.Error(ctx, "error cloning template", slog.Error(err), slog.F("name", name), slog.F("template", templateName))
		return
	}
	if _, err := c.db.ExecContext(ctx, "UPDATE test_databases SET pool_template = $2 WHERE name = $1", name, templateName); err != nil {
		c.logger.Error(ctx, "error marking database ready", slog.Error(err), slog.F("name", name))
		return
	}
	ready = true
}

// waitAndClean serves requests until stdin closes then attempts to clean up any test databases with our parent's
// UUID, including unclaimed pool copies and drops that failed. This is best-effort.
//
// We log to stderr for debugging, but we don't expect this output to normally be available since the parent has
// exited. Uncomment the line `cmd.Stderr = os.Stderr` in startCleaner() to see this output.
func (c *cleaner) waitAndClean() {
	c.serve(os.Stdin)
	rows, err := c.db.Query(
		"SELECT name FROM test_databases WHERE process_uuid = $1 AND dropped_at IS NULL",
		c.parentUUID,
	)
	if err != nil {
		c.logger.Error(context.Background(), "error querying test databases", slog.Error(err))
		return
	}
	defer func() {
		_ = rows.Close()
	}()
	names := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			continue
		}
		names = append(names, name)
	}
	if closeErr := rows.Close(); closeErr != nil {
		c.logger.Error(context.Background(), "error closing rows", slog.Error(closeErr))
	}
	c.logger.Debug(context.Background(), "queried names", slog.F("names", names))
	for _, name := range names {
		_, err := c.db.Exec(fmt.Sprintf("DROP DATABASE IF EXISTS %s", name))
		if err != nil {
			c.logger.Error(context.Background(), "error dropping database", slog.Error(err), slog.F("name", name))
			continue
		}
		_, err = c.db.Exec("UPDATE test_databases SET dropped_at = CURRENT_TIMESTAMP WHERE name = $1", name)
		if err != nil {
			c.logger.Error(context.Background(), "error dropping database", slog.Error(err), slog.F("name", name))
			continue
		}
	}
	c.logger.Debug(context.Background(), "finished cleaning")
}

// RunCleaner runs the test database cleaning process. It takes no arguments but uses stdio and environment variables
// for its operation.
//
// The cleaner is designed to run in a separate process from the main test suite, connected over stdio. If the main test
// process ends (panics, times out, or is killed) without explicitly discarding the databases it clones, the cleaner
// removes them so they don't leak beyond the test session. c.f. https://github.com/coder/internal/issues/927
func RunCleaner() {
	c := cleaner{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// canceling a test via the IDE sends us an interrupt signal. We only want to process that signal during init. After
	// we want to ignore the signal and do our cleaning.
	signalCtx, signalCancel := signal.NotifyContext(ctx, os.Interrupt)
	defer signalCancel()
	err := c.init(signalCtx)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stdout, "failed to init: %s", err.Error())
		_ = os.Stdout.Close()
		return
	}
	// Stdout stays open for drop acknowledgements. Writing to it after the
	// parent exits must not kill the cleaner with SIGPIPE before it cleans up.
	signal.Ignore(syscall.SIGPIPE)
	c.acks = os.Stdout
	_, _ = fmt.Fprint(os.Stdout, cleanerRespOK)
	c.waitAndClean()
}
