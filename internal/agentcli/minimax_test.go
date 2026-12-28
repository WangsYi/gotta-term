package agentcli

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestMiniMaxPresetAndAliases(t *testing.T) {
	for _, id := range []string{"minimax", "minimax-code", "mcode"} {
		p, ok := FindPreset(id)
		if !ok {
			t.Fatalf("FindPreset(%q) not found", id)
		}
		if p.ID != "minimax" || p.Name != "MiniMax Code" {
			t.Fatalf("unexpected preset for %q: %+v", id, p)
		}
		if p.StructuredMode != "acp" || !reflect.DeepEqual(p.StructuredArgs, []string{"acp"}) {
			t.Fatalf("unexpected ACP config: mode=%q args=%v", p.StructuredMode, p.StructuredArgs)
		}
		if p.Install.NpmPkg != "@minimax-ai/code" {
			t.Fatalf("unexpected npm package: %+v", p.Install)
		}
		if p.SkillRelPath != ".minimax/skills/gotta/SKILL.md" {
			t.Fatalf("unexpected skill path: %q", p.SkillRelPath)
		}
		if p.Flags.AdvisorFlag != "--advisor" || p.Flags.ModeFlag != "--mode" || p.Flags.PTCFlag != "--ptc" || p.Flags.NoPTCFlag != "--no-ptc" || p.Flags.ProfileFlag != "--profile" {
			t.Fatalf("unexpected minimax CLI flags: %+v", p.Flags)
		}
		if p.StructuredFlags.PTCFlag != "--ptc" || p.StructuredFlags.NoPTCFlag != "--no-ptc" || p.StructuredFlags.ProfileFlag != "--profile" {
			t.Fatalf("unexpected minimax structured flags: %+v", p.StructuredFlags)
		}
	}
	p, _ := FindPreset("minimax")
	ptcOn, ptcOff := true, false
	argv := BuildCommand(p, "mcode", LaunchOptions{
		Advisor:     "minimax/MiniMax-M4",
		ContextMode: "lightweight",
		PTC:         &ptcOn,
		Profile:     "work",
	})
	wantJoin := "mcode --advisor minimax/MiniMax-M4 --mode lightweight --ptc --profile work"
	if got := strings.Join(argv, " "); got != wantJoin {
		t.Fatalf("BuildCommand = %q, want %q", got, wantJoin)
	}
	argvOff := BuildCommand(p, "mcode", LaunchOptions{PTC: &ptcOff})
	if got := strings.Join(argvOff, " "); got != "mcode --no-ptc" {
		t.Fatalf("BuildCommand --no-ptc = %q", got)
	}
}

func TestMiniMaxDetectAndCommands(t *testing.T) {
	dir := t.TempDir()
	name := "mcode"
	if runtime.GOOS == "windows" {
		name = "mcode.cmd"
	}
	bin := filepath.Join(dir, name)
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho mcode 1.2.3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	list := DetectInDirs(context.Background(), []string{dir})
	var found *DetectedAgent
	for i := range list {
		if list[i].Preset.ID == "minimax" {
			found = &list[i]
			break
		}
	}
	if found == nil || !found.Installed || found.Path != bin {
		t.Fatalf("minimax not detected in %s: %+v", dir, found)
	}

	argv := BuildCommand(found.Preset, found.Path, LaunchOptions{
		ResumeSessionID: "sess-42",
		Model:           "minimax/MiniMax-M3",
		Prompt:          "fix tests",
	})
	want := []string{bin, "--session", "sess-42", "--model", "minimax/MiniMax-M3", "fix tests"}
	if !reflect.DeepEqual(argv, want) {
		t.Fatalf("BuildCommand = %v, want %v", argv, want)
	}

	argvCont := BuildCommand(found.Preset, found.Path, LaunchOptions{ContinueLatest: true})
	wantCont := []string{bin, "--continue"}
	if !reflect.DeepEqual(argvCont, wantCont) {
		t.Fatalf("BuildCommand(continue) = %v, want %v", argvCont, wantCont)
	}

	// Native upgrade plan uses `mcode update`.
	found.InstallMethod = InstallNative
	plan := BuildUpgradePlan(*found)
	if !plan.Supported || !reflect.DeepEqual(plan.Command, []string{bin, "update"}) {
		t.Fatalf("unexpected native upgrade plan: %+v", plan)
	}
	// NPM upgrade plan uses `@minimax-ai/code@latest`.
	found.InstallMethod = InstallNPM
	found.InstallPackage = "@minimax-ai/code"
	npmPlan := BuildUpgradePlan(*found)
	if !npmPlan.Supported || !reflect.DeepEqual(npmPlan.Command, []string{"npm", "install", "-g", "@minimax-ai/code@latest"}) {
		t.Fatalf("unexpected npm upgrade plan: %+v", npmPlan)
	}
}

func TestMiniMaxModelProbeParsingAndScript(t *testing.T) {
	if !SupportsModelProbe("minimax") {
		t.Fatal("expected SupportsModelProbe(minimax) == true")
	}
	scr, err := posixModelProbeScript("minimax", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(scr, "'mcode'") || !strings.Contains(scr, "'provider' 'list' '--json'") {
		t.Fatalf("unexpected probe script: %s", scr)
	}
	if !strings.Contains(scr, ".minimax/bin") {
		t.Fatalf("probe script missing .minimax/bin in PATH setup: %s", scr)
	}

	raw := `{
  "minimaxModelSource": "token_plan",
  "providers": [
    {
      "providerId": "minimax_oauth",
      "name": "MiniMax OAuth",
      "kind": "minimax-oauth",
      "models": []
    },
    {
      "providerId": "custom_provider:test-relay",
      "name": "Test Relay",
      "kind": "custom",
      "apiFormat": "openai-completions",
      "baseUrl": "https://relay.example.com/v1",
      "models": [
        {
          "modelId": "MiniMax-M3",
          "displayName": "MiniMax-M3",
          "selected": false,
          "contextLimit": 200000,
          "maxOutputTokens": 16384
        },
        {
          "modelId": "MiniMax-M3.1-Flash",
          "displayName": "MiniMax-M3.1-Flash",
          "selected": false,
          "contextLimit": 200000,
          "maxOutputTokens": 16384
        }
      ]
    }
  ]
}
[14:34:48.951] INFO: [] Subagent model rules reloaded {"event":"subagent_model_rules_refreshed","state":"present"}`
	models := ParseMiniMaxModels(raw)
	if len(models) != 2 {
		t.Fatalf("expected 2 models, got %d: %+v", len(models), models)
	}
	if models[0].ID != "test-relay/MiniMax-M3" || models[0].Provider != "test-relay" || models[0].ContextWindow != 200000 {
		t.Fatalf("unexpected first model: %+v", models[0])
	}
	if models[1].ID != "test-relay/MiniMax-M3.1-Flash" || models[1].Name != "MiniMax-M3.1-Flash" {
		t.Fatalf("unexpected second model: %+v", models[1])
	}

	// Array fallback with string models.
	arr := `[{"id":"minimax","models":["MiniMax-M3"]}]`
	am := ParseMiniMaxModels(arr)
	if len(am) != 1 || am[0].ID != "minimax/MiniMax-M3" {
		t.Fatalf("unexpected array models: %+v", am)
	}
}
