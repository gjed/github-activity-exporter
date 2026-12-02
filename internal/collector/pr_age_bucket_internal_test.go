package collector

import (
	"testing"
	"time"
)

func TestAgeBucket_Boundaries(t *testing.T) {
	const day = 24 * time.Hour
	tests := []struct {
		age  time.Duration
		want string
	}{
		{0, "<1d"},
		{day - time.Second, "<1d"},
		{day, "1-7d"},
		{7*day - time.Second, "1-7d"},
		{7 * day, "7-30d"},
		{30*day - time.Second, "7-30d"},
		{30 * day, "30-90d"},
		{90*day - time.Second, "30-90d"},
		{90 * day, "90d+"},
		{5 * 365 * day, "90d+"},
		// A PR created in the future, from clock skew, is the youngest.
		{-time.Minute, "<1d"},
	}
	for _, tc := range tests {
		if got := ageBucket(tc.age); got != tc.want {
			t.Errorf("ageBucket(%v) = %q, want %q", tc.age, got, tc.want)
		}
	}
}
