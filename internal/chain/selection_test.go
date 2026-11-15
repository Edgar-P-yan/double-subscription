package chain

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestSelectionWildcardSemantics(t *testing.T) {
	for _, tc := range []struct {
		pattern, name string
		want          bool
	}{
		{"EU", "EU", true}, {"EU", "EU West", false},
		{"EU*", "EU", true}, {"EU*", "EU West", true}, {"EU*", "X EU", false},
		{"*EU", "West EU", true}, {"*EU", "EU West", false},
		{"*EU*", "X EU West", true}, {"EU*", "eu West", false},
		{"a**b*c", "abc", true}, {"a*b*c", "abZZc", true}, {"a*b*c", "acb", false},
		{"?", "?", true}, {"?", "a", false}, {"[EU]", "E", false}, {"[EU]", "[EU]", true},
		{"(EU|US).*", "EU West", false}, {"(EU|US).*", "(EU|US).West", true},
		{"Нидер*", "Нидерланды", true}, {"*", "", true}, {"*", "line\nbreak", true},
		{"A+B", "A+B", true}, {"A+B", "A B", false},
	} {
		t.Run(tc.pattern+"/"+tc.name, func(t *testing.T) {
			m, err := (TransformOptions{Select: tc.pattern}).matcher()
			if err != nil || m(tc.name) != tc.want {
				t.Fatal("wrong wildcard semantics")
			}
			inverse, err := (TransformOptions{Deselect: tc.pattern}).matcher()
			if err != nil || inverse(tc.name) == tc.want {
				t.Fatal("deselect is not the inverse of select")
			}
		})
	}
	for _, pattern := range []string{strings.Repeat("a", MaxSelectBytes+1), "\x00", "\n", "\xff"} {
		if _, err := (TransformOptions{Select: pattern}).matcher(); err == nil {
			t.Fatal("accepted invalid selection")
		}
		if _, err := (TransformOptions{Deselect: pattern}).matcher(); err == nil {
			t.Fatal("accepted invalid deselection")
		}
	}
	for _, tc := range []struct {
		selectPattern, deselectPattern, name string
		want                                 bool
	}{
		{"EU*", "*West", "EU East", true},
		{"EU*", "*West", "EU West", false},
		{"EU*", "*West", "USA", false},
		{"EU*", "EU*", "EU West", false},
		{"EU*", "USA", "EU East", true},
	} {
		match, err := (TransformOptions{Select: tc.selectPattern, Deselect: tc.deselectPattern}).matcher()
		if err != nil || match(tc.name) != tc.want {
			t.Fatal("combined filters did not apply inclusion then exclusion")
		}
	}
}

func TestSelectionFullProfilesPreservesPolicyAndOrder(t *testing.T) {
	var source []Object
	for _, name := range []string{"EU West", "USA", "EU East", "EU West"} {
		c := testConnection(true)
		c["remarks"] = name
		source = append(source, c)
	}
	data, _ := json.Marshal(source)
	before := append([]byte(nil), data...)
	for _, tc := range []struct {
		pattern string
		names   []string
	}{
		{"", []string{"EU West", "USA", "EU East", "EU West"}},
		{"EU*", []string{"EU West", "EU East", "EU West"}},
		{"EU West", []string{"EU West", "EU West"}},
		{"*Netherlands REALITY*", nil}, // Must not match the generated suffix.
	} {
		out, count, err := TransformWithOptions(data, testExit(), false, TransformOptions{Select: tc.pattern})
		if tc.names == nil {
			if err == nil || out != nil || count != 0 {
				t.Fatal("no-match selection did not fail atomically")
			}
			continue
		}
		var configs []Object
		if err != nil || json.Unmarshal(out, &configs) != nil || count != len(tc.names) {
			t.Fatalf("bad selected output: %v", err)
		}
		for i, c := range configs {
			if text(c["remarks"]) != tc.names[i]+" + "+testExit().Description() {
				t.Fatal("name or order changed")
			}
			// Filtering whole entries must not change their internal routing.
			if got := testRoute(t, c, "direct.telegram.org", "", "443"); got != "direct" {
				t.Fatal("lost original direct policy")
			}
			if got := testRoute(t, c, "blocked.youtube.com", "", "443"); got != "block" {
				t.Fatal("lost original block policy")
			}
			if !reflect.DeepEqual(object(c["routing"])["balancers"], object(clone(source[0])["routing"])["balancers"]) {
				t.Fatal("changed provider balancers")
			}
		}
	}
	if string(data) != string(before) {
		t.Fatal("mutated source input")
	}
}

func TestSelectionSupportsBase64AndKeepsInputFailuresAtomic(t *testing.T) {
	links := strings.ReplaceAll(testURI, "#Example", "#EU%20West") + "\n" + testURI
	encoded := []byte(base64.StdEncoding.EncodeToString([]byte(links)))
	out, count, err := TransformWithOptions(encoded, testExit(), false, TransformOptions{Select: "EU*"})
	if err != nil || count != 1 || !strings.Contains(string(out), "EU West + ") {
		t.Fatal("base64 subscription selection failed")
	}
	// An unsupported raw entry still fails parsing even if its name would not
	// match. Selection is not permission to silently accept malformed input.
	for _, data := range [][]byte{
		[]byte(links + "\ntrojan://SECRET@relay.example:443#Other"),
		[]byte(`[{"remarks":"EU West","outbounds":[{"tag":"proxy","protocol":"vless"}]},{"remarks":"EU Broken","outbounds":[]}]`),
	} {
		out, count, err := TransformWithOptions(data, testExit(), false, TransformOptions{Select: "EU*"})
		if err == nil || out != nil || count != 0 || strings.Contains(err.Error(), "SECRET") {
			t.Fatal("partial output or secret exposed")
		}
	}
	out, count, err = TransformWithOptions(encoded, testExit(), true, TransformOptions{Select: "EU*"})
	if err == nil || out != nil || count != 0 {
		t.Fatal("selection bypassed separate-routing-header protection")
	}
}

func TestSelectionSkipsOnlyExplicitlyUnselectedJSONProfiles(t *testing.T) {
	selected := testConnection(false)
	selected["remarks"] = "Keep"
	unselected := testConnection(false)
	unselected["remarks"] = "Other"
	object(unselected["routing"])["script"] = "unsupported-provider-script"
	data, _ := json.Marshal([]Object{selected, unselected})
	out, count, err := TransformWithOptions(data, testExit(), false, TransformOptions{Select: "Keep"})
	if err != nil || count != 1 || len(out) == 0 {
		t.Fatal("explicit JSON selection composed an unselected profile")
	}
	if out, count, err := Transform(data, testExit(), false); err == nil || out != nil || count != 0 {
		t.Fatal("legacy transform silently skipped an unsupported profile")
	}
	links := strings.Repeat(testURI+"\n", MaxConnections+1)
	if out, count, err := TransformWithOptions([]byte(links), testExit(), false, TransformOptions{Select: "Other"}); err == nil || out != nil || count != 0 {
		t.Fatal("selection bypassed the input node limit")
	}
}

func TestDeselectFullProfiles(t *testing.T) {
	var source []Object
	for _, name := range []string{"EU West", "USA", "EU East", "EU West"} {
		c := testConnection(true)
		c["remarks"] = name
		source = append(source, c)
	}
	data, _ := json.Marshal(source)
	for _, tc := range []struct {
		pattern string
		names   []string
	}{
		{"EU*", []string{"USA"}},
		{"EU West", []string{"USA", "EU East"}},
		{"NOT-PRESENT", []string{"EU West", "USA", "EU East", "EU West"}},
		{"*Netherlands REALITY*", []string{"EU West", "USA", "EU East", "EU West"}},
		{"*", nil},
	} {
		out, count, err := TransformWithOptions(data, testExit(), false, TransformOptions{Deselect: tc.pattern})
		if tc.names == nil {
			if err == nil || out != nil || count != 0 {
				t.Fatal("excluding all connections published output")
			}
			continue
		}
		var configs []Object
		if err != nil || json.Unmarshal(out, &configs) != nil || count != len(tc.names) {
			t.Fatalf("bad deselected output: %v", err)
		}
		for i, c := range configs {
			if text(c["remarks"]) != tc.names[i]+" + "+testExit().Description() {
				t.Fatal("deselect changed order or matched generated names")
			}
			if testRoute(t, c, "direct.telegram.org", "", "443") != "direct" ||
				testRoute(t, c, "blocked.youtube.com", "", "443") != "block" {
				t.Fatal("deselect changed retained profile policy")
			}
		}
	}
	links := strings.ReplaceAll(testURI, "#Example", "#EU%20West") + "\n" + testURI
	out, count, err := TransformWithOptions([]byte(base64.StdEncoding.EncodeToString([]byte(links))), testExit(), false, TransformOptions{Deselect: "EU*"})
	if err != nil || count != 1 || !strings.Contains(string(out), "Example + ") || strings.Contains(string(out), "EU West + ") {
		t.Fatal("base64 subscription deselection failed")
	}
	out, count, err = TransformWithOptions(data, testExit(), false, TransformOptions{Select: "*", Deselect: "EU*"})
	if err != nil || count != 1 || !strings.Contains(string(out), "USA + ") {
		t.Fatal("combined filters did not retain the unexcluded selection")
	}
	out, count, err = TransformWithOptions(data, testExit(), false, TransformOptions{Select: "EU*", Deselect: "EU*"})
	if err == nil || out != nil || count != 0 {
		t.Fatal("excluding the entire selection did not fail atomically")
	}
}
