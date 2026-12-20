package billing

import (
	"context"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/go-redis/redismock/v9"

	"github.com/DevilGenius/airgate-core/internal/infra/accountcache"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
)

func TestReviewUsesPostedRateAndIndependentRounding(t *testing.T) {
	p := PostedRequest{
		Record: RequestRecord{RequestID: "req", BundleID: 1, GroupID: 2, APIKeyID: 3, UserID: 4, RequestedModel: "alias", ChargePriceKey: "model:a", SellRate: "0.5", Policy: routingbundle.Policy{ChargeMultiplier: "2", RequestFee: "0.001"}},
		Posted: Settlement{Currency: "USD", Provisional: true, Delivered: []string{"a"}, Debit: "0.00600000", Billed: "0.00300000"},
	}
	base, _ := new(big.Rat).SetString("0.0025000025")
	v, err := p.reprice("req", 1, base)
	if err != nil || v.Delta != (Adjustment{UserDebit: "0.00000001", KeyBilled: "0.00000000"}) || v.Final.Provisional || !p.Posted.Provisional {
		t.Fatal(v, err)
	}
	for _, invalid := range []Settlement{{}, {Currency: "USD", Provisional: true}, {Currency: "USD", Delivered: []string{"a"}, Debit: "0.00000000", Billed: "0.00000000"}} {
		p.Posted = invalid
		if _, err = p.reprice("req", 1, base); !errors.Is(err, ErrAdjustmentConflict) {
			t.Fatal("adjusted unposted or final request", err)
		}
	}
}

func TestCorrectionInvalidatesOnlyOriginalAccountDay(t *testing.T) {
	rdb, mock := redismock.NewClientMock()
	defer func() { _ = rdb.Close() }()
	r := &Recorder{rdb: rdb}
	at := time.Date(2026, 1, 7, 1, 2, 3, 0, time.UTC)
	effect := AdjustmentEffect{OccurredAt: at, AccountID: 17}
	mock.ExpectHDel(accountcache.TodayStatsKey(accountcache.Day(at)), accountcache.TodayStatsFields(17)...).SetVal(5)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r.adjustmentCommitted(ctx, effect, Adjustment{UserDebit: "-1.00000000"})
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
