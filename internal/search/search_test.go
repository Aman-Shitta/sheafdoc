package search

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

var items = []Item{
	{Text: "Sick leave: 12 days per year", Vector: []float32{1, 0, 0}},
	{Text: "Unused earned leave may be encashed in March", Vector: []float32{0, 1, 0}},
	{Text: "On resignation the final settlement is paid", Vector: []float32{0, 0, 1}},
}

func TestKeywordsOnly(t *testing.T) {
	got := Rank(items, "encashed", nil, 5)
	if len(got) != 1 || got[0].Item != 1 {
		t.Fatalf("%v", got)
	}
	if got := Rank(items, "xylophone", nil, 5); len(got) != 0 {
		t.Fatalf("a query with no matching word found %v", got)
	}
}

func TestMeaningFindsWhatKeywordsCannot(t *testing.T) {
	got := Rank(items, "what happens if I quit", []float32{0.1, 0.1, 0.9}, 5)
	if len(got) == 0 || got[0].Item != 2 {
		t.Fatalf("%v", got)
	}
}

func TestAgreementWins(t *testing.T) {
	got := Rank(items, "sick leave", []float32{0.9, 0.3, 0}, 5)
	if len(got) < 2 || got[0].Item != 0 {
		t.Fatalf("%v", got)
	}
}

func TestLimitAndMismatchedVectors(t *testing.T) {
	if got := Rank(items, "leave", []float32{1, 0}, 1); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	if got := Rank(nil, "leave", nil, 5); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestCommonWordsDoNotMatch(t *testing.T) {
	if got := Rank(items, "what is the", nil, 5); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

func TestNonLatinText(t *testing.T) {
	got := Rank([]Item{{Text: "बीमारी की छुट्टी 12 दिन"}, {Text: "travel policy"}}, "छुट्टी", nil, 5)
	if len(got) != 1 || got[0].Item != 0 {
		t.Fatalf("%v", got)
	}
}

func TestEmbedderKeepsOrderAcrossBatches(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Input []string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		data := []map[string]any{}
		for i := len(in.Input) - 1; i >= 0; i-- { // replies may come in any order
			data = append(data, map[string]any{"index": i, "embedding": []float32{float32(len(in.Input[i]))}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer s.Close()
	texts := make([]string, 37)
	for i := range texts {
		texts[i] = string(make([]byte, i+1))
	}
	got, err := NewEmbedder(s.URL, "", "m").Embed(context.Background(), texts)
	if err != nil || len(got) != 37 {
		t.Fatalf("%d %v", len(got), err)
	}
	for i, v := range got {
		if v[0] != float32(i+1) {
			t.Fatalf("vector %d belongs to text %v", i, v[0])
		}
	}
}
