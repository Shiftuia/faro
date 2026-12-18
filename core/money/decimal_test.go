package money

import "testing"

func TestArithmeticIsExact(t *testing.T) {
	sum := func(parts ...string) string {
		t.Helper()
		total := Zero()
		for _, p := range parts {
			d, err := Parse(p)
			if err != nil {
				t.Fatal(err)
			}
			total = total.Plus(d)
		}
		text, err := total.Literal()
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	for _, tc := range []struct {
		parts []string
		want  string
	}{
		{[]string{"0.1", "0.2"}, "0.3"},
		{[]string{"0.9", "0.1"}, "1"},
		{[]string{"999", "1"}, "1000"},
		{[]string{"1e3", "0.001"}, "1000.001"},
		{[]string{"0", "0.000"}, "0"},
	} {
		if got := sum(tc.parts...); got != tc.want {
			t.Errorf("sum %v = %s, want %s", tc.parts, got, tc.want)
		}
	}
	rate, _ := Parse("0.3")
	if got, _ := rate.Times(1, 6).Literal(); got != "0.0000003" {
		t.Errorf("1 token at 0.3 per million = %s", got)
	}
}

func TestWholeDollarsRoundsHalfUp(t *testing.T) {
	for in, want := range map[string]string{"0": "0", "0.49": "0", "0.5": "1", "1.5": "2", "2.4999": "2", "99.5": "100", "1e3": "1000", "0.0001": "0", "0.05": "0"} {
		d, err := Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := d.WholeDollars(); got != want {
			t.Errorf("WholeDollars(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestParseRefusesWhatIsNoDecimal(t *testing.T) {
	for _, in := range []string{"", "-1", "abc", "1/3", "Inf", "1e9999", "1.2.3", "."} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) accepted", in)
		}
	}
}
