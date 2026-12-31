//go:build integration

// Tagged integration like the package's other tests: an untagged test
// here would pull every integration-only package into the unit coverage
// denominator (see voicemail_media_test.go).
package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
