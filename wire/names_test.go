package wire

import "testing"

// The cleanings of names: OMLP's (base.json names) and MSFP's, of servers
// and groups (strict.json names).
func TestNameVectors(t *testing.T) {
	type nameCase struct {
		Name, Text, Output string
		Length             int
	}
	for _, f := range []struct {
		file  string
		cases int
		clean func(string, int) string
	}{{"media/v0/base.json", 31, CleanName}, {"msfp/v0/strict.json", 18, CleanText}} {
		var v struct{ Names []nameCase }
		readVectors(t, f.file, &v)
		if len(v.Names) != f.cases {
			t.Fatalf("%s: %d names, not every case read", f.file, len(v.Names))
		}
		for _, c := range v.Names {
			if c.Length == 0 {
				c.Length = 80 // a server's or a group's name
			}
			got := f.clean(c.Text, c.Length)
			if got != c.Output {
				t.Errorf("%s: %s: %+q, want %+q", f.file, c.Name, got, c.Output)
			}
		}
	}
}
