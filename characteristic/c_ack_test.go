package characteristic

import (
	"net/http"
	"testing"
	"time"
)

func ackChar(timeout time.Duration, fn func(interface{}, *http.Request) (interface{}, int)) *C {
	c := New()
	c.Format = FormatBool
	c.Permissions = []string{PermissionRead, PermissionWrite}
	c.Val = false
	c.AsyncWrites = true
	c.AckTimeout = timeout
	c.SetValueRequestFunc = fn
	return c
}

var ackReq = &http.Request{RemoteAddr: "192.168.4.164:1"}

// Ack is held until the handler confirms, state applied optimistically.
func TestAckHeldUntilConfirm(t *testing.T) {
	release := make(chan struct{})
	c := ackChar(2*time.Second, func(v interface{}, r *http.Request) (interface{}, int) {
		<-release
		return nil, 0
	})
	done := make(chan struct{})
	go func() { c.SetValueRequest(true, ackReq); close(done) }()
	time.Sleep(80 * time.Millisecond)
	if c.Value() != true {
		t.Fatal("optimistic state not applied before ack")
	}
	select {
	case <-done:
		t.Fatal("ack released before confirmation")
	default:
	}
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("ack not released on confirmation")
	}
}

// Ack releases at the bound on a hung backend; handler continues.
func TestAckReleasedAtBound(t *testing.T) {
	hang := make(chan struct{})
	defer close(hang)
	c := ackChar(120*time.Millisecond, func(v interface{}, r *http.Request) (interface{}, int) {
		<-hang
		return nil, 0
	})
	start := time.Now()
	if _, code := c.SetValueRequest(true, ackReq); code != 0 {
		t.Fatalf("code %d", code)
	}
	if d := time.Since(start); d < 100*time.Millisecond || d > time.Second {
		t.Fatalf("ack bound not honored: %s", d)
	}
}

// A superseding write releases the earlier ack immediately.
func TestAckSupersededImmediate(t *testing.T) {
	hang := make(chan struct{})
	defer close(hang)
	c := ackChar(5*time.Second, func(v interface{}, r *http.Request) (interface{}, int) {
		<-hang
		return nil, 0
	})
	first := make(chan struct{})
	go func() { c.SetValueRequest(true, ackReq); close(first) }()
	time.Sleep(50 * time.Millisecond)
	go c.SetValueRequest(false, ackReq)
	select {
	case <-first:
	case <-time.After(time.Second):
		t.Fatal("superseded ack not released immediately")
	}
}

// Handler failure reverts the optimistic value.
func TestAckFailureReverts(t *testing.T) {
	c := ackChar(2*time.Second, func(v interface{}, r *http.Request) (interface{}, int) {
		return nil, -70402
	})
	c.SetValueRequest(true, ackReq)
	deadline := time.Now().Add(time.Second)
	for c.Value() != false && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if c.Value() != false {
		t.Fatal("failed confirmation did not revert")
	}
}
