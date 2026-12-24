package size

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestParse(t *testing.T) {
	ok := map[string]int64{
		"2T":     2 << 40,
		"2TB":    2 << 40,
		"2TiB":   2 << 40,
		"2t":     2 << 40,
		"1.5G":   3 << 29,
		"500":    500,
		"500B":   500,
		"0":      0,
		"10 GiB": 10 << 30,
	}
	for in, want := range ok {
		if got, err := Parse(in); err != nil || got != want {
			t.Errorf("Parse(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "2X", "T", "-1G", "1TT", "1T,quota=2", "99999E"} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q): expected error", in)
		}
	}
}

func TestFormat(t *testing.T) {
	tests := map[int64]string{
		512:           "512 B",
		1 << 30:       "1 GiB",
		3 << 29:       "1.5 GiB",
		30 << 40:      "30 TiB",
		1<<40 + 1<<30: "1.0 TiB",
		2 << 50:       "2 PiB",
	}
	for in, want := range tests {
		if got := Format(in); got != want {
			t.Errorf("Format(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestValueYAML(t *testing.T) {
	var in struct{ Max Value }
	if err := yaml.Unmarshal([]byte("max: 30TB\n"), &in); err != nil || in.Max != 30<<40 {
		t.Fatalf("unmarshal: %v %v", in.Max, err)
	}
	out, err := yaml.Marshal(in)
	if err != nil || string(out) != "max: 30TiB\n" {
		t.Fatalf("marshal: %q %v", out, err)
	}
}
