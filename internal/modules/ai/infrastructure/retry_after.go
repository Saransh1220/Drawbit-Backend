package infrastructure

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
)

func parseBoundedRetryAfter(value string) time.Duration {
	v := strings.TrimSpace(value)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		if secs > domain.MaxRetryAfterSeconds {
			secs = domain.MaxRetryAfterSeconds
		}
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(v); err == nil {
		d := time.Until(when)
		if d <= 0 {
			return 0
		}
		maxD := time.Duration(domain.MaxRetryAfterSeconds) * time.Second
		if d > maxD {
			return maxD
		}
		return d
	}
	return 0
}
