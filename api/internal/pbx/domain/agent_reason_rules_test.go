package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"atsap-api/internal/pbx/domain"
)

// UpsertReasonCode's field rules (LLD-03 §3.1.1 item 7), with the
// console's texts.
func TestValidateReasonCode_FieldRules(t *testing.T) {
	ok := domain.ReasonCodeFields{Code: "COACHING", Label: "Coaching", PhoneDigits: "6", AlertAfterMinutes: 30}
	assert.NoError(t, domain.ValidateReasonCode(ok))
	assert.NoError(t, domain.ValidateReasonCode(domain.ReasonCodeFields{Code: "AB", Label: "x"}), "digits and alert are optional")

	cases := map[string]domain.ReasonCodeFields{
		"Use capital letters, digits and _": {Code: "lunch", Label: "Lunch"},
	}
	for want, f := range cases {
		err := domain.ValidateReasonCode(f)
		assert.EqualError(t, err, want)
	}
	for _, code := range []string{"", "A", "1AB", "A-B", "ABCDEFGHIJKLMNOPQRSTUVWXY"} {
		assert.Error(t, domain.ValidateReasonCode(domain.ReasonCodeFields{Code: code, Label: "x"}), code)
	}
	long := make([]byte, 61)
	for i := range long {
		long[i] = 'a'
	}
	for _, f := range []domain.ReasonCodeFields{
		{Code: "AB", Label: ""},
		{Code: "AB", Label: string(long)},
		{Code: "AB", Label: "x", PhoneDigits: "123"},
		{Code: "AB", Label: "x", PhoneDigits: "a"},
		{Code: "AB", Label: "x", AlertAfterMinutes: 481},
		{Code: "AB", Label: "x", AlertAfterMinutes: -1},
	} {
		assert.Error(t, domain.ValidateReasonCode(f), "%+v", f)
	}
	sixty := string(long[:60])
	assert.NoError(t, domain.ValidateReasonCode(domain.ReasonCodeFields{Code: "AB", Label: sixty}))
}

func TestValidateOfflineGrace_Range(t *testing.T) {
	assert.NoError(t, domain.ValidateOfflineGrace(15))
	assert.NoError(t, domain.ValidateOfflineGrace(600))
	assert.Error(t, domain.ValidateOfflineGrace(14))
	assert.Error(t, domain.ValidateOfflineGrace(601))
}
