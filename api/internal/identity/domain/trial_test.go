package domain_test

import (
	"errors"
	"testing"
	"time"

	"atsap-api/internal/identity/domain"
)

func TestTrialTerms_Defaults(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	tr, err := domain.DefaultTrialTerms().NewTrial(now)
	if err != nil {
		t.Fatal(err)
	}
	if tr.State != domain.TrialActive || !tr.StartedAt.Equal(now) {
		t.Fatalf("state %s start %v", tr.State, tr.StartedAt)
	}
	if want := now.AddDate(0, 0, 14); !tr.EndsAt.Equal(want) {
		t.Fatalf("ends %v; want %v", tr.EndsAt, want)
	}
	if tr.MaxExtensions == nil || *tr.MaxExtensions != 5 || tr.MaxConcurrentCalls == nil || *tr.MaxConcurrentCalls != 2 {
		t.Fatalf("limits %v %v; want 5 and 2", tr.MaxExtensions, tr.MaxConcurrentCalls)
	}
	if tr.OutboundApproved {
		t.Fatal("a new trial must not have outbound calling approved")
	}
}

func TestTrialTerms_Validate(t *testing.T) {
	ok := domain.TrialTerms{Days: 90, MaxExtensions: 50, MaxConcurrentCalls: 20}
	if err := ok.Validate(); err != nil {
		t.Fatalf("upper bounds refused: %v", err)
	}
	for _, bad := range []domain.TrialTerms{
		{Days: 0, MaxExtensions: 5, MaxConcurrentCalls: 2},
		{Days: 91, MaxExtensions: 5, MaxConcurrentCalls: 2},
		{Days: 14, MaxExtensions: 0, MaxConcurrentCalls: 2},
		{Days: 14, MaxExtensions: 51, MaxConcurrentCalls: 2},
		{Days: 14, MaxExtensions: 5, MaxConcurrentCalls: 0},
		{Days: 14, MaxExtensions: 5, MaxConcurrentCalls: 21},
	} {
		if _, err := bad.NewTrial(time.Now()); !errors.Is(err, domain.ErrTrialTermsOutOfRange) {
			t.Fatalf("%+v: %v; want out of range", bad, err)
		}
	}
}

func TestTrialState_Valid(t *testing.T) {
	for _, s := range []domain.TrialState{domain.TrialActive, domain.TrialExpired, domain.TrialPurgeDue, domain.TrialConverted} {
		if !s.Valid() {
			t.Fatalf("%s not valid", s)
		}
	}
	if domain.TrialState("PAUSED").Valid() {
		t.Fatal("unknown state valid")
	}
}
