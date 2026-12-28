package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// A rotated database password (prod-readiness task 2.6, design D14.4 and
// the SPIKE-PR4 result): OpenBao's static role changes the role's password
// with ALTER ROLE, and the Agent re-renders the file about a second later
// (or, after a forced rotation, only once it is restarted). Postgres checks
// the password only when a connection opens, so open connections are
// untouched. For every new connection the pool reads the file again; a
// connect refused with SQLSTATE 28P01 marks the password it used as stale,
// and the next connect waits, up to staleWait, for the file to hold
// another one.

const (
	defaultStaleWait = 60 * time.Second
	defaultStalePoll = 250 * time.Millisecond
	// maxPasswordFileBytes bounds a read: a rendered password is a few
	// dozen bytes.
	maxPasswordFileBytes = 4096
)

// sqlstateInvalidPassword is invalid_password: the server refused the
// password (or the role cannot log in with one).
const sqlstateInvalidPassword = "28P01"

// Option configures Open, NewPool and MigrateUp.
type Option func(*options)

type options struct {
	passwordFile string
	logger       *slog.Logger
	staleWait    time.Duration
	stalePoll    time.Duration
}

// WithPasswordFile makes every new connection use the password currently
// in path (one trailing newline dropped), whatever the URL carries.
func WithPasswordFile(path string) Option {
	return func(o *options) { o.passwordFile = path }
}

// WithLogger is where the pool reports waiting for a rotated password.
// It never logs the password.
func WithLogger(l *slog.Logger) Option {
	return func(o *options) { o.logger = l }
}

func buildOptions(opts []Option) options {
	o := options{staleWait: defaultStaleWait, stalePoll: defaultStalePoll}
	for _, opt := range opts {
		opt(&o)
	}
	if o.logger == nil {
		o.logger = slog.New(slog.DiscardHandler)
	}
	return o
}

// passwordSource is one role's password file, shared by every connect of
// one pool.
type passwordSource struct {
	path   string
	logger *slog.Logger
	wait   time.Duration
	poll   time.Duration

	mu    sync.Mutex
	stale string // the password a connect was refused with; "" if none
}

func newPasswordSource(o options) *passwordSource {
	return &passwordSource{path: o.passwordFile, logger: o.logger, wait: o.staleWait, poll: o.stalePoll}
}

// read returns the file's password. Errors name the path, never the
// content.
func (s *passwordSource) read() (string, error) {
	f, err := os.Open(s.path)
	if err != nil {
		return "", fmt.Errorf("database password file: %w", err)
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, maxPasswordFileBytes+1)
	n, err := f.Read(buf)
	if err != nil && n == 0 {
		return "", fmt.Errorf("database password file %s: empty or unreadable", s.path)
	}
	if n > maxPasswordFileBytes {
		return "", fmt.Errorf("database password file %s: larger than %d bytes", s.path, maxPasswordFileBytes)
	}
	pw := strings.TrimSuffix(string(buf[:n]), "\n")
	if pw == "" {
		return "", fmt.Errorf("database password file %s: empty", s.path)
	}
	return pw, nil
}

func (s *passwordSource) markStale(pw string) {
	if pw == "" {
		return
	}
	s.mu.Lock()
	s.stale = pw
	s.mu.Unlock()
}

// current returns the password to connect with: the file's, or, while the
// file still holds the password last refused, the file's once it changes
// (waiting at most s.wait, or until ctx ends). After the wait it returns
// the file's password anyway: the connect then fails with the server's
// own error. In a pool, ctx is pgxpool's connect context, which ends when
// the pool closes, not with the request that wanted the connection: a
// waiting connect holds its pool slot for up to s.wait.
func (s *passwordSource) current(ctx context.Context) (string, error) {
	pw, err := s.read()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	stale := s.stale
	s.mu.Unlock()
	if stale == "" || pw != stale {
		s.clearStale(stale)
		return pw, nil
	}

	s.logger.Warn("database password refused; waiting for the rotated one",
		"password_file", s.path, "max_wait", s.wait.String())
	start := time.Now()
	deadline := time.NewTimer(s.wait)
	defer deadline.Stop()
	tick := time.NewTicker(s.poll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			s.logger.Error("database password file did not change after a refused connect",
				"password_file", s.path, "waited", time.Since(start).Round(time.Millisecond).String())
			return pw, nil
		case <-tick.C:
			next, err := s.read()
			if err != nil {
				continue // mid-rename or briefly absent: keep waiting
			}
			if next != stale {
				s.clearStale(stale)
				s.logger.Info("database password file changed; connecting with it",
					"password_file", s.path, "waited", time.Since(start).Round(time.Millisecond).String())
				return next, nil
			}
		}
	}
}

// clearStale forgets the stale password if it is still the one recorded
// (another connect may have recorded a newer one meanwhile).
func (s *passwordSource) clearStale(was string) {
	if was == "" {
		return
	}
	s.mu.Lock()
	if s.stale == was {
		s.stale = ""
	}
	s.mu.Unlock()
}

// beforeConnect is pgxpool's BeforeConnect hook.
func (s *passwordSource) beforeConnect(ctx context.Context, cc *pgx.ConnConfig) error {
	pw, err := s.current(ctx)
	if err != nil {
		return err
	}
	cc.Password = pw
	return nil
}

// staleTracer marks the password stale when a connect is refused with
// 28P01. It forwards every trace to the tracer it wraps, if any.
type staleTracer struct {
	src  *passwordSource
	next pgx.QueryTracer
}

type connectPasswordKey struct{}

func (t *staleTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if t.next == nil {
		return ctx
	}
	return t.next.TraceQueryStart(ctx, conn, data)
}

func (t *staleTracer) TraceQueryEnd(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryEndData) {
	if t.next != nil {
		t.next.TraceQueryEnd(ctx, conn, data)
	}
}

func (t *staleTracer) TraceConnectStart(ctx context.Context, data pgx.TraceConnectStartData) context.Context {
	if next, ok := t.next.(pgx.ConnectTracer); ok {
		ctx = next.TraceConnectStart(ctx, data)
	}
	if data.ConnConfig != nil {
		ctx = context.WithValue(ctx, connectPasswordKey{}, data.ConnConfig.Password)
	}
	return ctx
}

func (t *staleTracer) TraceConnectEnd(ctx context.Context, data pgx.TraceConnectEndData) {
	if isInvalidPassword(data.Err) {
		pw, _ := ctx.Value(connectPasswordKey{}).(string)
		t.src.markStale(pw)
	}
	if next, ok := t.next.(pgx.ConnectTracer); ok {
		next.TraceConnectEnd(ctx, data)
	}
}

// isInvalidPassword reports a server refusal with SQLSTATE 28P01, also
// through wrappers that do not unwrap (golang-migrate's database.Error).
func isInvalidPassword(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == sqlstateInvalidPassword
	}
	return strings.Contains(err.Error(), "SQLSTATE "+sqlstateInvalidPassword)
}

// withPassword returns databaseURL with its user's password set to pw.
func withPassword(databaseURL, pw string) (string, error) {
	u, err := url.Parse(databaseURL)
	if err != nil || u.User == nil || u.User.Username() == "" {
		return "", errors.New("database URL must be a postgres:// URL with a user when a password file is set")
	}
	u.User = url.UserPassword(u.User.Username(), pw)
	return u.String(), nil
}
