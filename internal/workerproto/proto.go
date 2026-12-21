// Package workerproto is the conductor protocol: the messages a
// worker machine and the conductor send each other. Only work moves (a
// machine's offer, tickets, briefs, events, results), never a credential, a
// session token or plan usage beyond a figure.
//
// Every message travels in an envelope naming its kind and the version of
// that kind, as JSON. Decoding is strict: an unknown kind, a version other
// than the one this afm speaks, or a field it does not know is refused, so
// a newer worker and an older conductor never quietly misread each other.
// This package only encodes and decodes; sending and receiving belong to
// the parts that connect machines.
package workerproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Kind names a message.
type Kind string

// The messages, in the order a machine meets them.
const (
	KindJoinRequest  Kind = "join_request"
	KindApproval     Kind = "approval"
	KindHello        Kind = "hello"
	KindHeartbeat    Kind = "heartbeat"
	KindFigures      Kind = "figures"
	KindWorkRequest  Kind = "work_request"
	KindWorkGrant    Kind = "work_grant"
	KindEventReport  Kind = "event_report"
	KindResult       Kind = "result"
	KindLeaseRevoked Kind = "lease_revoked"
	KindDrop         Kind = "drop"
	// an agent's hub call made on a worker, a worker asking to
	// push a leased ticket's branch, and an agent's hook made on a worker.
	KindHubCall     Kind = "hub_call"
	KindPushRequest Kind = "push_request"
	KindHookCall    Kind = "hook_call"
	// the conductor's answer to a check-in, a worker going away,
	// and a paused worker's self-test.
	KindCheckInAnswer Kind = "check_in_answer"
	KindGoingAway     Kind = "going_away"
	KindSelfTest      Kind = "self_test"
	// a worker asking before it pushes or opens a pull request.
	KindPublish Kind = "publish"
)

// Versions are the version of each message this afm speaks. Changing a
// message's fields raises its version here.
var Versions = map[Kind]int{
	KindJoinRequest: 1, KindApproval: 1, KindHello: 1, KindHeartbeat: 1, KindFigures: 1, KindWorkRequest: 3,
	KindWorkGrant: 2, KindEventReport: 2, KindResult: 1, KindLeaseRevoked: 1, KindDrop: 1,
	KindCheckInAnswer: 1, KindGoingAway: 1, KindSelfTest: 1, KindPublish: 1,
	KindResources: 1, KindHubCall: 1, KindPushRequest: 1, KindHookCall: 1,
	KindCheckAdmit: 1, KindCheckAdmitAnswer: 1, KindCheckDone: 1,
}

// Message is one of the protocol's messages.
type Message interface {
	Kind() Kind
}

// envelope is a message on the wire.
type envelope struct {
	Kind    Kind            `json:"kind"`
	Version int             `json:"version"`
	Body    json.RawMessage `json:"body"`
}

// Encode is m as JSON in its envelope, at this afm's version of its kind.
func Encode(m Message) ([]byte, error) {
	if m == nil {
		return nil, errors.New("encode a message: no message")
	}
	body, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", m.Kind(), err)
	}
	out, err := json.Marshal(envelope{Kind: m.Kind(), Version: Versions[m.Kind()], Body: body})
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", m.Kind(), err)
	}
	return out, nil
}

// Decode reads one message, refusing an unknown kind, field or version.
func Decode(data []byte) (Message, error) {
	var env envelope
	if err := strict(data, &env); err != nil {
		return nil, fmt.Errorf("decode a message: %w", err)
	}
	m := empty(env.Kind)
	if m == nil {
		return nil, fmt.Errorf("decode a message: unknown message kind %q", env.Kind)
	}
	if want := Versions[env.Kind]; env.Version != want {
		return nil, fmt.Errorf("decode %s: version %d, this afm speaks version %d", env.Kind, env.Version, want)
	}
	if len(env.Body) == 0 {
		return nil, fmt.Errorf("decode %s: no body", env.Kind)
	}
	if err := strict(env.Body, m); err != nil {
		return nil, fmt.Errorf("decode %s: %w", env.Kind, err)
	}
	return m, nil
}

// strict decodes exactly one JSON value into v, refusing unknown fields.
func strict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err //nolint:wrapcheck // callers wrap
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more data after the message")
	}
	return nil
}

// empty is a new message of kind k to decode into, nil for an unknown kind.
func empty(k Kind) Message {
	switch k {
	case KindJoinRequest:
		return &JoinRequest{}
	case KindApproval:
		return &Approval{}
	case KindHello:
		return &Hello{}
	case KindHeartbeat:
		return &Heartbeat{}
	case KindFigures:
		return &Figures{}
	case KindWorkRequest:
		return &WorkRequest{}
	case KindWorkGrant:
		return &WorkGrant{}
	case KindEventReport:
		return &EventReport{}
	case KindResult:
		return &Result{}
	case KindLeaseRevoked:
		return &LeaseRevoked{}
	case KindDrop:
		return &Drop{}
	case KindHubCall:
		return &HubCall{}
	case KindPushRequest:
		return &PushRequest{}
	case KindHookCall:
		return &HookCall{}
	case KindCheckInAnswer:
		return &CheckInAnswer{}
	case KindGoingAway:
		return &GoingAway{}
	case KindSelfTest:
		return &SelfTest{}
	case KindPublish:
		return &Publish{}
	case KindResources:
		return &Resources{}
	case KindCheckAdmit:
		return &CheckAdmit{}
	case KindCheckAdmitAnswer:
		return &CheckAdmitAnswer{}
	case KindCheckDone:
		return &CheckDone{}
	}
	return nil
}
