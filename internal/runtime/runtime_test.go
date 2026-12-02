package runtime

import "testing"

func TestPythonConstraints(t *testing.T) {
	cases := []struct {
		python, spec string
		want         bool
	}{
		{"3.13.2", ">=3.11", true},
		{"3.10.14", ">=3.11", false},
		{"3.12.8", ">=3.11,<3.14", true},
		{"3.14.0", ">=3.11,<3.14", false},
		{"3.13.1", ">=3.9", true},
		{"3.11.9", "==3.11.*", true},
		{"3.12.1", "==3.11.*", false},
		{"3.12.1", "", true},
	}
	for _, tc := range cases {
		if got := PythonSatisfies(tc.python, tc.spec); got != tc.want {
			t.Errorf("PythonSatisfies(%q, %q)=%v, want %v", tc.python, tc.spec, got, tc.want)
		}
	}
}

func TestVersionGreater(t *testing.T) {
	if !versionGreater("3.13.2", "3.13.1") {
		t.Fatal("3.13.2 should be greater than 3.13.1")
	}
	if versionGreater("3.12.10", "3.13.0") {
		t.Fatal("3.12.10 must be lower than 3.13.0")
	}
	if versionGreater("2.20.0", "2.20.0") {
		t.Fatal("equal versions must not compare greater")
	}
}
