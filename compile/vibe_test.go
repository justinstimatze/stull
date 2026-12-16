package compile

import (
	"strings"
	"testing"

	"github.com/justinstimatze/stull/spec"
)

func TestVibeTOMLStopMatchesMain(t *testing.T) {
	out, warns, err := VibeTOML(tinyMachine(), "/bin/stull")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`name = "stull-tiny-post_agent"`,
		`type = "post_agent"`,
		`command = "/bin/stull run --machine tiny --target vibe"`,
		`match = "main"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	if len(warns) != 0 {
		t.Errorf("warnings for a Stop block: %v", warns)
	}
}

func TestVibeWarnsOnDroppedEffects(t *testing.T) {
	m := spec.Machine{
		Name: "w", Fuel: 1, Initial: "a",
		States: []spec.State{
			{Name: "a", On: []spec.Transition{{On: spec.Stop, To: "b",
				Do: []spec.Effect{spec.Inject{Text: spec.S("x")}}}}},
			{Name: "b", Terminal: true},
		},
	}
	_, warns, err := VibeHooks(m, "bin")
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "vibe injects only") {
		t.Errorf("warns = %v", warns)
	}
}

func TestMergeVibeAppendsAndReplaces(t *testing.T) {
	m := tinyMachine()
	existing := "[[hooks]]\nname = \"mine\"\ntype = \"pre_tool\"\ncommand = \"true\"\n"
	first, changed, _, err := MergeVibe(existing, m, "bin")
	if err != nil || !changed {
		t.Fatalf("first merge: changed=%v err=%v", changed, err)
	}
	if !strings.HasPrefix(first, existing) {
		t.Error("merge changed the user's own hooks")
	}
	second, changed, _, err := MergeVibe(first, m, "bin")
	if err != nil || changed || second != first {
		t.Errorf("re-merge not idempotent: changed=%v err=%v", changed, err)
	}
	third, changed, _, err := MergeVibe(first, m, "other-bin")
	if err != nil || !changed {
		t.Fatalf("binary change: changed=%v err=%v", changed, err)
	}
	if strings.Count(third, "stull-tiny-post_agent") != 1 || !strings.Contains(third, "other-bin run") {
		t.Errorf("block not replaced in place:\n%s", third)
	}
}

func TestMergeVibeRefusesForeignCopy(t *testing.T) {
	existing := "[[hooks]]\nname = \"stull-tiny-post_agent\"\ntype = \"post_agent\"\ncommand = \"x\"\n"
	if _, _, _, err := MergeVibe(existing, tinyMachine(), "bin"); err == nil {
		t.Error("merged over a stull hook outside the markers")
	}
}
