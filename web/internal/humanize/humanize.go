// Package humanize formats numbers for people to read.
package humanize

import (
	"strconv"
	"strings"
)

// Count adds thousands separators: 12345 -> "12,345".
func Count(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// Hours renders a play time in whole hours, truncated rather than rounded so a time is never
// overstated: 59 minutes is "0h", 1,439 is "23h", 3,120 is "52h".
func Hours(minutes int) string {
	return Count(int64(minutes/60)) + "h"
}
