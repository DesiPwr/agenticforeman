package workerjoin

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// The calls a joining machine makes, before it has a key: each carries the
// link's code, which alone lets it in.
const (
	PathHello = "/workers/join/hello"
	PathJoin  = "/workers/join"
	// PathAnswer is followed by the request's id.
	PathAnswer = "/workers/join/"
)

// HelloRequest asks the conductor to prove itself on Nonce. Code must be a
// live join link's.
type HelloRequest struct {
	Code  string `json:"code"`
	Nonce string `json:"nonce"`
}

// Hello is the conductor proving itself: its public key, its signature on
// the nonce, its afm version, and what a machine may offer it: its servers
// and its projects' repos.
type Hello struct {
	PublicKey string   `json:"public_key"`
	Signature string   `json:"signature"`
	Version   string   `json:"version"`
	Servers   []string `json:"servers"`
	Repos     []string `json:"repos"`
}

// Submission is a machine's join request as sent: the link's code, the
// request in its protocol envelope, the figures its checks found, and the
// public half of the machine key its API key is to be sealed to. The
// request's own key is the machine's key for the link, which the
// link lets in once the machine is approved.
type Submission struct {
	Code    string          `json:"code"`
	Request json.RawMessage `json:"request"`
	Facts   Facts           `json:"facts"`
	SealTo  string          `json:"seal_to"`
}

// NewSubmission wraps req for sending, its API key to be sealed to sealTo.
func NewSubmission(code string, req *workerproto.JoinRequest, f Facts, sealTo string) (Submission, error) {
	raw, err := workerproto.Encode(req)
	if err != nil {
		return Submission{}, err //nolint:wrapcheck // workerproto says what it encoded
	}
	return Submission{Code: code, Request: raw, Facts: f, SealTo: sealTo}, nil
}

// JoinRequest is the submission's request, decoded strictly.
func (s Submission) JoinRequest() (*workerproto.JoinRequest, error) {
	m, err := workerproto.Decode(s.Request)
	if err != nil {
		return nil, err //nolint:wrapcheck // workerproto says what it refused
	}
	req, ok := m.(*workerproto.JoinRequest)
	if !ok {
		return nil, fmt.Errorf("a join carries a %s, not a join request", m.Kind())
	}
	return req, nil
}

// Asked is the conductor taking a request: its id, which the machine
// reads its answer by, and its state.
type Asked struct {
	RequestID string `json:"request_id"`
	State     string `json:"state"`
}

// Answer is where a join request stands. Once approved it holds the
// approval in its protocol envelope and the machine's API key sealed to
// its machine key; once declined, why.
type Answer struct {
	State     string          `json:"state"`
	Approval  json.RawMessage `json:"approval,omitempty"`
	SealedKey string          `json:"sealed_key,omitempty"`
	Why       string          `json:"why,omitempty"`
}

// RefusedError is the conductor refusing a call, in its own words, such
// as a join link used already.
type RefusedError struct {
	Status  int
	Message string
}

func (e *RefusedError) Error() string { return "the conductor refused: " + e.Message }

// ConductorAPI is what a joining machine calls on the conductor.
type ConductorAPI interface {
	Hello(ctx context.Context, code, nonce string) (Hello, error)
	Submit(ctx context.Context, s Submission) (Asked, error)
	Poll(ctx context.Context, requestID string) (Answer, error)
}
