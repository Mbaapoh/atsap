package ari_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/telephony/acl/ari"
)

func TestPutMailbox_SendsExpectedARIRequest(t *testing.T) {
	var (
		gotMethod string
		gotPath   string
		gotOld    string
		gotNew    string
		gotUser   string
		gotPass   string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotOld = r.URL.Query().Get("oldMessages")
		gotNew = r.URL.Query().Get("newMessages")
		gotUser, gotPass, _ = r.BasicAuth()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	client := ari.New(srv.URL+"/ari", "atsa", "secret", "voip-app")
	require.NoError(t, client.PutMailbox(context.Background(), "vm_0123456789abcdef", 3, 2))

	assert.Equal(t, http.MethodPut, gotMethod)
	assert.Equal(t, "/ari/mailboxes/vm_0123456789abcdef", gotPath)
	assert.Equal(t, "3", gotOld)
	assert.Equal(t, "2", gotNew)
	assert.Equal(t, "atsa", gotUser)
	assert.Equal(t, "secret", gotPass)
}

func TestPutMailbox_ValidatesInputsAndSurfacesErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "engine down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	client := ari.New(srv.URL+"/ari", "u", "p", "app")
	assert.Error(t, client.PutMailbox(context.Background(), "", 0, 1))
	assert.Error(t, client.PutMailbox(context.Background(), "vm_1", -1, 0))
	assert.Error(t, client.PutMailbox(context.Background(), "vm_1", 0, -1))

	err := client.PutMailbox(context.Background(), "vm_1", 0, 1)
	var statusErr *ari.StatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, http.StatusServiceUnavailable, statusErr.Code)
}

func TestDeleteMailbox_IdempotentOnNotFound(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/ari/mailboxes/vm_abc", r.URL.Path)
		if calls == 1 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	client := ari.New(srv.URL+"/ari", "u", "p", "app")
	require.NoError(t, client.DeleteMailbox(context.Background(), "vm_abc"))
	require.NoError(t, client.DeleteMailbox(context.Background(), "vm_abc"))
	assert.Equal(t, 2, calls)
	assert.Error(t, client.DeleteMailbox(context.Background(), ""))
}
