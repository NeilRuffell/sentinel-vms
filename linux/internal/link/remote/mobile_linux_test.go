package remote

import "testing"

func TestMobileUplink(t *testing.T) {
	for _, c := range []struct {
		kind, id, metered string
		approved          bool
	}{
		{"wifi", "known", "no", true}, {"ethernet", "known", "no", true},
		{"wifi", "known", "yes", false}, {"wifi", "known", "unknown", false}, {"wifi", "known", "no (guessed)", false}, {"wifi", "other", "no", false}, {"vpn", "known", "no", false}, {"gsm", "known", "no", false},
	} {
		if got := allowedUplink(c.kind, c.id, c.metered, []string{"known"}); got != c.approved {
			t.Errorf("%v got %t", c, got)
		}
	}
}
