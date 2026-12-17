// Package search ranks chunks against a query, by keywords and by meaning.
package search

import (
	"math"
	"slices"
	"sort"
	"strings"
	"unicode"
)

// Item is something that can be found: its text, and its embedding if it has one.
type Item struct {
	Text   string
	Vector []float32
}

type Hit struct {
	Item  int     // index into the items searched
	Score float64 // for ordering only; not comparable between queries
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
}

// stopwords are left out of queries: in a question they match almost any passage.
var stopwords = func() map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields("a an the i me my we our you your it its is am are was were be been do does did can could will would should if of in on at to for from by with and or not no what when where which who how this that these those there have has had get") {
		out[w] = true
	}
	return out
}()

// keyword ranks items by BM25. Items sharing no word with the query are left out.
func keyword(items []Item, query string) []int {
	const k1, b = 1.2, 0.75
	terms := slices.DeleteFunc(words(query), func(w string) bool { return stopwords[w] })
	slices.Sort(terms)
	terms = slices.Compact(terms)
	counts := make([]map[string]int, len(items))
	lengths := make([]int, len(items))
	df := map[string]int{}
	total := 0
	for i, it := range items {
		counts[i] = map[string]int{}
		w := words(it.Text)
		lengths[i], total = len(w), total+len(w)
		for _, x := range w {
			if counts[i][x] == 0 {
				df[x]++
			}
			counts[i][x]++
		}
	}
	if total == 0 {
		return nil
	}
	avg := float64(total) / float64(len(items))
	scores := make([]float64, len(items))
	out := []int{}
	for i := range items {
		for _, t := range terms {
			tf := float64(counts[i][t])
			if tf == 0 {
				continue
			}
			idf := math.Log(1 + (float64(len(items)-df[t])+0.5)/(float64(df[t])+0.5))
			scores[i] += idf * tf * (k1 + 1) / (tf + k1*(1-b+b*float64(lengths[i])/avg))
		}
		if scores[i] > 0 {
			out = append(out, i)
		}
	}
	sort.SliceStable(out, func(x, y int) bool { return scores[out[x]] > scores[out[y]] })
	return out
}

// semantic ranks the items that have a vector by cosine similarity to query.
func semantic(items []Item, query []float32) []int {
	out := []int{}
	scores := make([]float64, len(items))
	for i, it := range items {
		if len(query) == 0 || len(it.Vector) != len(query) {
			continue
		}
		var dot, a, b float64
		for j, v := range it.Vector {
			dot += float64(v) * float64(query[j])
			a += float64(v) * float64(v)
			b += float64(query[j]) * float64(query[j])
		}
		if a > 0 && b > 0 {
			scores[i] = dot / math.Sqrt(a*b)
			out = append(out, i)
		}
	}
	sort.SliceStable(out, func(x, y int) bool { return scores[out[x]] > scores[out[y]] })
	return out
}

// Rank returns the best items for a query. With a query vector it fuses the keyword
// and semantic rankings (reciprocal rank fusion); without one it is keywords only.
func Rank(items []Item, query string, vector []float32, limit int) []Hit {
	const k, depth = 60, 100
	scores := map[int]float64{}
	for _, list := range [][]int{keyword(items, query), semantic(items, vector)} {
		for rank, i := range list[:min(len(list), depth)] {
			scores[i] += 1 / float64(k+rank+1)
		}
	}
	out := make([]Hit, 0, len(scores))
	for i, s := range scores {
		out = append(out, Hit{i, s})
	}
	sort.Slice(out, func(x, y int) bool {
		if out[x].Score != out[y].Score {
			return out[x].Score > out[y].Score
		}
		return out[x].Item < out[y].Item
	})
	return out[:min(len(out), limit)]
}
