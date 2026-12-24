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

func TestZFS(t *testing.T) {
	// pairs taken from "zfs list" and "zfs list -p" on a real pool
	for b, want := range map[int64]string{
		0:              "0",
		106496:         "104K",
		965712:         "943K",
		48985424:       "46.7M",
		174051952:      "166M",
		1073745728:     "1.00G",
		22400850640:    "20.9G",
		400315879120:   "373G",
		1077110777136:  "1003G",
		1099462642352:  "1024G",
		1099511627776:  "1T",
		1385820622656:  "1.26T",
		9575771581184:  "8.71T",
		32845136159008: "29.9T",
		32985348833280: "30T",
		83050064149104: "75.5T",
	} {
		if got := ZFS(b); got != want {
			t.Errorf("ZFS(%d) = %q, want %q", b, got, want)
		}
	}
}
