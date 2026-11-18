// Package redact scrubs PII and secrets from row data before it leaves the
// process. It is a best-effort second line of defence: explicitly masked
// columns are the primary control.
package redact

import (
	"sort"
	"strconv"
	"strings"
)

// Typed placeholders, so the model can still reason about the shape of data.
const (
	MaskedValue = "[MASKED]" // value of an explicitly masked column
	Email       = "[EMAIL]"
	Phone       = "[PHONE]"
	Card        = "[CARD]"
	Secret      = "[SECRET]"
)

// String scrubs one value and reports whether anything was replaced.
func String(s string) (string, bool) {
	orig := s
	lower := strings.ToLower(s)
	for _, p := range secretPatterns {
		if !containsAny(lower, p.needles) {
			continue
		}
		if p.keepPrefix {
			s = p.re.ReplaceAllString(s, "${1}"+Secret)
		} else {
			s = p.re.ReplaceAllLiteralString(s, Secret)
		}
	}
	s = emails(s)
	s = numbers(s)
	return s, s != orig
}

// Rows scrubs every string cell of rows in place, replaces integer cells
// that are card numbers with Card, and returns the sorted, de-duplicated
// names of the columns in which at least one value was masked (equal to
// MaskedValue) or scrubbed. With scrub false only masked values are reported
// and nothing is changed. The result is never nil.
func Rows(columns []string, rows [][]any, scrub bool) []string {
	hit := make([]bool, len(columns))
	for _, row := range rows {
		for i, v := range row {
			if i >= len(columns) {
				continue
			}
			if n, ok := v.(int64); ok {
				if scrub && n > 0 && isCard(strconv.FormatInt(n, 10)) {
					row[i] = Card
					hit[i] = true
				}
				continue
			}
			s, ok := v.(string)
			if !ok {
				continue
			}
			if s == MaskedValue {
				hit[i] = true
				continue
			}
			if !scrub {
				continue
			}
			if out, changed := String(s); changed {
				row[i] = out
				hit[i] = true
			}
		}
	}
	fields := []string{}
	for i, h := range hit {
		if h {
			fields = append(fields, columns[i])
		}
	}
	sort.Strings(fields)
	return fields
}

// emails replaces every email address in s with Email.
func emails(s string) string {
	if strings.IndexByte(s, '@') < 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); i++ {
		if s[i] != '@' {
			continue
		}
		l := i
		for l > last && isLocalChar(s[l-1]) {
			l--
		}
		r := i + 1
		for r < len(s) && isDomainChar(s[r]) {
			r++
		}
		for r > i+1 && (s[r-1] == '.' || s[r-1] == '-') {
			r--
		}
		if l == i || !validDomain(s[i+1:r]) {
			continue
		}
		b.WriteString(s[last:l])
		b.WriteString(Email)
		last = r
		i = r - 1
	}
	if b.Len() == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func isLocalChar(c byte) bool {
	return isAlnum(c) || strings.IndexByte("._%+-", c) >= 0
}

func isDomainChar(c byte) bool { return isAlnum(c) || c == '.' || c == '-' }

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// validDomain: dot-separated non-empty labels, the last one at least two letters.
func validDomain(d string) bool {
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if l == "" {
			return false
		}
	}
	tld := labels[len(labels)-1]
	if len(tld) < 2 {
		return false
	}
	for i := 0; i < len(tld); i++ {
		if !(tld[i] >= 'a' && tld[i] <= 'z' || tld[i] >= 'A' && tld[i] <= 'Z') {
			return false
		}
	}
	return true
}

// numbers replaces card and phone numbers. It finds runs of numberChars
// holding at least 7 digits and runs the patterns on each run plus one byte
// of context either side, which keeps \b at the edges exact.
func numbers(s string) string {
	var b strings.Builder
	last := 0
	for i := 0; i < len(s); {
		if strings.IndexByte(numberChars, s[i]) < 0 {
			i++
			continue
		}
		j, digits := i, 0
		for j < len(s) && strings.IndexByte(numberChars, s[j]) >= 0 {
			if s[j] >= '0' && s[j] <= '9' {
				digits++
			}
			j++
		}
		if digits >= 7 {
			lo, hi := max(i-1, last), min(j+1, len(s))
			win := s[lo:hi]
			if out := scrubNumbers(win, digits); out != win {
				b.WriteString(s[last:lo])
				b.WriteString(out)
				last = hi
			}
		}
		i = j
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// scrubNumbers runs the card and phone patterns on a window holding the
// given number of digits, skipping patterns that cannot match it.
func scrubNumbers(s string, digits int) string {
	if digits >= 13 {
		s = cardPattern.ReplaceAllStringFunc(s, func(m string) string {
			if isCard(digitsOnly(m)) {
				return Card
			}
			return m
		})
	}
	if strings.IndexByte(s, '+') >= 0 {
		s = intlPhonePattern.ReplaceAllLiteralString(s, Phone)
	}
	if digits >= 10 && strings.ContainsAny(s, "-. ()") {
		s = usPhonePattern.ReplaceAllLiteralString(s, Phone)
	}
	return s
}

// isCard reports whether digits look like a payment card number: 13-19
// digits, a first digit in the card-brand range 2-6 (Mastercard 2/5, Amex
// and Diners 3, Visa 4, Discover and UnionPay 6), and a valid Luhn check.
// The first-digit rule keeps millisecond Unix timestamps (which start with
// 1) and most ids from being taken for cards.
func isCard(digits string) bool {
	return len(digits) >= 13 && len(digits) <= 19 && digits[0] >= '2' && digits[0] <= '6' && luhn(digits)
}

func containsAny(s string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

func digitsOnly(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// luhn reports whether the digit string passes the Luhn checksum.
func luhn(digits string) bool {
	if digits == "" {
		return false
	}
	sum, double := 0, false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}
