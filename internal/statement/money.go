package statement

import (
	"regexp"
	"strconv"
	"strings"
)

// Amounts are integer hundredths so that sums are exact.

var (
	plainNum    = regexp.MustCompile(`^(\d+|\d{1,3}(,\d{2,3})*,\d{3})(\.\d{1,2})?$|^\.\d{1,2}$`)
	europeanNum = regexp.MustCompile(`^(\d+|\d{1,3}(\.\d{3})+),\d{2}$`)
	// 5.624,95 as OCR sometimes reads it: the decimal comma taken for another dot.
	dottedNum = regexp.MustCompile(`^\d{1,3}(\.\d{3})+\.\d{2}$`)
	currency  = strings.NewReplacer("$", "", "€", "", "£", "", "₹", "", "¥", "", "USD", "", "INR", "", "EUR", "", "GBP", "", "Rs.", "", "Rs", "", "\u00a0", "", " ", "", "−", "-")
)

// Money is a parsed amount. Signed reports that the text itself said which way
// the money moved (a minus sign, brackets, +, CR or DR).
type Money struct {
	Cents  int64
	Signed bool
}

// ParseMoney reads one amount. It rejects anything it is not sure of.
func ParseMoney(s string) (Money, bool) {
	s = currency.Replace(strings.TrimSpace(s))
	neg, signed := false, false
	upper := strings.ToUpper(s)
	for _, suffix := range []string{"CR", "DR"} {
		if strings.HasSuffix(upper, suffix) {
			s, signed, neg = s[:len(s)-2], true, suffix == "DR"
			break
		}
	}
	if len(s) > 2 && s[0] == '(' && s[len(s)-1] == ')' {
		s, signed, neg = s[1:len(s)-1], true, true
	}
	switch {
	case strings.HasPrefix(s, "-"), strings.HasSuffix(s, "-"):
		s, signed, neg = strings.Trim(s, "-"), true, true
	case strings.HasPrefix(s, "+"):
		s, signed = s[1:], true
	}
	switch {
	case plainNum.MatchString(s):
		s = strings.ReplaceAll(s, ",", "")
	case europeanNum.MatchString(s):
		s = strings.Replace(strings.ReplaceAll(s, ".", ""), ",", ".", 1)
	case dottedNum.MatchString(s):
		last := strings.LastIndex(s, ".")
		s = strings.ReplaceAll(s[:last], ".", "") + s[last:]
	default:
		return Money{}, false
	}
	whole, frac, _ := strings.Cut(s, ".")
	if len(whole) > 13 {
		return Money{}, false
	}
	n, err := strconv.ParseInt(whole+(frac + "00")[:2], 10, 64)
	if err != nil {
		return Money{}, false
	}
	if neg {
		n = -n
	}
	return Money{n, signed}, true
}

// Format renders hundredths as "-1234.50".
func Format(c int64) string {
	sign := ""
	if c < 0 {
		sign, c = "-", -c
	}
	frac := strconv.FormatInt(100+c%100, 10)[1:]
	return sign + strconv.FormatInt(c/100, 10) + "." + frac
}
