package domain

import "strings"

// Voicemail feature codes (pbx-voicemail design D1).
const (
	VoicemailOwnCode   = "*97"
	VoicemailOtherCode = "*98"
)

// VoicemailCodeMatch describes a matched *97 or *98 dialled code.
type VoicemailCodeMatch struct {
	Matched bool
	Own     bool
	Mailbox string // optional mailbox digits after *98
}

// MatchVoicemailCode matches *97 (own mailbox) and *98[<mailbox>] (any
// mailbox). Callers run this after the emergency matcher and before
// extension matching (design D1).
func MatchVoicemailCode(dialled string) VoicemailCodeMatch {
	s := strings.TrimSpace(dialled)
	if s == VoicemailOwnCode {
		return VoicemailCodeMatch{Matched: true, Own: true}
	}
	if strings.HasPrefix(s, VoicemailOtherCode) {
		rest := strings.TrimPrefix(s, VoicemailOtherCode)
		if rest == "" || isAllASCIIDigits(rest) {
			return VoicemailCodeMatch{Matched: true, Own: false, Mailbox: rest}
		}
	}
	return VoicemailCodeMatch{}
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// RetrievalLevel identifies the active menu level in *97/*98 retrieval
// (Asterisk VoiceMailMain default keys, design D6).
type RetrievalLevel string

// Retrieval menu levels.
const (
	RetrievalMain         RetrievalLevel = "main"
	RetrievalChangeFolder RetrievalLevel = "change_folder"
	RetrievalPlaying      RetrievalLevel = "playing"
	RetrievalMessage      RetrievalLevel = "message"
	RetrievalOptions      RetrievalLevel = "options"
	RetrievalTempGreeting RetrievalLevel = "temp_greeting"
	RetrievalDone         RetrievalLevel = "done"
)

// RetrievalAction is a high-level instruction emitted by RetrievalStep.
type RetrievalAction string

// Retrieval actions interpreted by the thin session runner.
const (
	ActionPlayPrompts     RetrievalAction = "play_prompts"
	ActionPlayMessage     RetrievalAction = "play_message"
	ActionSeekMessage     RetrievalAction = "seek_message"
	ActionDeleteMessage   RetrievalAction = "delete_message"
	ActionSaveMessage     RetrievalAction = "save_message"
	ActionRecordGreeting  RetrievalAction = "record_greeting"
	ActionRemoveTempGreet RetrievalAction = "remove_temp_greeting"
	ActionChangePin       RetrievalAction = "change_pin"
	ActionHangup          RetrievalAction = "hangup"
)

// RetrievalState is the pure state of a voicemail retrieval session.
type RetrievalState struct {
	Level         RetrievalLevel
	Folder        MessageFolder
	HasTempGreet  bool
	GreetingKind  string
	SeekDeltaSecs int
}

// RetrievalCommand is one instruction returned by RetrievalStep.
type RetrievalCommand struct {
	Action  RetrievalAction
	Prompts []string
	Value   string
	Delta   int
}

// MainMenuPrompts returns the prompts for entering the main menu,
// reminding the owner when a temporary greeting is active (tempgreetwarn).
func MainMenuPrompts(hasTempGreet bool) []string {
	if hasTempGreet {
		return []string{"vm-tempgreetactive", "vm-onefor", "vm-INBOX", "vm-opts"}
	}
	return []string{"vm-onefor", "vm-INBOX", "vm-opts"}
}

// RetrievalStep applies one DTMF digit to state using Asterisk
// VoiceMailMain's default key map (design D6).
func RetrievalStep(state RetrievalState, digit string) (RetrievalState, []RetrievalCommand) {
	switch state.Level {
	case RetrievalMain:
		return stepRetrievalMain(state, digit)
	case RetrievalChangeFolder:
		return stepRetrievalChangeFolder(state, digit)
	case RetrievalPlaying:
		return stepRetrievalPlaying(state, digit)
	case RetrievalMessage:
		return stepRetrievalMessage(state, digit)
	case RetrievalOptions:
		return stepRetrievalOptions(state, digit)
	case RetrievalTempGreeting:
		return stepRetrievalTempGreeting(state, digit)
	default:
		return state, nil
	}
}

func stepRetrievalMain(state RetrievalState, digit string) (RetrievalState, []RetrievalCommand) {
	switch digit {
	case "1":
		state.Level = RetrievalPlaying
		state.Folder = FolderNew
		return state, []RetrievalCommand{{Action: ActionPlayMessage, Value: string(FolderNew)}}
	case "2":
		state.Level = RetrievalChangeFolder
		return state, []RetrievalCommand{{Action: ActionPlayPrompts, Prompts: []string{"vm-changeto", "vm-press", "digits/0", "vm-INBOX", "digits/1", "vm-Old"}}}
	case "0":
		state.Level = RetrievalOptions
		return state, []RetrievalCommand{{Action: ActionPlayPrompts, Prompts: []string{"vm-options"}}}
	case "*":
		return state, []RetrievalCommand{{Action: ActionPlayPrompts, Prompts: MainMenuPrompts(state.HasTempGreet)}}
	case "#":
		state.Level = RetrievalDone
		return state, []RetrievalCommand{{Action: ActionHangup, Value: "normal"}}
	default:
		return state, []RetrievalCommand{{Action: ActionPlayPrompts, Prompts: []string{"vm-invalid"}}}
	}
}

func stepRetrievalChangeFolder(state RetrievalState, digit string) (RetrievalState, []RetrievalCommand) {
	switch digit {
	case "0":
		state.Level = RetrievalPlaying
		state.Folder = FolderNew
		return state, []RetrievalCommand{{Action: ActionPlayMessage, Value: string(FolderNew)}}
	case "1":
		state.Level = RetrievalPlaying
		state.Folder = FolderSaved
		return state, []RetrievalCommand{{Action: ActionPlayMessage, Value: string(FolderSaved)}}
	case "*":
		state.Level = RetrievalMain
		return state, []RetrievalCommand{{Action: ActionPlayPrompts, Prompts: MainMenuPrompts(state.HasTempGreet)}}
	default:
		state.Level = RetrievalMain
		return state, []RetrievalCommand{{Action: ActionPlayPrompts, Prompts: []string{"vm-invalid"}}}
	}
}

func stepRetrievalPlaying(state RetrievalState, digit string) (RetrievalState, []RetrievalCommand) {
	switch digit {
	case "*":
		state.SeekDeltaSecs = -3
		return state, []RetrievalCommand{{Action: ActionSeekMessage, Delta: -3}}
	case "#":
		state.SeekDeltaSecs = 3
		return state, []RetrievalCommand{{Action: ActionSeekMessage, Delta: 3}}
	default:
		state.Level = RetrievalMessage
		return stepRetrievalMessage(state, digit)
	}
}

func stepRetrievalMessage(state RetrievalState, digit string) (RetrievalState, []RetrievalCommand) {
	switch digit {
	case "4":
		state.Level = RetrievalPlaying
		return state, []RetrievalCommand{{Action: ActionPlayMessage, Value: "prev"}}
	case "5":
		state.Level = RetrievalPlaying
		return state, []RetrievalCommand{{Action: ActionPlayMessage, Value: "repeat"}}
	case "6":
		state.Level = RetrievalPlaying
		return state, []RetrievalCommand{{Action: ActionPlayMessage, Value: "next"}}
	case "7":
		return state, []RetrievalCommand{{Action: ActionDeleteMessage}, {Action: ActionPlayMessage, Value: "next"}}
	case "9":
		return state, []RetrievalCommand{{Action: ActionSaveMessage}}
	case "*":
		return state, []RetrievalCommand{{Action: ActionPlayPrompts, Prompts: []string{"vm-msginstruct"}}}
	case "#":
		state.Level = RetrievalDone
		return state, []RetrievalCommand{{Action: ActionHangup, Value: "normal"}}
	default:
		return state, []RetrievalCommand{{Action: ActionPlayPrompts, Prompts: []string{"vm-invalid"}}}
	}
}

func stepRetrievalOptions(state RetrievalState, digit string) (RetrievalState, []RetrievalCommand) {
	switch digit {
	case "1":
		state.GreetingKind = "unavailable"
		return state, []RetrievalCommand{{Action: ActionRecordGreeting, Value: "unavailable"}}
	case "2":
		state.GreetingKind = "busy"
		return state, []RetrievalCommand{{Action: ActionRecordGreeting, Value: "busy"}}
	case "3":
		state.GreetingKind = "name"
		return state, []RetrievalCommand{{Action: ActionRecordGreeting, Value: "name"}}
	case "4":
		if !state.HasTempGreet {
			state.GreetingKind = "temporary"
			return state, []RetrievalCommand{{Action: ActionRecordGreeting, Value: "temporary"}}
		}
		state.Level = RetrievalTempGreeting
		return state, []RetrievalCommand{{Action: ActionPlayPrompts, Prompts: []string{"vm-tempgreeting"}}}
	case "5":
		return state, []RetrievalCommand{{Action: ActionChangePin}}
	case "*":
		state.Level = RetrievalMain
		return state, []RetrievalCommand{{Action: ActionPlayPrompts, Prompts: MainMenuPrompts(state.HasTempGreet)}}
	default:
		return state, []RetrievalCommand{{Action: ActionPlayPrompts, Prompts: []string{"vm-invalid"}}}
	}
}

func stepRetrievalTempGreeting(state RetrievalState, digit string) (RetrievalState, []RetrievalCommand) {
	switch digit {
	case "1":
		state.GreetingKind = "temporary"
		state.Level = RetrievalOptions
		return state, []RetrievalCommand{{Action: ActionRecordGreeting, Value: "temporary"}}
	case "2":
		state.HasTempGreet = false
		state.Level = RetrievalOptions
		return state, []RetrievalCommand{{Action: ActionRemoveTempGreet}}
	case "*":
		state.Level = RetrievalOptions
		return state, []RetrievalCommand{{Action: ActionPlayPrompts, Prompts: []string{"vm-options"}}}
	default:
		return state, []RetrievalCommand{{Action: ActionPlayPrompts, Prompts: []string{"vm-invalid"}}}
	}
}
