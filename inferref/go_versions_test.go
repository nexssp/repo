package inferref

import "testing"

func TestParseGoModules(t *testing.T) {
	data := []byte(`{"Path":"github.com/acme/app","Main":true}
{"Path":"github.com/acme/widget","Version":"v1.2.3"}
{"Path":"github.com/acme/legacy","Version":"v1.0.0","Replace":{"Path":"../legacy"}}`)
	got, err := parseGoModules(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !got[0].Main || got[1].Version != "v1.2.3" || got[2].Replace == nil {
		t.Fatalf("parsed modules: %#v", got)
	}
	if _, err := parseGoModules([]byte(`{"Path":`)); err == nil {
		t.Fatal("malformed module JSON was accepted")
	}
}

func TestResolveGoModule(t *testing.T) {
	for _, tc := range []struct {
		name string
		spec Target
		mods []goModule
		ref  string
	}{
		{"root release tag", Target{Repo: "acme/widget"}, []goModule{{Path: "github.com/acme/widget", Version: "v1.2.3"}}, "refs/tags/v1.2.3"},
		{"incompatible root tag", Target{Repo: "acme/widget"}, []goModule{{Path: "github.com/acme/widget", Version: "v2.0.0+incompatible"}}, "refs/tags/v2.0.0"},
		{"nested module tag prefix", Target{Repo: "acme/widget", Path: "sub/pkg"}, []goModule{{Path: "github.com/acme/widget/sub", Version: "v1.2.3"}}, "refs/tags/sub/v1.2.3"},
		{"whole repo with only nested module", Target{Repo: "acme/widget"}, []goModule{{Path: "github.com/acme/widget/sub", Version: "v1.2.3"}}, ""},
		{"major-version root module", Target{Repo: "acme/widget", Path: "v2/pkg"}, []goModule{{Path: "github.com/acme/widget", Version: "v1.9.0"}, {Path: "github.com/acme/widget/v2", Version: "v2.3.4"}}, "refs/tags/v2.3.4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selection, ok := resolveGoModule(tc.spec, tc.mods)
			if tc.ref == "" {
				if ok && selection.Ref != "" {
					t.Fatalf("unexpected inference: %+v", selection)
				}
				return
			}
			if !ok || selection.Ref != tc.ref {
				t.Fatalf("selection = %+v, ok=%t; want ref %q", selection, ok, tc.ref)
			}
		})
	}
}

func TestParseSelector(t *testing.T) {
	for _, tc := range []struct {
		in   string
		ok   bool
		repo string
		path string
	}{
		{"github:acme/widget", true, "acme/widget", ""},
		{"github:Acme/Widget//sub/pkg?ref=main", true, "acme/widget", "sub/pkg"},
		{"github:acme", false, "", ""},
		{"./local", false, "", ""},
	} {
		got, ok := parseSelector(tc.in)
		if ok != tc.ok || got.Repo != tc.repo || got.Path != tc.path {
			t.Errorf("parseSelector(%q) = %+v, %t; want %q %q %t", tc.in, got, ok, tc.repo, tc.path, tc.ok)
		}
	}
}
