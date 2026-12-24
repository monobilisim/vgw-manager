// Package size parses and formats byte sizes the way ZFS does: every unit
// is binary, so "2T", "2TB" and "2TiB" are all 2 TiB.
package size

import (
	"fmt"
	"strconv"
	"strings"
)

var shifts = map[byte]uint{'K': 10, 'M': 20, 'G': 30, 'T': 40, 'P': 50, 'E': 60}

// Parse reads a size such as "500G", "1.5TiB", "2TB" or "1024" (bytes).
func Parse(s string) (int64, error) {
	s = strings.TrimSpace(s)
	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.') {
		i++
	}
	n, err := strconv.ParseFloat(s[:i], 64)
	if i == 0 || err != nil {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	unit := strings.ToUpper(strings.TrimSpace(s[i:]))
	var shift uint
	switch {
	case unit == "" || unit == "B":
	case len(unit) >= 1 && shifts[unit[0]] > 0 && (len(unit) == 1 || unit[1:] == "B" || unit[1:] == "IB"):
		shift = shifts[unit[0]]
	default:
		return 0, fmt.Errorf("invalid size unit in %q", s)
	}
	v := n * float64(int64(1)<<shift)
	if v >= 1<<63 {
		return 0, fmt.Errorf("size %q is too large", s)
	}
	return int64(v), nil
}

// Format prints a size in binary units, e.g. "1.5 TiB".
func Format(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit && exp < 4; n /= unit {
		div *= unit
		exp++
	}
	v := float64(b) / float64(div)
	suffix := []string{"KiB", "MiB", "GiB", "TiB", "PiB"}[exp]
	if v == float64(int64(v)) {
		return fmt.Sprintf("%d %s", int64(v), suffix)
	}
	return fmt.Sprintf("%.1f %s", v, suffix)
}

// ZFS prints a size exactly like "zfs list" without -p: "1T", "20.9G", "1003G".
func ZFS(b int64) string {
	units := "KMGTPE"
	n, i := b, 0
	for n >= 1024 && i < len(units) {
		n /= 1024
		i++
	}
	if i == 0 {
		return strconv.FormatInt(b, 10)
	}
	u := string(units[i-1])
	if b&(int64(1)<<(10*i)-1) == 0 {
		return strconv.FormatInt(n, 10) + u
	}
	v := float64(b) / float64(int64(1)<<(10*i))
	var out string
	for prec := 2; prec >= 0; prec-- {
		if out = strconv.FormatFloat(v, 'f', prec, 64) + u; len(out) <= 5 {
			break
		}
	}
	return out
}

// Short prints a size the way zfs list does: "1.6T", "412G".
func Short(b int64) string {
	s := strings.TrimSuffix(strings.TrimSuffix(Format(b), "iB"), " B")
	return strings.ReplaceAll(s, " ", "")
}

// Value is a size that reads from and writes to YAML as a human string.
type Value int64

func (v Value) MarshalYAML() (any, error) {
	if v == 0 {
		return "", nil
	}
	return strings.ReplaceAll(Format(int64(v)), " ", ""), nil
}

func (v *Value) UnmarshalYAML(unmarshal func(any) error) error {
	var s string
	if err := unmarshal(&s); err != nil {
		return err
	}
	if s == "" {
		*v = 0
		return nil
	}
	n, err := Parse(s)
	*v = Value(n)
	return err
}
