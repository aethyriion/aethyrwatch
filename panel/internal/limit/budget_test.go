package limit

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var b Budget
		r := Rate{Most: 2, Every: time.Minute}
		if b.Take(2, r) != 0 {
			t.Fatal("a new budget is not full")
		}
		wait := b.Take(1, r)
		if wait < 59*time.Second || wait > 61*time.Second {
			t.Fatal("the wait is", wait)
		}
		time.Sleep(wait)
		if b.Take(1, r) != 0 || b.Take(1, r) == 0 {
			t.Error("a minute gives one")
		}
		b.Give(1)
		if b.Take(1, r) != 0 {
			t.Error("what was given back is gone")
		}
		time.Sleep(time.Hour)
		if b.Take(2, r) != 0 || b.Take(1, r) == 0 {
			t.Error("an unused hour must give no more than the most")
		}
	})
}
