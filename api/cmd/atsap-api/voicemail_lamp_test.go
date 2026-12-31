//go:build integration

// Tagged integration like the package's other tests: an untagged test
// here would pull every integration-only package into the unit coverage
// denominator (see voicemail_media_test.go).
package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbxdomain "atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/acl/ari"
)

// TestMailboxLamp_PublishesCountsToTheEngine pins the voicemail-mwi-wiring
// adapter: SetMailboxCounts (the shape the console, phone retrieval and
// retention paths call) becomes one ARI PUT /mailboxes/{name} with new
// as newMessages and saved as oldMessages, and an engine error reaches
// the caller, which logs it and leaves it to the reconciler.
func TestMailboxLamp_PublishesCountsToTheEngine(t *testing.T) {
	var (
		mu  sync.Mutex
		got []*http.Request
	)
	status := http.StatusNoContent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.Clone(context.Background()))
		code := status
		mu.Unlock()
		w.WriteHeader(code)
	}))
	t.Cleanup(srv.Close)
	lamp := newMailboxLamp(ari.New(srv.URL, "u", "p", "atsapbx"))

	require.NoError(t, lamp.SetMailboxCounts(context.Background(), "vm_0123abcd", 2, 5))
	mu.Lock()
	require.Len(t, got, 1)
	r := got[0]
	mu.Unlock()
	assert.Equal(t, http.MethodPut, r.Method)
	assert.Equal(t, "/mailboxes/vm_0123abcd", r.URL.Path)
	assert.Equal(t, "2", r.URL.Query().Get("newMessages"))
	assert.Equal(t, "5", r.URL.Query().Get("oldMessages"))

	mu.Lock()
	status = http.StatusInternalServerError
	mu.Unlock()
	assert.Error(t, lamp.SetMailboxCounts(context.Background(), "vm_0123abcd", 0, 0))
}

// TestMailboxLamp_TimesOutOnAHungEngine pins lampTimeout: a hung engine
// releases the caller (a console RPC or the phone session) after about
// 2 s, not the ARI client's own timeout.
func TestMailboxLamp_TimesOutOnAHungEngine(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	lamp := newMailboxLamp(ari.New(srv.URL, "u", "p", "atsapbx"))

	start := time.Now()
	err := lamp.SetMailboxCounts(context.Background(), "vm_0123abcd", 1, 0)
	require.Error(t, err)
	assert.Less(t, time.Since(start), lampTimeout+time.Second)
}

type recordedLamp struct {
	name       string
	newCount   int
	savedCount int
	err        error
}

func (r *recordedLamp) SetMailboxCounts(_ context.Context, name string, newCount, savedCount int) error {
	r.name, r.newCount, r.savedCount = name, newCount, savedCount
	return r.err
}

// TestDepositLampHook_PublishesTheMailboxCounts pins the deposit path
// (#77 review: the spec wants the lamp within 10 s of a stored message,
// so the completer publishes itself instead of waiting for the 60 s
// reconciler). A failed publish is logged with the tenant, not raised.
func TestDepositLampHook_PublishesTheMailboxCounts(t *testing.T) {
	mb := uuid.New()
	tenant := shareddomain.TenantID(uuid.New())
	lamp := &recordedLamp{}
	var logs bytes.Buffer
	hook := depositLampHook(lamp, slog.New(slog.NewTextHandler(&logs, nil)))

	hook(context.Background(), tenant, mb, 3, 1)
	assert.Equal(t, pbxdomain.MailboxMWIName(mb), lamp.name)
	assert.Equal(t, 3, lamp.newCount)
	assert.Equal(t, 1, lamp.savedCount)
	assert.Empty(t, logs.String())

	lamp.err = errors.New("engine down")
	hook(context.Background(), tenant, mb, 4, 1)
	assert.Contains(t, logs.String(), "deposit lamp publish failed")
	assert.Contains(t, logs.String(), tenant.String())
}
