package agentcli

import (
	"reflect"
	"testing"
)

func TestOmpPresetAndFlags(t *testing.T) {
	for _, id := range []string{"omp", "oh-my-pi", "omp-cli"} {
		p, ok := FindPreset(id)
		if !ok {
			t.Fatalf("FindPreset(%q) not found", id)
		}
		if p.ID != "omp" {
			t.Fatalf("FindPreset(%q).ID = %q, want omp", id, p.ID)
		}
		if !p.SupportsStructured() || p.StructuredMode != "acp" {
			t.Fatalf("omp structured mode = %q, want acp", p.StructuredMode)
		}
		if !reflect.DeepEqual(p.StructuredArgs, []string{"--mode", "acp"}) {
			t.Fatalf("omp structured args = %v, want [--mode acp]", p.StructuredArgs)
		}
		if p.ResumeByFile {
			t.Fatal("omp must not set ResumeByFile (ACP session/load takes sessionId)")
		}
		if p.Flags.ModelFlag != "--model" || p.Flags.ThinkingFlag != "--thinking" || p.Flags.ProfileFlag != "--profile" {
			t.Fatalf("unexpected omp CLI flags: %+v", p.Flags)
		}
		if !reflect.DeepEqual(p.Flags.ResumeFlag, []string{"--resume"}) || !reflect.DeepEqual(p.Flags.ContinueArgs, []string{"--continue"}) {
			t.Fatalf("unexpected omp resume/continue flags: %+v", p.Flags)
		}
		if p.StructuredFlags.ModelFlag != "--model" || p.StructuredFlags.ThinkingFlag != "--thinking" || p.StructuredFlags.ProfileFlag != "--profile" {
			t.Fatalf("unexpected omp structured flags: %+v", p.StructuredFlags)
		}
		if len(p.StructuredFlags.ResumeFlag) != 0 || len(p.StructuredFlags.ContinueArgs) != 0 {
			t.Fatalf("omp StructuredFlags must not pass CLI resume/continue to acp: %+v", p.StructuredFlags)
		}
		if p.Install.NpmPkg != "@oh-my-pi/pi-coding-agent" || !reflect.DeepEqual(p.Install.NativeUpdateArgs, []string{"update"}) {
			t.Fatalf("unexpected omp install spec: %+v", p.Install)
		}
		if p.SkillRelPath != ".omp/agent/skills/gotta/SKILL.md" {
			t.Fatalf("unexpected omp skill path: %q", p.SkillRelPath)
		}
	}

	p, _ := FindPreset("omp")
	argv := BuildCommand(p, "omp", LaunchOptions{
		ResumeSessionID: "01a2c6af-8be2-7363-8a90-4e1ecad116e4",
		Model:           "anthropic/claude-sonnet-4",
		Profile:         "work",
		Yolo:            true,
		Prompt:          "check tests",
	})
	want := []string{
		"omp",
		"--resume", "01a2c6af-8be2-7363-8a90-4e1ecad116e4",
		"--model", "anthropic/claude-sonnet-4",
		"--profile", "work",
		"--auto-approve",
		"-p", "check tests",
	}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("BuildCommand(omp) = %v, want %v", argv, want)
	}
}
