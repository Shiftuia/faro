package worker

import "testing"

func TestATaskBoxOpenSpecCountsIsATask(t *testing.T) {
	t.Parallel()
	for body, want := range map[string][2]int{
		"- [x] a\n* [X] b\r\n+ [ x ] c\n  1. [x] d\n":                                   {4, 0},
		"- [ ] a\n2) [] b\n-[~] c\n\ufeff- [ ](x)\n\t- [ ] nested\r\n":                  {5, 5},
		"## 1. Tasks\n[ ] a\n- [WIP] b\n- [A](https://x)\n- [1][ref]\n10000000000. [ ]": {0, 0},
	} {
		if total, unchecked := countTasks(body); total != want[0] || unchecked != want[1] {
			t.Errorf("countTasks(%q) = %d, %d, want %v", body, total, unchecked, want)
		}
	}
}
