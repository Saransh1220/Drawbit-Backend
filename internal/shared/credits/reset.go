package credits

import "time"

const (
	// SamePeriodTolerance absorbs provider webhook timestamp jitter, timezone skew,
	// and a lazy rollover running slightly before a delayed renewal webhook.
	// Real trials/billing cycles are always longer than 48 hours.
	SamePeriodTolerance = 48 * time.Hour

	// MonthlyCycleThreshold treats billing periods up to 35 days as a single monthly
	// grant cycle; longer periods (e.g., annual plans) step monthly from the anchor.
	MonthlyCycleThreshold = 35 * 24 * time.Hour
)

// NextMonthlyResetAt returns the start of the next UTC calendar month (fallback
// for legacy or manually granted Plus accounts without a billing cycle anchor).
func NextMonthlyResetAt(now time.Time) time.Time {
	u := now.UTC()
	return time.Date(u.Year(), u.Month()+1, 1, 0, 0, 0, 0, time.UTC)
}

// AddMonthsClamped adds months to anchor in UTC while clamping the day-of-month to
// the target month's last valid day (so Jan 31 + 1 month = Feb 28/29, not Mar 3).
func AddMonthsClamped(anchor time.Time, months int) time.Time {
	u := anchor.UTC()
	totalMonths := u.Year()*12 + int(u.Month()-1) + months
	targetYear := totalMonths / 12
	targetMonthIndex := totalMonths % 12
	if targetMonthIndex < 0 {
		targetMonthIndex += 12
		targetYear--
	}
	targetMonth := time.Month(targetMonthIndex + 1)
	daysInMonth := time.Date(targetYear, targetMonth+1, 0, 0, 0, 0, 0, time.UTC).Day()
	day := u.Day()
	if day > daysInMonth {
		day = daysInMonth
	}
	return time.Date(targetYear, targetMonth, day, u.Hour(), u.Minute(), u.Second(), u.Nanosecond(), time.UTC)
}

// AdvanceAnchorAfter steps anchor forward in UTC month increments (without day drift)
// until the resulting instant is strictly after now.
func AdvanceAnchorAfter(anchor, now time.Time) time.Time {
	a := anchor.UTC()
	n := now.UTC()
	if a.After(n) {
		return a
	}
	// Estimate month offset so multi-year gaps converge in O(1) iterations.
	months := (n.Year()-a.Year())*12 + int(n.Month()-a.Month())
	if months < 0 {
		months = 0
	}
	candidate := AddMonthsClamped(a, months)
	for !candidate.After(n) {
		months++
		candidate = AddMonthsClamped(a, months)
	}
	return candidate
}

// FirstResetForPeriod computes the next monthly credit reset instant for a provider
// billing period end. For monthly/trial periods (<= 35 days) it uses periodEnd directly.
// For longer periods (e.g., annual plans) it steps monthly from anchor without exceeding periodEnd.
func FirstResetForPeriod(periodEnd, anchor, now time.Time) time.Time {
	p := periodEnd.UTC()
	n := now.UTC()
	if p.Sub(n) <= MonthlyCycleThreshold {
		return p
	}
	base := anchor.UTC()
	if base.IsZero() {
		base = n
	}
	candidate := AdvanceAnchorAfter(base, n)
	if candidate.After(p) {
		return p
	}
	return candidate
}

// DisplayResetAt returns the UTC timestamp when the user's credits will next reset,
// or nil when no automatic reset will occur (e.g., cancelAtPeriodEnd is true).
func DisplayResetAt(nextResetAt, cycleAnchor *time.Time, cancelAtPeriodEnd bool, now time.Time) *time.Time {
	if cancelAtPeriodEnd {
		return nil
	}
	n := now.UTC()
	if nextResetAt != nil && !nextResetAt.IsZero() {
		target := nextResetAt.UTC()
		if !target.After(n) {
			anchor := target
			if cycleAnchor != nil && !cycleAnchor.IsZero() {
				anchor = cycleAnchor.UTC()
			}
			target = AdvanceAnchorAfter(anchor, n)
		}
		return &target
	}
	fallback := NextMonthlyResetAt(n)
	return &fallback
}

// BillingCreditState captures a user's persisted credit rollover state.
type BillingCreditState struct {
	Remaining   int
	Limit       int
	ResetMonth  string
	NextResetAt *time.Time
	PeriodEnd   *time.Time
	CycleAnchor *time.Time
	Suspended   *int
}

// BillingGrantInput carries provider event facts used to evaluate a Plus credit update.
type BillingGrantInput struct {
	SameSubscription bool
	EventPeriodEnd   *time.Time
	MonthlyCredits   int
	Now              time.Time
}

// EvaluateBillingGrant computes the next credit balance and cycle metadata when a
// billing webhook or checkout sync grants/maintains active Plus access.
// It guarantees:
//   - Duplicate, jittered, pause/unpause, and same-period events preserve remaining credits.
//   - Cancel-and-resubscribe with a new subscription inside an unexpired cycle preserves
//     suspended credits instead of letting users farm fresh credits.
//   - Genuine renewals advancing periodEnd by more than SamePeriodTolerance grant full credits.
//   - Legacy/migrated rows with no PeriodEnd fall back safely to UTC calendar-month dedup.
//   - Past or missing provider periodEnd values never poison ai_credits_next_reset_at.
func EvaluateBillingGrant(state BillingCreditState, input BillingGrantInput) BillingCreditState {
	now := input.Now.UTC()
	nowMonth := now.Format("2006-01")
	limit := input.MonthlyCredits

	preservedBalance := func() int {
		bal := state.Remaining
		if state.Suspended != nil {
			bal = *state.Suspended
		}
		return max(0, min(bal, limit))
	}

	var validPeriodEnd *time.Time
	if input.EventPeriodEnd != nil && input.EventPeriodEnd.UTC().After(now) {
		p := input.EventPeriodEnd.UTC().Truncate(time.Microsecond)
		validPeriodEnd = &p
	}

	next := BillingCreditState{
		Limit:       limit,
		ResetMonth:  nowMonth,
		NextResetAt: copyTimePtr(state.NextResetAt),
		PeriodEnd:   copyTimePtr(state.PeriodEnd),
		CycleAnchor: copyTimePtr(state.CycleAnchor),
		Suspended:   nil,
	}

	if state.PeriodEnd != nil && !state.PeriodEnd.IsZero() {
		storedPeriodEnd := state.PeriodEnd.UTC()
		storedCycleExpired := state.NextResetAt != nil && !now.Before(state.NextResetAt.UTC())
		periodAdvanced := validPeriodEnd != nil && validPeriodEnd.After(storedPeriodEnd.Add(SamePeriodTolerance))

		if periodAdvanced && (input.SameSubscription || storedCycleExpired) {
			anchor := now
			if validPeriodEnd.Sub(now) <= MonthlyCycleThreshold {
				anchor = *validPeriodEnd
			}
			resetAt := FirstResetForPeriod(*validPeriodEnd, anchor, now)
			next.Remaining = limit
			next.PeriodEnd = copyTimePtr(validPeriodEnd)
			next.NextResetAt = &resetAt
			next.CycleAnchor = &anchor
			return next
		}

		// Same period, jittered duplicate, paused->unpaused, nil periodEnd, or
		// cancel+resubscribe inside an unexpired cycle: keep existing balance & dates.
		if !input.SameSubscription && storedCycleExpired {
			// Returning after the prior cycle already expired (even if provider omitted periodEnd).
			next.Remaining = limit
			if validPeriodEnd != nil {
				anchor := now
				if validPeriodEnd.Sub(now) <= MonthlyCycleThreshold {
					anchor = *validPeriodEnd
				}
				resetAt := FirstResetForPeriod(*validPeriodEnd, anchor, now)
				next.PeriodEnd = copyTimePtr(validPeriodEnd)
				next.NextResetAt = &resetAt
				next.CycleAnchor = &anchor
			} else {
				next.PeriodEnd = nil
				next.NextResetAt = nil
				next.CycleAnchor = nil
			}
			return next
		}

		next.Remaining = preservedBalance()
		return next
	}

	// No stored billing period end yet (brand-new subscription or migrated legacy row).
	if state.ResetMonth == nowMonth {
		next.Remaining = preservedBalance()
	} else {
		next.Remaining = limit
	}
	if validPeriodEnd != nil {
		anchor := now
		if validPeriodEnd.Sub(now) <= MonthlyCycleThreshold {
			anchor = *validPeriodEnd
		}
		resetAt := FirstResetForPeriod(*validPeriodEnd, anchor, now)
		next.PeriodEnd = copyTimePtr(validPeriodEnd)
		next.NextResetAt = &resetAt
		next.CycleAnchor = &anchor
	}
	return next
}

// LazyRolloverState captures the subset of columns inspected during AI admission.
type LazyRolloverState struct {
	Remaining         int
	Limit             int
	ResetMonth        string
	NextResetAt       *time.Time
	PeriodEnd         *time.Time
	CycleAnchor       *time.Time
	CancelAtPeriodEnd bool
}

// IsCanceledPeriodExpired reports whether a subscription marked cancel_at_period_end
// has already reached or passed its paid period end (even if the final cancellation
// webhook from the provider is delayed).
func IsCanceledPeriodExpired(cancelAtPeriodEnd bool, currentPeriodEnd, storedPeriodEnd *time.Time, now time.Time) bool {
	if !cancelAtPeriodEnd {
		return false
	}
	n := now.UTC()
	if currentPeriodEnd != nil && !currentPeriodEnd.IsZero() && !n.Before(currentPeriodEnd.UTC()) {
		return true
	}
	if storedPeriodEnd != nil && !storedPeriodEnd.IsZero() && !n.Before(storedPeriodEnd.UTC()) {
		return true
	}
	return false
}

// EvaluateLazyRollover decides whether an active Plus user should receive a lazy
// credit rollover at AI admission time. It returns the updated state and whether DB
// columns should be persisted. Scheduled cancellations never receive lazy rollovers.
func EvaluateLazyRollover(state LazyRolloverState, monthlyCredits int, now time.Time) (LazyRolloverState, bool) {
	u := now.UTC()
	nowMonth := u.Format("2006-01")
	out := LazyRolloverState{
		Remaining:         state.Remaining,
		Limit:             state.Limit,
		ResetMonth:        state.ResetMonth,
		NextResetAt:       copyTimePtr(state.NextResetAt),
		PeriodEnd:         copyTimePtr(state.PeriodEnd),
		CycleAnchor:       copyTimePtr(state.CycleAnchor),
		CancelAtPeriodEnd: state.CancelAtPeriodEnd,
	}

	if state.CancelAtPeriodEnd {
		if out.Limit == 0 && monthlyCredits > 0 {
			out.Limit = monthlyCredits
		}
		return out, false
	}

	if state.NextResetAt != nil && !state.NextResetAt.IsZero() {
		nextReset := state.NextResetAt.UTC()
		if !u.Before(nextReset) {
			anchor := nextReset
			if state.CycleAnchor != nil && !state.CycleAnchor.IsZero() {
				anchor = state.CycleAnchor.UTC()
			}
			advanced := AdvanceAnchorAfter(anchor, u)
			out.Remaining = monthlyCredits
			out.Limit = monthlyCredits
			out.ResetMonth = nowMonth
			out.NextResetAt = &advanced
			if out.CycleAnchor == nil || out.CycleAnchor.IsZero() {
				out.CycleAnchor = &anchor
			}
			// Advance PeriodEnd only if it doesn't exceed a longer (e.g. annual) stored period end,
			// preventing a delayed renewal webhook from double-granting credits.
			if out.PeriodEnd == nil || advanced.After(out.PeriodEnd.UTC()) {
				p := advanced
				out.PeriodEnd = &p
			}
			return out, true
		}
		if out.Limit == 0 && monthlyCredits > 0 {
			out.Limit = monthlyCredits
		}
		return out, false
	}

	// Legacy / manual fallback: UTC calendar month rollover.
	if state.ResetMonth != nowMonth {
		out.Remaining = monthlyCredits
		out.Limit = monthlyCredits
		out.ResetMonth = nowMonth
		return out, true
	}
	if out.Limit == 0 && monthlyCredits > 0 {
		out.Limit = monthlyCredits
	}
	return out, false
}

func copyTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
