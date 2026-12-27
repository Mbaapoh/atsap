package ari

import (
	"context"
	"net/http"
	"testing"
)

// pbx-queues task 3.7 gate: the startup sweep lists the engine's
// channels (with the Stasis app each is in) and bridges.

func TestClient_ListChannelSummaries(t *testing.T) {
	var gotPath string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = w.Write([]byte(`[
			{"id":"acdo-1-0","dialplan":{"context":"default","exten":"s","priority":1,"app_name":"","app_data":""}},
			{"id":"1700.1","dialplan":{"context":"from-trunk","exten":"100","priority":2,"app_name":"Stasis","app_data":"voip-app"}},
			{"id":"1700.2","dialplan":{"app_name":"Stasis","app_data":"voip-app,inbound,x"}},
			{"id":"1700.3"}
		]`))
	})

	got, err := c.ListChannelSummaries(context.Background())
	if err != nil {
		t.Fatalf("ListChannelSummaries() error: %v", err)
	}
	if gotPath != "/channels" {
		t.Errorf("path = %q, want /channels", gotPath)
	}
	want := []ChannelSummary{
		{ID: "acdo-1-0"},
		{ID: "1700.1", StasisApp: "voip-app"},
		{ID: "1700.2", StasisApp: "voip-app"},
		{ID: "1700.3"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d channels %+v, want %+v", len(got), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("channel %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestClient_ListBridges(t *testing.T) {
	var gotMethod, gotPath string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		_, _ = w.Write([]byte(`[{"id":"atsa-q-1","bridge_type":"holding"},{"id":"anon"}]`))
	})

	got, err := c.ListBridges(context.Background())
	if err != nil {
		t.Fatalf("ListBridges() error: %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != "/bridges" {
		t.Errorf("request = %s %s, want GET /bridges", gotMethod, gotPath)
	}
	if len(got) != 2 || got[0] != "atsa-q-1" || got[1] != "anon" {
		t.Errorf("ListBridges() = %v", got)
	}
}

func TestClient_ListBridges_Error(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	if _, err := c.ListBridges(context.Background()); err == nil {
		t.Fatal("ListBridges() error = nil, want an error")
	}
}
