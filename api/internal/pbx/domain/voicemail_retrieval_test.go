package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"atsap-api/internal/pbx/domain"
)

func TestMatchVoicemailCode(t *testing.T) {
	assert.Equal(t, domain.VoicemailCodeMatch{Matched: true, Own: true}, domain.MatchVoicemailCode("*97"))
	assert.Equal(t, domain.VoicemailCodeMatch{Matched: true, Own: false, Mailbox: ""}, domain.MatchVoicemailCode("*98"))
	assert.Equal(t, domain.VoicemailCodeMatch{Matched: true, Own: false, Mailbox: "1001"}, domain.MatchVoicemailCode("*981001"))
	assert.False(t, domain.MatchVoicemailCode("*98abc").Matched)
	assert.False(t, domain.MatchVoicemailCode("112").Matched)
	assert.False(t, domain.MatchVoicemailCode("1001").Matched)
}

func TestRetrievalStep_MenusAndKeyMap(t *testing.T) {
	assert.Contains(t, domain.MainMenuPrompts(true), "vm-tempgreetactive")
	assert.NotContains(t, domain.MainMenuPrompts(false), "vm-tempgreetactive")

	// Main menu: 1 play new, 2 change folder, 0 options, * help, # exit, 3/8 invalid.
	st, cmds := domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalMain}, "1")
	assert.Equal(t, domain.RetrievalPlaying, st.Level)
	assert.Equal(t, domain.ActionPlayMessage, cmds[0].Action)

	st, cmds = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalMain}, "2")
	assert.Equal(t, domain.RetrievalChangeFolder, st.Level)
	assert.Equal(t, domain.ActionPlayPrompts, cmds[0].Action)

	st, cmds = domain.RetrievalStep(st, "1")
	assert.Equal(t, domain.FolderSaved, st.Folder)
	assert.Equal(t, domain.ActionPlayMessage, cmds[0].Action)

	st, _ = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalChangeFolder}, "0")
	assert.Equal(t, domain.FolderNew, st.Folder)
	st, _ = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalChangeFolder}, "*")
	assert.Equal(t, domain.RetrievalMain, st.Level)
	st, cmds = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalChangeFolder}, "9")
	assert.Equal(t, domain.RetrievalMain, st.Level)
	assert.Equal(t, []string{"vm-invalid"}, cmds[0].Prompts)

	for _, bad := range []string{"3", "8", "9"} {
		_, cmds = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalMain}, bad)
		assert.Equal(t, []string{"vm-invalid"}, cmds[0].Prompts)
	}
	_, cmds = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalMain}, "*")
	assert.Equal(t, domain.ActionPlayPrompts, cmds[0].Action)
	st, cmds = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalMain}, "#")
	assert.Equal(t, domain.RetrievalDone, st.Level)
	assert.Equal(t, domain.ActionHangup, cmds[0].Action)

	// Playing: * rewind 3 s, # skip 3 s, 7 deletes and advances.
	st, cmds = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalPlaying}, "*")
	assert.Equal(t, -3, cmds[0].Delta)
	st, cmds = domain.RetrievalStep(st, "#")
	assert.Equal(t, 3, cmds[0].Delta)
	st, cmds = domain.RetrievalStep(st, "7")
	assert.Equal(t, domain.RetrievalMessage, st.Level)
	assert.Equal(t, domain.ActionDeleteMessage, cmds[0].Action)
	assert.Equal(t, domain.ActionPlayMessage, cmds[1].Action)

	// Message keys: 4 prev, 5 repeat, 6 next, 9 save, * help, # exit, 8 invalid.
	for d, want := range map[string]domain.RetrievalAction{
		"4": domain.ActionPlayMessage,
		"5": domain.ActionPlayMessage,
		"6": domain.ActionPlayMessage,
		"9": domain.ActionSaveMessage,
		"*": domain.ActionPlayPrompts,
		"#": domain.ActionHangup,
	} {
		_, cmds = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalMessage}, d)
		assert.Equal(t, want, cmds[0].Action)
	}
	_, cmds = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalMessage}, "8")
	assert.Equal(t, []string{"vm-invalid"}, cmds[0].Prompts)

	// Options: 1/2/3 record greetings, 4 temp greeting (absent vs present), 5 PIN, * back, 9 invalid.
	for d, kind := range map[string]string{"1": "unavailable", "2": "busy", "3": "name", "4": "temporary"} {
		st, cmds = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalOptions}, d)
		assert.Equal(t, kind, st.GreetingKind)
		assert.Equal(t, domain.ActionRecordGreeting, cmds[0].Action)
	}
	st, _ = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalOptions, HasTempGreet: true}, "4")
	assert.Equal(t, domain.RetrievalTempGreeting, st.Level)
	_, cmds = domain.RetrievalStep(st, "1")
	assert.Equal(t, domain.ActionRecordGreeting, cmds[0].Action)
	st2, cmds := domain.RetrievalStep(st, "2")
	assert.False(t, st2.HasTempGreet)
	assert.Equal(t, domain.ActionRemoveTempGreet, cmds[0].Action)
	st3, _ := domain.RetrievalStep(st, "*")
	assert.Equal(t, domain.RetrievalOptions, st3.Level)
	_, cmds = domain.RetrievalStep(st, "9")
	assert.Equal(t, []string{"vm-invalid"}, cmds[0].Prompts)

	_, cmds = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalOptions}, "5")
	assert.Equal(t, domain.ActionChangePin, cmds[0].Action)
	st, _ = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalOptions}, "*")
	assert.Equal(t, domain.RetrievalMain, st.Level)
	_, cmds = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalOptions}, "9")
	assert.Equal(t, []string{"vm-invalid"}, cmds[0].Prompts)
	_, cmds = domain.RetrievalStep(domain.RetrievalState{Level: domain.RetrievalDone}, "1")
	assert.Empty(t, cmds)
}
