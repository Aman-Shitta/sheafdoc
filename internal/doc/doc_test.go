package doc

import (
	"reflect"
	"testing"
)

func TestSelectPages(t *testing.T) {
	got, err := SelectPages("2-3,0,2", 5, 0)
	if err != nil || !reflect.DeepEqual(got, []int{2, 3, 0}) {
		t.Fatal(got, err)
	}
	if got, _ := SelectPages("", 5, 2); !reflect.DeepEqual(got, []int{0, 1}) {
		t.Fatal(got)
	}
	for _, bad := range []string{"9", "3-1", "x", "-1"} {
		if _, err := SelectPages(bad, 5, 0); err == nil {
			t.Error("accepted", bad)
		}
	}
}
