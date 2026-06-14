package proxy

import "testing"

func TestParsePath(t *testing.T) {
	cases := []struct {
		in   string
		app  string
		rest string
		ok   bool
	}{
		{"/proxy/sample/version", "sample", "version", true},
		{"/proxy/sample/", "sample", "", true},
		{"/proxy/sample", "sample", "", true},
		{"/proxy/app/a/b/c", "app", "a/b/c", true},
		{"/proxy/", "", "", false},
		{"/proxy/sample/health?x=1", "sample", "health?x=1", true},
	}
	for _, tc := range cases {
		app, rest, ok := parsePath(tc.in)
		if app != tc.app || rest != tc.rest || ok != tc.ok {
			t.Errorf("parsePath(%q) = (%q,%q,%v) want (%q,%q,%v)", tc.in, app, rest, ok, tc.app, tc.rest, tc.ok)
		}
	}
}
