package duration_test

import (
	"math/big"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/pladd/token-lifetime-filtering-webhook/pkg/duration"
)

func FuzzParse(f *testing.F) {
	for _, input := range []string{"", "0s", "1h30m", " 1H 30M ", "1\u2003h", "1 0s", "1.5h", "-1h", "1x", "١h", "9223372036854775807s", "9223372036854775808s", "307445734561825861m", "9223372036854775807s1s"} {
		f.Add(input)
	}
	component := regexp.MustCompile(`([0-9]+)([smhdwy])`)
	multipliers := map[string]int64{"s": 1, "m": 60, "h": 3600, "d": 86400, "w": 604800, "y": 31536000}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 4096 {
			return
		}
		// An independent, arbitrary-precision model checks accepted values and
		// overflow, rather than only asserting that parsing does not panic.
		normalized := strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) {
				return -1
			}
			return unicode.ToLower(r)
		}, input)
		if normalized == "" {
			normalized = "1y"
		}
		matches := component.FindAllStringSubmatch(normalized, -1)
		var rebuilt strings.Builder
		want := new(big.Int)
		for _, match := range matches {
			rebuilt.WriteString(match[0])
			count, ok := new(big.Int).SetString(match[1], 10)
			if !ok {
				t.Fatal("invalid reference number")
			}
			want.Add(want, count.Mul(count, big.NewInt(multipliers[match[2]])))
		}
		valid := len(matches) > 0 && rebuilt.String() == normalized && want.IsInt64()
		got, err := duration.Parse(input)
		if (err == nil) != valid {
			t.Fatalf("Parse(%q) = %d, %v; model valid=%v", input, got, err, valid)
		}
		if !valid {
			return
		}
		if got != want.Int64() {
			t.Fatalf("Parse(%q) = %d, want %s", input, got, want)
		}
		roundTrip, err := duration.Parse(duration.Format(got))
		if err != nil || roundTrip != got {
			t.Fatalf("format/parse round trip %d -> %d: %v", got, roundTrip, err)
		}
	})
}
