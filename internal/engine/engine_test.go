package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func server(t *testing.T, chunks []string, finish string) *Engine {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for _, c := range chunks {
			b, _ := json.Marshal(c)
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%s}}]}\n\n", b)
		}
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":%q}]}\n\n", finish)
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"total_tokens\":42}}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(s.Close)
	return New(s.URL, "", "m", "chandra", "read", 100)
}

func TestStreamedPage(t *testing.T) {
	r, err := server(t, []string{"<p>Hel", "lo</p>"}, "stop").OCR(context.Background(), []byte("x"), 100)
	if err != nil || r.Text != "<p>Hello</p>" || r.Tokens != 42 || r.Truncated {
		t.Fatalf("%+v %v", r, err)
	}
	if r, _ := server(t, []string{"cut"}, "length").OCR(context.Background(), []byte("x"), 100); !r.Truncated || r.Looped {
		t.Fatalf("%+v", r)
	}
}

func TestLoopStopsEarly(t *testing.T) {
	row := "<tr><td>01/04</td><td>Service charge</td><td>5.00</td></tr>\n"
	var chunks []string
	for range 200 {
		chunks = append(chunks, row)
	}
	r, err := server(t, chunks, "length").OCR(context.Background(), []byte("x"), 100000)
	if err != nil || !r.Looped || len(r.Text) > 4000 {
		t.Fatalf("looped=%v length=%d err=%v", r.Looped, len(r.Text), err)
	}
}

// A statement legitimately repeats similar, and a few identical, rows.
func TestOrdinaryRowsAreNotALoop(t *testing.T) {
	var b strings.Builder
	for i := range 200 {
		fmt.Fprintf(&b, "<tr><td>%02d/04</td><td>Card payment</td><td>%d.00</td></tr>\n", i%28+1, i)
	}
	b.WriteString(strings.Repeat("<tr><td>30/04</td><td>Service charge</td><td>5.00</td></tr>\n", 8))
	if repeating(b.String()) {
		t.Fatal("ordinary rows taken for a loop")
	}
}
