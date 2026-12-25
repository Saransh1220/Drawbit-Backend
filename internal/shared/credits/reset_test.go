package credits

import (
	"testing"
	"time"
)

func ptrTime(t time.Time) *time.Time {
	u := t.UTC()
	return &u
}

func ptrInt(v int) *int { return &v }

func TestNextMonthlyResetAt(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+30*60)
	cases := []struct {
		name string
		now  time.Time
		want time.Time
	}{
		{
			name: "mid month utc",
			now:  time.Date(2026, 12, 25, 11, 45, 0, 0, time.UTC),
			want: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			name: "january rolls to february",
			now:  time.Date(2027, 1, 31, 23, 59, 59, 0, time.UTC),
			want: time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			name: "leap year february",
			now:  time.Date(2028, 2, 10, 0, 0, 0, 0, time.UTC),
			want: time.Date(2028, 3, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			name: "non-utc timestamp converts before computing month",
			now:  time.Date(2027, 1, 1, 2, 0, 0, 0, ist), // 2026-12-31T20:30:00Z
			want: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := NextMonthlyResetAt(tc.now)
			if !got.Equal(tc.want) || got.Location() != time.UTC {
				t.Fatalf("NextMonthlyResetAt(%v) = %v (%v), want %v (UTC)", tc.now, got, got.Location(), tc.want)
			}
		})
	}
}

func TestAddMonthsClampedAndAdvanceAnchorAfter(t *testing.T) {
	jan31 := time.Date(2027, 1, 31, 14, 30, 0, 0, time.UTC)
	if got := AddMonthsClamped(jan31, 1); !got.Equal(time.Date(2027, 2, 28, 14, 30, 0, 0, time.UTC)) {
		t.Fatalf("non-leap Jan31+1m = %v", got)
	}
	if got := AddMonthsClamped(jan31, 2); !got.Equal(time.Date(2027, 3, 31, 14, 30, 0, 0, time.UTC)) {
		t.Fatalf("Jan31+2m must not drift: got %v", got)
	}
	leapJan31 := time.Date(2028, 1, 31, 8, 0, 0, 0, time.UTC)
	if got := AddMonthsClamped(leapJan31, 1); !got.Equal(time.Date(2028, 2, 29, 8, 0, 0, 0, time.UTC)) {
		t.Fatalf("leap Jan31+1m = %v", got)
	}
	if got := AdvanceAnchorAfter(jan31, time.Date(2027, 4, 15, 0, 0, 0, 0, time.UTC)); !got.Equal(time.Date(2027, 4, 30, 14, 30, 0, 0, time.UTC)) {
		t.Fatalf("AdvanceAnchorAfter = %v", got)
	}
	if got := AdvanceAnchorAfter(jan31, time.Date(2027, 1, 31, 14, 30, 0, 0, time.UTC)); !got.Equal(time.Date(2027, 2, 28, 14, 30, 0, 0, time.UTC)) {
		t.Fatalf("exact boundary must advance strictly after now: got %v", got)
	}
}

func TestEvaluateBillingGrant(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	jan25 := time.Date(2027, 1, 25, 12, 0, 0, 0, time.UTC)
	feb25 := time.Date(2027, 2, 25, 12, 0, 0, 0, time.UTC)

	t.Run("first purchase sets billing reset to next billing date", func(t *testing.T) {
		got := EvaluateBillingGrant(BillingCreditState{}, BillingGrantInput{
			SameSubscription: false,
			EventPeriodEnd:   ptrTime(jan25),
			MonthlyCredits:   10,
			Now:              now,
		})
		if got.Remaining != 10 || got.Limit != 10 || got.NextResetAt == nil || !got.NextResetAt.Equal(jan25) || !got.PeriodEnd.Equal(jan25) {
			t.Fatalf("unexpected first grant: %+v", got)
		}
	})

	t.Run("duplicate or jittered same-period webhook preserves balance", func(t *testing.T) {
		jitter := jan25.Add(12 * time.Hour)
		got := EvaluateBillingGrant(BillingCreditState{
			Remaining:   3,
			Limit:       10,
			ResetMonth:  "2026-12",
			NextResetAt: ptrTime(jan25),
			PeriodEnd:   ptrTime(jan25),
			CycleAnchor: ptrTime(jan25),
		}, BillingGrantInput{
			SameSubscription: true,
			EventPeriodEnd:   ptrTime(jitter),
			MonthlyCredits:   10,
			Now:              now,
		})
		if got.Remaining != 3 || !got.NextResetAt.Equal(jan25) || !got.PeriodEnd.Equal(jan25) {
			t.Fatalf("same-period jitter should preserve credits and dates: %+v", got)
		}
	})

	t.Run("pause and unpause restores suspended balance without double grant", func(t *testing.T) {
		got := EvaluateBillingGrant(BillingCreditState{
			Remaining:   0,
			Suspended:   ptrInt(4),
			Limit:       10,
			ResetMonth:  "2026-12",
			NextResetAt: ptrTime(jan25),
			PeriodEnd:   ptrTime(jan25),
			CycleAnchor: ptrTime(jan25),
		}, BillingGrantInput{
			SameSubscription: true,
			EventPeriodEnd:   nil,
			MonthlyCredits:   10,
			Now:              now.Add(24 * time.Hour),
		})
		if got.Remaining != 4 || got.Suspended != nil || !got.NextResetAt.Equal(jan25) {
			t.Fatalf("unpause should restore suspended balance: %+v", got)
		}
	})

	t.Run("cancel and resubscribe inside unexpired cycle prevents credit farming", func(t *testing.T) {
		got := EvaluateBillingGrant(BillingCreditState{
			Remaining:   0,
			Suspended:   ptrInt(2),
			Limit:       10,
			ResetMonth:  "2026-12",
			NextResetAt: ptrTime(jan25),
			PeriodEnd:   ptrTime(jan25),
			CycleAnchor: ptrTime(jan25),
		}, BillingGrantInput{
			SameSubscription: false,
			EventPeriodEnd:   ptrTime(feb25),
			MonthlyCredits:   10,
			Now:              now.Add(24 * time.Hour),
		})
		if got.Remaining != 2 || !got.NextResetAt.Equal(jan25) || !got.PeriodEnd.Equal(jan25) {
			t.Fatalf("replacement inside unexpired cycle must preserve suspended credits: %+v", got)
		}
	})

	t.Run("renewal advancing period grants full credits", func(t *testing.T) {
		got := EvaluateBillingGrant(BillingCreditState{
			Remaining:   1,
			Limit:       10,
			ResetMonth:  "2026-12",
			NextResetAt: ptrTime(jan25),
			PeriodEnd:   ptrTime(jan25),
			CycleAnchor: ptrTime(jan25),
		}, BillingGrantInput{
			SameSubscription: true,
			EventPeriodEnd:   ptrTime(feb25),
			MonthlyCredits:   10,
			Now:              jan25.Add(time.Minute),
		})
		if got.Remaining != 10 || !got.NextResetAt.Equal(feb25) || !got.PeriodEnd.Equal(feb25) {
			t.Fatalf("renewal should reset credits and dates: %+v", got)
		}
	})

	t.Run("annual plan steps monthly from purchase anchor while keeping annual period end", func(t *testing.T) {
		annualEnd := time.Date(2027, 12, 25, 12, 0, 0, 0, time.UTC)
		got := EvaluateBillingGrant(BillingCreditState{}, BillingGrantInput{
			EventPeriodEnd: ptrTime(annualEnd),
			MonthlyCredits: 10,
			Now:            now,
		})
		if got.Remaining != 10 || !got.NextResetAt.Equal(jan25) || !got.PeriodEnd.Equal(annualEnd) || !got.CycleAnchor.Equal(now) {
			t.Fatalf("annual grant mismatch: %+v", got)
		}
	})

	t.Run("migrated same-month row backfills dates without double grant", func(t *testing.T) {
		got := EvaluateBillingGrant(BillingCreditState{
			Remaining:  3,
			Limit:      10,
			ResetMonth: "2026-12",
		}, BillingGrantInput{
			SameSubscription: true,
			EventPeriodEnd:   ptrTime(jan25),
			MonthlyCredits:   10,
			Now:              now,
		})
		if got.Remaining != 3 || !got.NextResetAt.Equal(jan25) || !got.PeriodEnd.Equal(jan25) {
			t.Fatalf("migration backfill should not double grant: %+v", got)
		}
	})

	t.Run("past provider periodEnd is ignored safely", func(t *testing.T) {
		past := now.Add(-24 * time.Hour)
		got := EvaluateBillingGrant(BillingCreditState{}, BillingGrantInput{
			EventPeriodEnd: ptrTime(past),
			MonthlyCredits: 10,
			Now:            now,
		})
		if got.Remaining != 10 || got.NextResetAt != nil || got.PeriodEnd != nil {
			t.Fatalf("past periodEnd must not poison nextResetAt: %+v", got)
		}
	})
}

func TestEvaluateLazyRolloverAndDisplayResetAt(t *testing.T) {
	jan25 := time.Date(2027, 1, 25, 12, 0, 0, 0, time.UTC)
	feb25 := time.Date(2027, 2, 25, 12, 0, 0, 0, time.UTC)
	dec25Annual := time.Date(2027, 12, 25, 12, 0, 0, 0, time.UTC)

	t.Run("before reset date keeps balance", func(t *testing.T) {
		out, changed := EvaluateLazyRollover(LazyRolloverState{
			Remaining:   2,
			Limit:       10,
			ResetMonth:  "2026-12",
			NextResetAt: ptrTime(jan25),
			PeriodEnd:   ptrTime(jan25),
			CycleAnchor: ptrTime(jan25),
		}, 10, time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC))
		if changed || out.Remaining != 2 {
			t.Fatalf("should not roll over on Jan 1 when billing resets Jan 25: changed=%t %+v", changed, out)
		}
	})

	t.Run("past reset date rolls over and advances periodEnd to block delayed webhook double-grant", func(t *testing.T) {
		out, changed := EvaluateLazyRollover(LazyRolloverState{
			Remaining:   0,
			Limit:       10,
			ResetMonth:  "2026-12",
			NextResetAt: ptrTime(jan25),
			PeriodEnd:   ptrTime(jan25),
			CycleAnchor: ptrTime(jan25),
		}, 10, jan25.Add(time.Minute))
		if !changed || out.Remaining != 10 || !out.NextResetAt.Equal(feb25) || !out.PeriodEnd.Equal(feb25) {
			t.Fatalf("monthly lazy rollover mismatch: changed=%t %+v", changed, out)
		}
		// Delayed renewal webhook arriving 2m later with Feb 25 must NOT reset spent credits.
		out.Remaining = 7
		afterWebhook := EvaluateBillingGrant(BillingCreditState{
			Remaining:   out.Remaining,
			Limit:       out.Limit,
			ResetMonth:  out.ResetMonth,
			NextResetAt: out.NextResetAt,
			PeriodEnd:   out.PeriodEnd,
			CycleAnchor: out.CycleAnchor,
		}, BillingGrantInput{
			SameSubscription: true,
			EventPeriodEnd:   ptrTime(feb25),
			MonthlyCredits:   10,
			Now:              jan25.Add(3 * time.Minute),
		})
		if afterWebhook.Remaining != 7 {
			t.Fatalf("delayed webhook after lazy rollover double-granted: remaining=%d", afterWebhook.Remaining)
		}
	})

	t.Run("annual lazy rollover never shrinks annual periodEnd", func(t *testing.T) {
		out, changed := EvaluateLazyRollover(LazyRolloverState{
			Remaining:   1,
			Limit:       10,
			ResetMonth:  "2026-12",
			NextResetAt: ptrTime(jan25),
			PeriodEnd:   ptrTime(dec25Annual),
			CycleAnchor: ptrTime(time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)),
		}, 10, jan25.Add(time.Minute))
		if !changed || out.Remaining != 10 || !out.NextResetAt.Equal(feb25) || !out.PeriodEnd.Equal(dec25Annual) {
			t.Fatalf("annual lazy rollover shrank periodEnd: %+v", out)
		}
	})

	t.Run("cancel_at_period_end suppresses both lazy rollover and display reset date", func(t *testing.T) {
		out, changed := EvaluateLazyRollover(LazyRolloverState{
			Remaining:         0,
			Limit:             10,
			NextResetAt:       ptrTime(jan25),
			PeriodEnd:         ptrTime(jan25),
			CycleAnchor:       ptrTime(jan25),
			CancelAtPeriodEnd: true,
		}, 10, jan25.Add(time.Minute))
		if changed || out.Remaining != 0 {
			t.Fatalf("canceled-at-period-end account must not receive lazy rollover: changed=%t %+v", changed, out)
		}
		if got := DisplayResetAt(ptrTime(jan25), ptrTime(jan25), true, jan25.Add(-time.Hour)); got != nil {
			t.Fatalf("expected nil display reset for cancel_at_period_end, got %v", got)
		}
	})

	t.Run("DisplayResetAt advances past dates and falls back to UTC month when unset", func(t *testing.T) {
		if got := DisplayResetAt(ptrTime(jan25), ptrTime(jan25), false, jan25.Add(time.Hour)); got == nil || !got.Equal(feb25) {
			t.Fatalf("DisplayResetAt should advance past date to Feb 25, got %v", got)
		}
		fallback := DisplayResetAt(nil, nil, false, time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC))
		if fallback == nil || !fallback.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("DisplayResetAt fallback mismatch: %v", fallback)
		}
	})

	t.Run("IsCanceledPeriodExpired blocks delayed cancellation webhooks", func(t *testing.T) {
		if IsCanceledPeriodExpired(false, ptrTime(jan25), ptrTime(jan25), feb25) {
			t.Fatal("active renewing subscription must not be treated as expired cancellation")
		}
		if IsCanceledPeriodExpired(true, ptrTime(jan25), ptrTime(jan25), jan25.Add(-time.Second)) {
			t.Fatal("canceled-at-period-end subscription must remain active before period end")
		}
		if !IsCanceledPeriodExpired(true, ptrTime(jan25), nil, jan25) {
			t.Fatal("expected expired at exact current_period_end")
		}
		if !IsCanceledPeriodExpired(true, nil, ptrTime(jan25), jan25.Add(time.Minute)) {
			t.Fatal("expected expired past stored billing period end")
		}
		if IsCanceledPeriodExpired(true, nil, nil, feb25) {
			t.Fatal("cannot expire when both period ends are missing")
		}
	})

	t.Run("uncanceling same cycle preserves balance and returning after expired canceled cycle grants fresh", func(t *testing.T) {
		uncanceled := EvaluateBillingGrant(BillingCreditState{
			Remaining:   4,
			Limit:       10,
			ResetMonth:  "2026-12",
			NextResetAt: ptrTime(jan25),
			PeriodEnd:   ptrTime(jan25),
			CycleAnchor: ptrTime(jan25),
		}, BillingGrantInput{
			SameSubscription: true,
			EventPeriodEnd:   ptrTime(jan25),
			MonthlyCredits:   10,
			Now:              jan25.Add(-5 * 24 * time.Hour),
		})
		if uncanceled.Remaining != 4 || !uncanceled.NextResetAt.Equal(jan25) {
			t.Fatalf("uncancel in same period should preserve credits: %+v", uncanceled)
		}

		returnedAfterExpiry := EvaluateBillingGrant(BillingCreditState{
			Remaining:   0,
			Suspended:   ptrInt(0),
			Limit:       10,
			ResetMonth:  "2026-12",
			NextResetAt: ptrTime(jan25),
			PeriodEnd:   ptrTime(jan25),
			CycleAnchor: ptrTime(jan25),
		}, BillingGrantInput{
			SameSubscription: false,
			EventPeriodEnd:   ptrTime(time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)),
			MonthlyCredits:   10,
			Now:              time.Date(2027, 2, 10, 12, 0, 0, 0, time.UTC),
		})
		if returnedAfterExpiry.Remaining != 10 || !returnedAfterExpiry.NextResetAt.Equal(time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC)) {
			t.Fatalf("new subscription after expired canceled cycle should grant fresh credits: %+v", returnedAfterExpiry)
		}
	})
}
