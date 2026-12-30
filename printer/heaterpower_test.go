package printer

import "testing"

func TestParseHeaterPower(t *testing.T) {
	cases := []struct{ line, hot, bed string }{
		{" T:25.05 /50.00 B:20.62 /0.00 @:68 B@:0", "68", "0"},
		{"ok T:200.00 /210.00 B:60.00 /60.00 @:127 B@:45", "127", "45"},
		{"ok T:200.00 /210.00 B:60.00 /60.00", "", ""},
		{"T:200.00 /210.00 B@:12", "", "12"},
	}
	for _, c := range cases {
		hot, bed := parseHeaterPower(c.line)
		if hot != c.hot || bed != c.bed {
			t.Errorf("%q: got %q/%q, want %q/%q", c.line, hot, bed, c.hot, c.bed)
		}
	}
}
