package postgres

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testOldPassword = "old-rendered-value-0123456789abcdef"
	testNewPassword = "new-rendered-value-fedcba9876543210"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	tmp := path + ".tmp"
	require.NoError(t, os.WriteFile(tmp, []byte(content), 0o600))
	require.NoError(t, os.Rename(tmp, path)) // as the Agent does
}

func testSource(t *testing.T, content string, wait time.Duration) (*passwordSource, string, *bytes.Buffer) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "database_password")
	writeFile(t, path, content)
	var logs bytes.Buffer
	o := buildOptions([]Option{WithPasswordFile(path), WithLogger(slog.New(slog.NewTextHandler(&logs, nil)))})
	o.staleWait, o.stalePoll = wait, 5*time.Millisecond
	return newPasswordSource(o), path, &logs
}

func TestBeforeConnect_ReadsTheCurrentFileForEachConnect(t *testing.T) {
	src, path, _ := testSource(t, testOldPassword+"\n", time.Second)
	cc := &pgx.ConnConfig{}
	require.NoError(t, src.beforeConnect(context.Background(), cc))
	assert.Equal(t, testOldPassword, cc.Password, "one trailing newline dropped")

	writeFile(t, path, testNewPassword)
	require.NoError(t, src.beforeConnect(context.Background(), cc))
	assert.Equal(t, testNewPassword, cc.Password, "a rewritten file is used by the next connect")
}

func TestBeforeConnect_AfterA28P01WaitsForTheFileToChange(t *testing.T) {
	src, path, logs := testSource(t, testOldPassword, 5*time.Second)
	src.markStale(testOldPassword)

	go func() {
		time.Sleep(50 * time.Millisecond)
		writeFile(t, path, testNewPassword)
	}()
	start := time.Now()
	cc := &pgx.ConnConfig{}
	require.NoError(t, src.beforeConnect(context.Background(), cc))
	assert.Equal(t, testNewPassword, cc.Password)
	assert.GreaterOrEqual(t, time.Since(start), 40*time.Millisecond, "it waited for the rewrite")
	assert.Empty(t, src.stale, "the stale mark is cleared")

	// The next connect does not wait.
	start = time.Now()
	require.NoError(t, src.beforeConnect(context.Background(), cc))
	assert.Less(t, time.Since(start), 40*time.Millisecond)

	assert.NotContains(t, logs.String(), testOldPassword)
	assert.NotContains(t, logs.String(), testNewPassword)
	assert.Contains(t, logs.String(), "waiting for the rotated one")
}

func TestBeforeConnect_GivesUpAfterTheWaitWithTheFilesPassword(t *testing.T) {
	src, _, logs := testSource(t, testOldPassword, 60*time.Millisecond)
	src.markStale(testOldPassword)
	cc := &pgx.ConnConfig{}
	require.NoError(t, src.beforeConnect(context.Background(), cc))
	assert.Equal(t, testOldPassword, cc.Password, "the server then reports its own error")
	assert.Contains(t, logs.String(), "did not change")
	assert.NotContains(t, logs.String(), testOldPassword)
}

func TestBeforeConnect_WaitEndsWithTheContext(t *testing.T) {
	src, _, _ := testSource(t, testOldPassword, time.Minute)
	src.markStale(testOldPassword)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err := src.beforeConnect(ctx, &pgx.ConnConfig{})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestBeforeConnect_ErrorsNeverCarryThePassword(t *testing.T) {
	for name, content := range map[string]string{
		"empty":    "",
		"too long": strings.Repeat(testOldPassword, 200),
	} {
		t.Run(name, func(t *testing.T) {
			src, path, _ := testSource(t, content, time.Second)
			err := src.beforeConnect(context.Background(), &pgx.ConnConfig{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), path)
			assert.NotContains(t, err.Error(), testOldPassword)
		})
	}
	src, path, _ := testSource(t, testOldPassword, time.Second)
	require.NoError(t, os.Remove(path))
	err := src.beforeConnect(context.Background(), &pgx.ConnConfig{})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), testOldPassword)
}

func TestStaleTracer_MarksOnlyTheRefusedPassword(t *testing.T) {
	src, _, _ := testSource(t, testOldPassword, time.Second)
	tr := &staleTracer{src: src}
	ctx := tr.TraceConnectStart(context.Background(), pgx.TraceConnectStartData{ConnConfig: &pgx.ConnConfig{Config: pgconn.Config{Password: testOldPassword}}})

	tr.TraceConnectEnd(ctx, pgx.TraceConnectEndData{Err: errors.New("dial tcp: connection refused")})
	assert.Empty(t, src.stale, "a network error is not a refused password")

	tr.TraceConnectEnd(ctx, pgx.TraceConnectEndData{Err: fmt.Errorf("connect: %w", &pgconn.PgError{Code: "28P01"})})
	assert.Equal(t, testOldPassword, src.stale)
}

type recordingTracer struct{ starts, ends, queries int }

func (r *recordingTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	r.queries++
	return ctx
}
func (r *recordingTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (r *recordingTracer) TraceConnectStart(ctx context.Context, _ pgx.TraceConnectStartData) context.Context {
	r.starts++
	return ctx
}
func (r *recordingTracer) TraceConnectEnd(context.Context, pgx.TraceConnectEndData) { r.ends++ }

func TestStaleTracer_ForwardsToTheWrappedTracer(t *testing.T) {
	src, _, _ := testSource(t, testOldPassword, time.Second)
	rec := &recordingTracer{}
	tr := &staleTracer{src: src, next: rec}
	ctx := tr.TraceConnectStart(context.Background(), pgx.TraceConnectStartData{ConnConfig: &pgx.ConnConfig{}})
	tr.TraceConnectEnd(ctx, pgx.TraceConnectEndData{})
	_ = tr.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{})
	tr.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{})
	assert.Equal(t, recordingTracer{starts: 1, ends: 1, queries: 1}, *rec)
}

func TestIsInvalidPassword(t *testing.T) {
	assert.True(t, isInvalidPassword(&pgconn.PgError{Code: "28P01"}))
	assert.True(t, isInvalidPassword(fmt.Errorf("x: %w", &pgconn.PgError{Code: "28P01"})))
	// golang-migrate's database.Error does not unwrap; its text keeps the code.
	assert.True(t, isInvalidPassword(errors.New(`failed to connect: FATAL: password authentication failed for user "atsapbx_app" (SQLSTATE 28P01)`)))
	assert.False(t, isInvalidPassword(&pgconn.PgError{Code: "28000"}))
	assert.False(t, isInvalidPassword(nil))
}

func TestNewPool_InvalidURLErrorHidesTheURL(t *testing.T) {
	_, err := NewPool(context.Background(), "postgres://u:"+testOldPassword+"@host:notaport/db")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), testOldPassword)
}

func TestWithPassword(t *testing.T) {
	u, err := withPassword("postgres://atsapbx_app@postgres:5432/atsapbx?sslmode=disable", "p/w@x")
	require.NoError(t, err)
	assert.Equal(t, "postgres://atsapbx_app:p%2Fw%40x@postgres:5432/atsapbx?sslmode=disable", u)
	_, err = withPassword("postgres://postgres:5432/atsapbx", "x")
	require.Error(t, err)
}
