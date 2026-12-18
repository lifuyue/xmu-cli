package checkin

import (
	"context"
	"fmt"
	"time"

	"github.com/lifuyue/xmu-cli/internal/relay"
	"github.com/lifuyue/xmu-cli/internal/school"
)

type Room struct {
	Plan    Plan
	Session *relay.Session
}

func Start(ctx context.Context, endpoint, token string, p Plan, ttl time.Duration) (*Room, error) {
	return start(ctx, endpoint, token, p, ttl, nil)
}
func start(ctx context.Context, endpoint, token string, p Plan, ttl time.Duration, broker *relay.Broker) (*Room, error) {
	if len(p.People) == 0 || !p.valid() {
		return nil, ErrMissing
	}
	label := fmt.Sprintf("同场待签 %d 人", len(p.People))
	if p.Title != "" {
		label += " · " + p.Title
	}
	s, e := relay.StartWithBroker(ctx, endpoint, token, relay.Target{Mode: p.Mode, Course: p.Course, Label: label, Count: len(p.People)}, ttl, broker)
	if e != nil {
		return nil, e
	}
	return &Room{Plan: p, Session: s}, nil
}
func (r *Room) Ready() Row {
	v := r.Plan.Summary()
	if !r.Plan.Started.IsZero() {
		v["started"] = stamp(r.Plan.Started)
	}
	v["expires"] = r.Session.Expires.In(school.China).Format(time.RFC3339)
	v["url"] = r.Session.Link
	v["event"] = "ready"
	v["demo"] = false
	return v
}
func Cancel(s *relay.Session) {
	defer s.Clear()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_ = s.Cancel(ctx)
}
func (r *Room) Wait(ctx context.Context, m *Manager) Batch {
	s := r.Session
	value, e := s.Await(ctx)
	if e != nil {
		Cancel(s)
		return Batch{Err: e}
	}
	defer s.Clear()
	// Never queue plaintext or replay a received input.
	if ctx.Err() != nil {
		return Batch{Err: ctx.Err()}
	}
	// Once a valid input arrives, let the bounded readback finish even if a
	// later observation has already seen the student's answer.
	timeout, stop := context.WithTimeout(context.WithoutCancel(ctx), 42*time.Second)
	defer stop()
	b := m.Dispatch(timeout, r.Plan, school.SignInput{Code: value.Code, QR: value.QR, Lat: value.Lat, Lon: value.Lon, Accuracy: value.Accuracy}, false)
	ack, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	sent := s.Complete(ack, relay.Receipt{OK: b.Err == nil, Message: b.Message()}) == nil
	for _, row := range b.Rows {
		row["event"] = "result"
		row["receipt_delivered"] = sent
	}
	return b
}
