package application_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// The pbx side of the IVR session seam (design D3, task 1.5). Telephony
// cannot import pbx-core (HLD 04 §10.1), so a pinned revision reaches the
// session as telephonyports.IVRFlow: pbx wraps the revision's graph, its
// calendar and a call-time resolver, and steps domain.Step in the session's
// terms. These tests pin that translation; the telephony tests drive the
// session over the same port with a scripted flow.

var ivrNow = time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC) // inside 08:00-18:00 UTC

func v1MenuFlow(t *testing.T, resolve application.IVRResolver) (telephonyports.IVRFlow, shareddomain.ExtensionID, shareddomain.ExtensionID) {
	t.Helper()
	open, noInput := shareddomain.NewExtensionID(), shareddomain.NewExtensionID()
	g, err := domain.ConvertV1(domain.FlowConfig{
		OpenExtensionID: &open, BusinessStartMinute: 480, BusinessEndMinute: 1080,
		Prompt: "sound:welcome", Menu: map[string]shareddomain.ExtensionID{"1": open},
		MenuTimeoutSeconds: 7, NoInputExtensionID: &noInput,
	})
	require.NoError(t, err)
	cal := domain.FlowCalendar{IsHoliday: func(time.Time) bool { return false }}
	return application.NewIVRFlow(g, cal, resolve), open, noInput
}

// Scenario "Open hours ring the open destination" / "A digit routes the
// caller": a converted v1 menu, stepped through the adapter, gives the
// session the same commands domain.Step gives, in telephony's vocabulary.
func TestIVRFlow_StepsTheInterpreterInTheSessionsTerms(t *testing.T) {
	flow, open, noInput := v1MenuFlow(t, nil)

	node, cmds := flow.Step(flow.Entry(), telephonyports.IVREvent{Kind: telephonyports.IVREventEntered}, ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{
		{Kind: telephonyports.IVRCommandAnswer},
		{Kind: telephonyports.IVRCommandPlay, Prompt: "sound:welcome"},
		{Kind: telephonyports.IVRCommandStartTimer, Timeout: 7 * time.Second},
	}, cmds, "a menu answers, plays and starts its timer")
	menu := node

	_, cmds = flow.Step(menu, telephonyports.IVREvent{Kind: telephonyports.IVREventDigit, Digit: "1"}, ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{
		{Kind: telephonyports.IVRCommandStopPlayback},
		{Kind: telephonyports.IVRCommandRoute, Target: telephonyports.IVRTarget{Kind: string(domain.FlowDestExtension), Ref: open.String()}},
	}, cmds)

	_, cmds = flow.Step(menu, telephonyports.IVREvent{Kind: telephonyports.IVREventTimeout}, ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{
		{Kind: telephonyports.IVRCommandStopPlayback},
		{Kind: telephonyports.IVRCommandRoute, Target: telephonyports.IVRTarget{Kind: string(domain.FlowDestExtension), Ref: noInput.String()}},
	}, cmds, "no input takes the no-input fallback")

	_, cmds = flow.Step(menu, telephonyports.IVREvent{Kind: telephonyports.IVREventDigit, Digit: "9"}, ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{
		{Kind: telephonyports.IVRCommandStopPlayback},
		{Kind: telephonyports.IVRCommandHangup, Reason: domain.ReasonIVRInvalidInput},
	}, cmds, "an invalid key without a fallback ends the call with its reason")

	_, cmds = flow.Step(menu, telephonyports.IVREvent{Kind: telephonyports.IVREventPlaybackFailed}, ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{{Kind: telephonyports.IVRCommandHangup, Reason: domain.ReasonIVRPromptFailed}}, cmds)
}

// Scenario "A branch that cannot be routed at call time ends the call with
// a reason": the session reports a failed resolution as RouteFailed and the
// adapter answers ivr_unroutable.
func TestIVRFlow_RouteFailedHangsUpUnroutable(t *testing.T) {
	flow, open, _ := v1MenuFlow(t, nil)
	node, _ := flow.Step(flow.Entry(), telephonyports.IVREvent{Kind: telephonyports.IVREventEntered}, ivrNow)
	gotoNode, _ := flow.Step(node, telephonyports.IVREvent{Kind: telephonyports.IVREventDigit, Digit: "1"}, ivrNow)
	require.NotEqual(t, node, gotoNode, "the call is at the goto node for %s", open)

	_, cmds := flow.Step(gotoNode, telephonyports.IVREvent{Kind: telephonyports.IVREventRouteFailed}, ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{{Kind: telephonyports.IVRCommandHangup, Reason: domain.ReasonIVRUnroutable}}, cmds)
}

// Scenario "A closed flow with no destination refuses" (D3 as built): a v1
// row with no closed extension, entered outside hours, hangs up
// ivr_unroutable in the session rather than being refused by the router.
func TestIVRFlow_ClosedWithoutDestinationHangsUpUnroutable(t *testing.T) {
	open := shareddomain.NewExtensionID()
	g, err := domain.ConvertV1(domain.FlowConfig{OpenExtensionID: &open, BusinessStartMinute: 480, BusinessEndMinute: 1080})
	require.NoError(t, err)
	flow := application.NewIVRFlow(g, domain.FlowCalendar{}, nil)
	closedHours := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)

	_, cmds := flow.Step(flow.Entry(), telephonyports.IVREvent{Kind: telephonyports.IVREventEntered}, closedHours)
	assert.Equal(t, []telephonyports.IVRCommand{{Kind: telephonyports.IVRCommandHangup, Reason: domain.ReasonIVRUnroutable}}, cmds)
}

// Resolve hands the route target back to pbx as the domain destination it
// came from, at call time, so a target deleted after publish fails here.
func TestIVRFlow_ResolveTranslatesTheTargetAtCallTime(t *testing.T) {
	ext := shareddomain.NewExtensionID()
	var asked []domain.FlowDestination
	want := telephonyports.IVRResolution{Destination: &telephonyports.IVRDestination{EndpointURI: "PJSIP/e_x", ExtensionID: &ext}}
	gone := errors.New("extension deleted")
	flow, _, _ := v1MenuFlow(t, func(_ context.Context, d domain.FlowDestination) (telephonyports.IVRResolution, error) {
		asked = append(asked, d)
		if d.Ref == ext.String() {
			return want, nil
		}
		return telephonyports.IVRResolution{}, gone
	})

	got, err := flow.Resolve(context.Background(), telephonyports.IVRTarget{Kind: "extension", Ref: ext.String()})
	require.NoError(t, err)
	assert.Equal(t, want, got)
	_, err = flow.Resolve(context.Background(), telephonyports.IVRTarget{Kind: "extension", Ref: "missing"})
	require.ErrorIs(t, err, gone)
	assert.Equal(t, []domain.FlowDestination{
		{Kind: domain.FlowDestExtension, Ref: ext.String()},
		{Kind: domain.FlowDestExtension, Ref: "missing"},
	}, asked)
}
