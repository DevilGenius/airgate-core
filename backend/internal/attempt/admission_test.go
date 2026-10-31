package attempt

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
)

type admissionSlots struct {
	acquired, released int
	err                error
}

func (*admissionSlots) Distributed() bool { return true }
func (s *admissionSlots) AcquireSlot(context.Context, int, string, int, time.Duration) error {
	s.acquired++
	return s.err
}
func (*admissionSlots) RenewSlot(context.Context, int, string, time.Duration) (bool, error) {
	return true, nil
}
func (s *admissionSlots) ReleaseSlot(context.Context, int, string) { s.released++ }

type admissionRPM struct {
	allowed           bool
	err               error
	reserves, refunds int
}

func (r *admissionRPM) TryIncrementRPM(context.Context, int, int, ...*scheduler.RPMReservation) (bool, error) {
	r.reserves++
	return r.allowed, r.err
}
func (r *admissionRPM) DecrementRPM(context.Context, int, ...*scheduler.RPMReservation) {
	r.refunds++
}

func TestSchedulerAdmissionRefundAndRelease(t *testing.T) {
	for _, evidence := range []execution.Evidence{execution.NotSent, execution.Rejected, execution.Executed, execution.PossiblyExecuted} {
		t.Run(string(evidence), func(t *testing.T) {
			slots, rpm := &admissionSlots{}, &admissionRPM{allowed: true}
			a := &SchedulerAdmission{Slots: slots, RPM: rpm, Lookup: func(context.Context, execution.Account) (Limits, error) {
				return Limits{Concurrency: 1, RPM: 10}, nil
			}}
			req := testRequest()
			req.Account.ID = "1"
			ctx, permit, err := a.Acquire(context.Background(), req)
			if err != nil || ctx.Err() != nil {
				t.Fatal(err)
			}
			permit.Finish(evidence)
			permit.Finish(execution.NotSent)
			wantRefund := 0
			if evidence == execution.NotSent {
				wantRefund = 1
			}
			if slots.released != 1 || rpm.refunds != wantRefund || rpm.reserves != 1 {
				t.Fatalf("release=%d refund=%d reserve=%d", slots.released, rpm.refunds, rpm.reserves)
			}
			if ctx.Err() == nil {
				t.Fatal("lease worker context survived finish")
			}
		})
	}
}

func TestSchedulerAdmissionRejectsWithoutLeakingSlots(t *testing.T) {
	for _, rpcErr := range []error{nil, errors.New("ambiguous redis response")} {
		slots, rpm := &admissionSlots{}, &admissionRPM{err: rpcErr}
		a := &SchedulerAdmission{Slots: slots, RPM: rpm, Lookup: func(context.Context, execution.Account) (Limits, error) {
			return Limits{Concurrency: 1}, nil
		}}
		req := testRequest()
		req.Account.ID = "1"
		_, permit, err := a.Acquire(context.Background(), req)
		if err == nil || permit != nil || slots.released != 1 || rpm.refunds != 0 {
			t.Fatalf("err=%v release=%d refund=%d", err, slots.released, rpm.refunds)
		}
	}
}

func TestSchedulerAdmissionChecksRevocationBeforeEachAttempt(t *testing.T) {
	slots, rpm := &admissionSlots{}, &admissionRPM{allowed: true}
	checks := 0
	a := &SchedulerAdmission{Slots: slots, RPM: rpm, Lookup: func(context.Context, execution.Account) (Limits, error) {
		checks++
		if checks > 1 {
			return Limits{}, errors.New("account revoked")
		}
		return Limits{Concurrency: 1}, nil
	}}
	req := testRequest()
	req.Account.ID = "1"
	_, permit, err := a.Acquire(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	permit.Finish(execution.Executed)
	req.AttemptID = "repair"
	if _, _, err := a.Acquire(context.Background(), req); err == nil || slots.acquired != 1 || rpm.reserves != 1 {
		t.Fatal("revoked repair reached admission")
	}
}
