package vault

import (
	"errors"
	"testing"

	"obsignet/internal/placement"
)

// The Owner tests an account's speed, the Storage Backend's too, and Status
// has the result (#615).
func TestSpeedTests(t *testing.T) {
	v := newVault(t)
	withTwoAccounts(t, v)()
	o := v.browser(t)
	test := func(b browser, account string) error {
		return b.call(t, "POST", "/accounts/"+account+"/speed-test", nil, func(r Request) ([]byte, error) { return v.TestSpeed(r, account) }, nil)
	}
	if err := test(o, "nowhere"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown account = %v", err)
	}
	id := shareWith(t, v, "Album", "guest@example.com")
	g := v.browserAs(t, "guest@example.com")
	g.in = id
	if err := test(g, "ja"); !errors.Is(err, ErrForbidden) {
		t.Errorf("a Guest's test = %v", err)
	}
	for _, account := range []string{"ja", placement.Overflow} {
		if err := test(o, account); err != nil {
			t.Fatal(err)
		}
		eventually(t, "a result", func() bool {
			got := v.Status().SpeedTests[account]
			return !got.Running && got.Err == "" && got.Rate.Up > 0 && got.Rate.Down > 0
		})
	}
	if v.Status().Speeds["ja"].Up == 0 {
		t.Error("the transfers themselves weren't measured")
	}
}
