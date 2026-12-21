package workerjoin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// stubConductor answers the join routes as a conductor does: hello signs
// the nonce, join takes the request, and the answer is asked until polls
// reach approveAt, then what answer gives.
type stubConductor struct {
	id     Identity
	polls  atomic.Int32
	answer func() Answer
}

func (s *stubConductor) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == PathHello:
		var h HelloRequest
		if err := json.NewDecoder(r.Body).Decode(&h); err != nil || h.Code != "code-1" {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"this join link was used already, by box"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(Hello{PublicKey: s.id.PublicKey(), Signature: s.id.Sign(h.Nonce), Version: "v1.0.0"})
	case r.Method == http.MethodPost && r.URL.Path == PathJoin:
		_ = json.NewEncoder(w).Encode(Asked{RequestID: "r1", State: StateAsked})
	case r.Method == http.MethodGet && r.URL.Path == PathAnswer+"r1":
		if s.polls.Add(1) < 3 {
			_ = json.NewEncoder(w).Encode(Answer{State: StateAsked})
			return
		}
		_ = json.NewEncoder(w).Encode(s.answer())
	case r.URL.Path == "/broken":
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("not json"))
	default:
		http.NotFound(w, r)
	}
}

func newStub(t *testing.T, answer func(id Identity) Answer) (*httptest.Server, Identity) {
	t.Helper()
	id, err := NewIdentity()
	if err != nil {
		t.Fatal(err)
	}
	s := &stubConductor{id: id}
	s.answer = func() Answer { return answer(id) }
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv, id
}

// down is an address nothing answers at.
func down(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	return srv.URL
}

func TestClientTriesEachAddressAndReadsTheConductor(t *testing.T) {
	srv, id := newStub(t, func(Identity) Answer { return Answer{State: StateDeclined} })
	c := Client{Addresses: []string{down(t), srv.URL + "/"}}
	ctx := context.Background()
	h, err := c.Hello(ctx, "code-1", "n1")
	if err != nil {
		t.Fatalf("Hello past a down address: %v", err)
	}
	if err := VerifyConductor(id.Fingerprint(), h.PublicKey, "n1", h.Signature); err != nil {
		t.Fatalf("the hello does not prove the conductor: %v", err)
	}
	a, err := c.Submit(ctx, Submission{Code: "code-1"})
	if err != nil || a.RequestID != "r1" {
		t.Fatalf("Submit = %+v, %v", a, err)
	}
	// A refusal is the conductor's answer: the next address is not tried.
	_, err = c.Hello(ctx, "used", "n2")
	var refused *RefusedError
	if !errors.As(err, &refused) || refused.Status != http.StatusConflict || !strings.Contains(refused.Message, "used already") {
		t.Fatalf("Hello with a used code = %v", err)
	}
	if !strings.Contains(err.Error(), "the conductor refused: this join link was used already") {
		t.Fatalf("refusal says %q", err)
	}
}

func TestClientWithNoConductor(t *testing.T) {
	ctx := context.Background()
	if _, err := (Client{}).Hello(ctx, "c", "n"); err == nil || !strings.Contains(err.Error(), "no address") {
		t.Fatalf("no addresses = %v", err)
	}
	if _, err := (Client{Addresses: []string{down(t), down(t)}}).Hello(ctx, "c", "n"); err == nil {
		t.Fatal("every address down read as an answer")
	}
	srv, _ := newStub(t, func(Identity) Answer { return Answer{} })
	var refused *RefusedError
	err := (Client{Addresses: []string{srv.URL}}).callAt(ctx, srv.URL+"/broken", http.MethodGet, nil, &Answer{})
	if !errors.As(err, &refused) || refused.Message != "not json" {
		t.Fatalf("a broken answer = %v", err)
	}
}

func TestWaitOpensTheApprovedKey(t *testing.T) {
	key, err := NewMachineKey()
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := newStub(t, func(Identity) Answer {
		raw, err := workerproto.Encode(&workerproto.Approval{Machine: "box", Approved: true, By: "ann", Slots: 1, Repos: []string{"acme/a"}})
		if err != nil {
			t.Error(err)
		}
		sealed, err := Seal(key.Public(), "the-key")
		if err != nil {
			t.Error(err)
		}
		return Answer{State: StateApproved, Approval: raw, SealedKey: sealed}
	})
	ap, secret, err := Wait(context.Background(), Client{Addresses: []string{srv.URL}}, "r1", key, time.Millisecond)
	if err != nil || secret != "the-key" || ap.By != "ann" {
		t.Fatalf("Wait = %+v, %q, %v", ap, secret, err)
	}
}

func TestWaitEndsOnADeclineOrTheDeadline(t *testing.T) {
	key, err := NewMachineKey()
	if err != nil {
		t.Fatal(err)
	}
	declined, _ := newStub(t, func(Identity) Answer { return Answer{State: StateDeclined, Why: "not ours"} })
	if _, _, err := Wait(context.Background(), Client{Addresses: []string{declined.URL}}, "r1", key, time.Millisecond); !errors.Is(err, ErrDeclined) ||
		!strings.Contains(err.Error(), "not ours") {
		t.Fatalf("declined = %v", err)
	}
	waiting, _ := newStub(t, func(Identity) Answer { return Answer{State: StateAsked} })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, _, err := Wait(ctx, Client{Addresses: []string{waiting.URL}}, "r1", key, time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("no answer by the deadline = %v", err)
	}
	if _, _, err := Wait(context.Background(), Client{Addresses: []string{down(t)}}, "r1", key, time.Millisecond); err == nil {
		t.Fatal("a conductor that does not answer read as an answer")
	}
	// An approval that is not one, or a key sealed to another machine,
	// is refused.
	other, err := NewMachineKey()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := Seal(other.Public(), "k")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := workerproto.Encode(&workerproto.Approval{Machine: "box", Approved: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := opened(Answer{State: StateApproved, Approval: raw, SealedKey: sealed}, key); err == nil {
		t.Fatal("a key sealed to another machine opened")
	}
	if _, _, err := opened(Answer{State: StateApproved, Approval: json.RawMessage(`{}`)}, key); err == nil {
		t.Fatal("an empty approval read as one")
	}
}
