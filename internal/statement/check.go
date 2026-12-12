package statement

// Report says whether a statement adds up.
type Report struct {
	State      string // balanced, mismatch, unverified or empty
	MoneyIn    int64
	MoneyOut   int64 // negative
	Computed   *int64
	Difference *int64 // printed closing minus computed
	Issues     map[string][]string
}

// breaks lists rows whose running balance does not follow from the one before,
// reading the rows in the given order.
func breaks(s Statement, order []int) (bad []int, compared int) {
	prev := s.Opening
	var pending int64
	for _, i := range order {
		r := s.Rows[i]
		if r.Amount == nil {
			prev, pending = nil, 0
		} else {
			pending += *r.Amount
		}
		if r.Balance == nil {
			continue
		}
		if prev != nil {
			compared++
			if *prev+pending != *r.Balance {
				bad = append(bad, i)
			}
		}
		prev, pending = r.Balance, 0
	}
	return
}

func Check(s Statement) Report {
	out := Report{Issues: map[string][]string{}}
	add := func(i int, msg string) { out.Issues[s.Rows[i].ID] = append(out.Issues[s.Rows[i].ID], msg) }
	unread := false
	forward, backward := make([]int, len(s.Rows)), make([]int, len(s.Rows))
	for i, r := range s.Rows {
		forward[i], backward[len(s.Rows)-1-i] = i, i
		switch {
		case r.Amount == nil:
			unread = true
			add(i, "Amount could not be read")
		case *r.Amount > 0:
			out.MoneyIn += *r.Amount
		default:
			out.MoneyOut += *r.Amount
		}
		if r.Guessed {
			add(i, "Check whether this is money in or out")
		}
	}
	// Some banks list the newest transaction first.
	bad, n := breaks(s, forward)
	if rbad, rn := breaks(s, backward); rn-len(rbad) > n-len(bad) {
		bad = rbad
	}
	for _, i := range bad {
		add(i, "Does not match the running balance")
	}
	switch {
	case len(s.Rows) == 0:
		out.State = "empty"
		return out
	case s.Opening == nil || s.Closing == nil:
		out.State = "unverified"
	}
	if s.Opening != nil {
		c := *s.Opening + out.MoneyIn + out.MoneyOut
		out.Computed = &c
		if s.Closing != nil {
			d := *s.Closing - c
			out.Difference = &d
		}
	}
	if out.State == "" {
		out.State = "balanced"
		if *out.Difference != 0 || unread || len(bad) > 0 {
			out.State = "mismatch"
		}
	}
	return out
}
