package entitlements

import (
	"testing"
	"time"
)

func TestExtendOnlyRenewalUsesCalendarEnd(t *testing.T) {
	// Fixed endpoints keep the expected result independent of the calendar helper
	// and the date on which the settlement integration tests run.
	for _, tt := range []struct {
		from, unit string
		periods    int
		want       string
	}{
		{"2027-01-29", "month", 1, "2027-02-28"},
		{"2027-01-30", "month", 1, "2027-02-28"},
		{"2027-01-31", "month", 1, "2027-02-28"},
		{"2028-01-31", "month", 1, "2028-02-29"},
		{"2028-02-29", "year", 1, "2029-02-28"},
		{"2027-03-31", "month", 1, "2027-04-30"},
		{"2026-12-29", "month", 1, "2027-01-29"},
		{"2026-12-31", "month", 2, "2027-02-28"},
		{"2027-02-28", "month", 1, "2027-03-28"},
	} {
		t.Run(tt.from+"_to_"+tt.want, func(t *testing.T) {
			at := func(day string) time.Time {
				t.Helper()
				ts, err := time.Parse(time.RFC3339Nano, day+"T23:59:59.123456Z")
				if err != nil {
					t.Fatal(err)
				}
				return ts
			}
			end := at(tt.from)
			sub := Subscription{
				ID: 1, PlanID: 2, Lifecycle: "renewable", Status: "active",
				StartAt: end.AddDate(0, 0, -28), EndAt: end, FlowTotal: 1024, FlowUsed: 60, RenewalPriceMinor: 12000,
			}
			request := GrantRequest{
				PlanID: sub.PlanID, OrderType: "renewal", RenewalEffect: "extend_only",
				BillingUnit: tt.unit, BillingValue: tt.periods, TrafficBytes: sub.FlowTotal,
			}
			policy := GrantPolicy{IsRenewable: true, RenewalPriceMinor: sub.RenewalPriceMinor}
			grant, err := ApplyGrant(sub, request, policy, end.Add(-24*time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			got := grant.Subscription
			if want := at(tt.want); !got.EndAt.Equal(want) {
				t.Fatalf("end=%v, want %v", got.EndAt, want)
			}
			if !got.StartAt.Equal(sub.StartAt) || got.RenewalPriceMinor != sub.RenewalPriceMinor ||
				got.FlowTotal != sub.FlowTotal || got.FlowUsed != sub.FlowUsed || grant.QuotaDelta != 0 {
				t.Fatalf("extend-only changed start, price or quota: %+v", grant)
			}
		})
	}
}
