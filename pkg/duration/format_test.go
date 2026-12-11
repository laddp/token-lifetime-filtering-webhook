package duration_test

import (
	"math"
	"testing"

	"github.com/pladd/token-lifetime-filtering-webhook/pkg/duration"
)

func TestFormat(t *testing.T) {
	for _, tt := range []struct {
		seconds int64
		want    string
	}{
		{0, "0s"},
		{-1, "-1s"},
		{math.MinInt64, "-9223372036854775808s"},
		{59, "59s"},
		{60, "1m"},
		{3600, "1h"},
		{86400, "1d"},
		{604800, "1w"},
		{31536000, "1y"},
		{63072000, "2y"},
		{90061, "1d1h1m1s"},
		{32140800, "1y1w"},
	} {
		if got := duration.Format(tt.seconds); got != tt.want {
			t.Errorf("Format(%d) = %q, want %q", tt.seconds, got, tt.want)
		}
	}
	for _, seconds := range []int64{1, 59, 60, 90061, 63072000, math.MaxInt64} {
		got, err := duration.Parse(duration.Format(seconds))
		if err != nil || got != seconds {
			t.Errorf("round trip %d: got %d, error %v", seconds, got, err)
		}
	}
}
