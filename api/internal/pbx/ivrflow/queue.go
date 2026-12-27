package ivrflow

import (
	"context"
	"errors"
	"fmt"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	telephonyports "atsap-api/internal/telephony/ports"
)

// QueueJoiner joins the call being resolved to the queue ref names
// (pbx-core's QueueService.Join, bound to the call).
type QueueJoiner func(ctx context.Context, ref domain.QueueRef) (ports.QueueJoinResult, error)

var (
	errNoQueueJoiner    = errors.New("queues are not configured")
	errEmptyQueueResult = errors.New("queue join gave no outcome")
)

// ResolveQueue resolves a goto queue at call time (pbx-queues design D4
// item 1): the caller is joined and the session holds them in the entry
// (the Queue branch); a join sent elsewhere resolves that destination as
// any goto does (a hangup ends the call with its reason); a refusal ends
// the call with its reason, busy for a full queue. A bad ref or a failed
// join is an error, so the flow takes RouteFailed. resolve is the
// resolver of what follows the queue, so it counts one more routing hop
// (design D5).
func ResolveQueue(ctx context.Context, d domain.FlowDestination, join QueueJoiner, resolve IVRResolver) (telephonyports.IVRResolution, error) {
	if join == nil {
		return telephonyports.IVRResolution{}, errNoQueueJoiner
	}
	ref, err := domain.ParseQueueRef(d.Ref)
	if err != nil {
		return telephonyports.IVRResolution{}, err
	}
	res, err := join(ctx, ref)
	if err != nil {
		return telephonyports.IVRResolution{}, fmt.Errorf("join queue %s: %w", ref.QueueID, err)
	}
	switch {
	case res.Joined != nil:
		return telephonyports.IVRResolution{Queue: &telephonyports.IVRQueueJoin{
			EntryID:    telephonyports.QueueEntryID(res.Joined.EntryID),
			JoinPrompt: res.Joined.JoinPrompt,
			MOHClass:   res.Joined.MOHClass,
		}}, nil
	case res.Next != nil && res.Next.Kind == domain.FlowDestHangup:
		// A queue destination may hang up, which a flow does with a
		// hangup command instead; it ends the call with its reason.
		return telephonyports.IVRResolution{Refused: domain.HangupReason(res.Next.Ref)}, nil
	case res.Next != nil:
		if resolve == nil {
			return telephonyports.IVRResolution{}, errNoIVRResolver
		}
		return resolve(ctx, *res.Next)
	case res.Refused != "":
		// A busy refusal (a full queue with no full destination) is SIP
		// 486 before answer (design D6).
		return telephonyports.IVRResolution{Refused: res.Refused, Busy: res.Busy}, nil
	}
	return telephonyports.IVRResolution{}, errEmptyQueueResult
}
