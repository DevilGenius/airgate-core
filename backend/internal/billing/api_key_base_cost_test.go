package billing

import "testing"

func TestKeyChargeFollowsUserDebitWithoutChangingAccountCost(t *testing.T) {
	for _, sell := range []float64{0, 1, 3} {
		got := NewCalculator().Calculate(CalculateInput{InputCost: 10, BillingRate: 0.2, SellRate: sell, AccountRate: 0.7})
		if got.ActualCost != 2 || got.BilledCost != 2*sell || got.AccountCost != 7 {
			t.Fatal(got)
		}
	}
}

func TestAPIKeyChargePersistsSeparatelyFromUserBalance(t *testing.T) {
	db := openBillingRecorderDB(t, "key-charge")
	defer closeBillingDB(t, db)
	ctx := t.Context()
	user, group, account, key := createBillingFixture(t, ctx, db, "key-charge")
	db.User.UpdateOneID(user.ID).SetBalance(100).SaveX(ctx)
	calc := NewCalculator().Calculate(CalculateInput{InputCost: 10, BillingRate: 0.2, SellRate: 3, AccountRate: 0.7})
	record := billingRecordForFixture("bill_key", user, group, account, key)
	record.InputCost, record.TotalCost, record.ActualCost, record.BilledCost, record.AccountCost = calc.InputCost, calc.TotalCost, calc.ActualCost, calc.BilledCost, calc.AccountCost
	record.ServiceTier = "priority"
	before := db.APIKey.GetX(ctx, key.ID)
	recorder := NewRecorder(db, 1)
	defer recorder.Stop()
	id, err := recorder.RecordSync(ctx, record)
	if err != nil {
		t.Fatal(err)
	}
	u := db.User.GetX(ctx, user.ID)
	k := db.APIKey.GetX(ctx, key.ID)
	log := db.UsageLog.GetX(ctx, id)
	if u.Balance != 98 || !almostEqual(k.UsedQuota-before.UsedQuota, 6) || !almostEqual(k.UsedQuotaActual-before.UsedQuotaActual, 2) {
		t.Fatalf("user=%g key=%g actual=%g", u.Balance, k.UsedQuota, k.UsedQuotaActual)
	}
	if log.ServiceTier != "priority" || log.ActualCost != 2 || log.BilledCost != 6 {
		t.Fatalf("usage changed tier or charges: %+v", log)
	}
}
