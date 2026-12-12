package jobs

import (
	"slices"
	"testing"

	"paperlane/internal/store"
)

func TestRetryLimits(t *testing.T) {
	for _, c := range []struct {
		tried, most int
		want        []int
	}{{12000, 27768, []int{24000, 27768}}, {12000, 100000, []int{24000, 48000, 96000, 100000}}, {27768, 27768, []int{27768}}} {
		if got := retryLimits(c.tried, c.most); !slices.Equal(got, c.want) {
			t.Errorf("retryLimits(%d, %d) = %v, want %v", c.tried, c.most, got, c.want)
		}
	}
}

func TestSettledPages(t *testing.T) {
	ok := store.Page{}
	tooLong := store.Page{Status: "failed", Tried: 24000}
	serverDown := store.Page{Status: "failed"}
	for _, c := range []struct {
		name  string
		page  store.Page
		retry bool
		want  bool
	}{{"read page", ok, false, true}, {"read page during retry", ok, true, true}, {"too long", tooLong, false, true},
		{"too long during retry", tooLong, true, false}, {"server failed", serverDown, false, false}} {
		if got := settled(c.page, c.retry); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
