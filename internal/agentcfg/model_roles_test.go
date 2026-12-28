package agentcfg

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModelRolesDeclared(t *testing.T) {
	want := map[string][]struct{ id, slot string }{
		"omp": {
			{"smol", SlotFast},
			{"tiny", SlotFast},
			{"task", SlotSubagent},
			{"slow", SlotReasoning},
			{"plan", SlotReasoning},
			{"advisor", SlotAdvisor},
			{"commit", ""},
			{"vision", ""},
		},
		"kimi": {
			{"secondary", SlotSubagent},
		},
		"opencode": {
			{"small", SlotFast},
		},
		"claude": {
			{"subagent", SlotSubagent},
			{"haiku", SlotFast},
			{"sonnet", ""},
			{"opus", SlotReasoning},
		},
		"codex": {
			{"review", SlotAdvisor},
		},
		"minimax": {
			{"advisor", SlotAdvisor},
		},
	}
	for id, roles := range want {
		sp, ok := FindSpec(id)
		if !ok {
			t.Fatalf("missing spec for %q", id)
		}
		if len(sp.ModelRoles) != len(roles) {
			t.Fatalf("%s ModelRoles len = %d, want %d: %+v", id, len(sp.ModelRoles), len(roles), sp.ModelRoles)
		}
		for i, r := range roles {
			if sp.ModelRoles[i].ID != r.id || sp.ModelRoles[i].PoolSlot != r.slot {
				t.Errorf("%s role[%d] = (%q, %q), want (%q, %q)", id, i, sp.ModelRoles[i].ID, sp.ModelRoles[i].PoolSlot, r.id, r.slot)
			}
		}
	}
}

func TestOMPModelRolesRoundTrip(t *testing.T) {
	spec, _ := FindSpec("omp")
	cfgRaw := "theme: dark\nmodelRoles:\n  default: old/main\n  smol: old/fast\n  tiny: old/tiny\n  custom: keep/me\n"
	doc := ParseDoc(spec, "providers:\n  p:\n    models:\n      - id: m1\n", cfgRaw, "")
	if doc.DefaultModel != "old/main" {
		t.Fatalf("DefaultModel = %q", doc.DefaultModel)
	}
	if doc.RoleModels["smol"] != "old/fast" || doc.RoleModels["tiny"] != "old/tiny" {
		t.Fatalf("roles = %+v", doc.RoleModels)
	}
	doc.DefaultModel = "p/main"
	delete(doc.RoleModels, "smol")
	doc.RoleModels["task"] = "p/worker"
	doc.RoleModels["slow"] = "p/reason"
	doc.RoleModels["plan"] = "p/planner"
	doc.RoleModels["advisor"] = "p/advisor"
	doc.RoleModels["commit"] = "p/commit"
	doc.RoleModels["vision"] = "p/vision"

	_, outCfg, _, err := RenderDoc(doc)
	if err != nil {
		t.Fatalf("RenderDoc omp: %v", err)
	}
	for _, want := range []string{
		"theme: dark", "default: p/main", "tiny: old/tiny", "custom: keep/me",
		"task: p/worker", "slow: p/reason", "plan: p/planner",
		"advisor: p/advisor", "commit: p/commit", "vision: p/vision",
	} {
		if !strings.Contains(outCfg, want) {
			t.Fatalf("omp config.yml missing %q:\n%s", want, outCfg)
		}
	}
	if strings.Contains(outCfg, "smol:") {
		t.Fatalf("expected cleared smol removed from omp config.yml:\n%s", outCfg)
	}
	re := ParseDoc(spec, "", outCfg, "")
	if re.DefaultModel != "p/main" || re.RoleModels["advisor"] != "p/advisor" || re.RoleModels["commit"] != "p/commit" || re.RoleModels["vision"] != "p/vision" || re.RoleModels["task"] != "p/worker" || re.RoleModels["smol"] != "" {
		t.Fatalf("omp reparse mismatch: def=%q roles=%+v", re.DefaultModel, re.RoleModels)
	}

	re.DefaultModel = ""
	re.RoleModels = map[string]string{}
	_, clearedCfg, _, err := RenderDoc(re)
	if err != nil || !strings.Contains(clearedCfg, "theme: dark") {
		t.Fatalf("omp clear roles unexpected err=%v cfg=%s", err, clearedCfg)
	}
}

func TestKimiSecondaryModelRoundTripPreservesModels(t *testing.T) {
	spec, _ := FindSpec("kimi")
	raw := `default_model = "kimi-code/k3"

[secondary_model]
default_model = "kimi-code/k3-flash"
extra_flag = true

[secondary_model.models]
fast = "kimi-code/k3-flash"

[providers.p]
base_url = "https://example.com/v1"
type = "openai"
api_key = "sk-test"
`
	doc := ParseDoc(spec, raw, "", "")
	if doc.DefaultModel != "kimi-code/k3" || doc.RoleModels["secondary"] != "kimi-code/k3-flash" {
		t.Fatalf("kimi parse mismatch: def=%q roles=%+v", doc.DefaultModel, doc.RoleModels)
	}
	doc.RoleModels["secondary"] = "p/sub-mini"
	out, _, _, err := RenderDoc(doc)
	if err != nil {
		t.Fatalf("RenderDoc kimi: %v", err)
	}
	for _, want := range []string{
		`default_model = "kimi-code/k3"`,
		"[secondary_model]",
		`default_model = "p/sub-mini"`,
		"extra_flag = true",
		"[secondary_model.models]",
		`fast = "kimi-code/k3-flash"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("kimi round-trip missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "[secondary_model]") != 1 {
		t.Fatalf("duplicate [secondary_model] header:\n%s", out)
	}
}

func TestOpenCodeClaudeCodexMiniMaxModelRoles(t *testing.T) {
	// OpenCode: small_model
	ocSpec, _ := FindSpec("opencode")
	ocRaw := `{"model":"p/main","small_model":"p/fast","theme":"dark"}`
	oc := ParseDoc(ocSpec, ocRaw, "", "")
	if oc.RoleModels["small"] != "p/fast" {
		t.Fatalf("opencode small = %q", oc.RoleModels["small"])
	}
	oc.RoleModels["small"] = "p/tiny"
	ocOut, _, _, err := RenderDoc(oc)
	if err != nil || !strings.Contains(ocOut, `"small_model": "p/tiny"`) || !strings.Contains(ocOut, `"theme": "dark"`) {
		t.Fatalf("opencode render err=%v out=%s", err, ocOut)
	}
	oc.RoleModels["small"] = ""
	ocOut2, _, _, _ := RenderDoc(oc)
	if strings.Contains(ocOut2, "small_model") {
		t.Fatalf("expected cleared small_model deleted:\n%s", ocOut2)
	}

	// Claude Code: subagent + haiku/sonnet/opus env overrides
	clSpec, _ := FindSpec("claude")
	clRaw := `{"model":"claude-sonnet-4","env":{"ANTHROPIC_BASE_URL":"https://x","CLAUDE_CODE_SUBAGENT_MODEL":"claude-haiku-4","ANTHROPIC_DEFAULT_HAIKU_MODEL":"claude-haiku-3.5","ANTHROPIC_DEFAULT_OPUS_MODEL":"claude-opus-4"}}`
	cl := ParseDoc(clSpec, clRaw, "", "")
	if cl.RoleModels["subagent"] != "claude-haiku-4" || cl.RoleModels["haiku"] != "claude-haiku-3.5" || cl.RoleModels["opus"] != "claude-opus-4" {
		t.Fatalf("claude roles = %+v", cl.RoleModels)
	}
	cl.RoleModels["sonnet"] = "custom-sonnet"
	cl.RoleModels["haiku"] = ""
	clOut, _, _, err := RenderDoc(cl)
	if err != nil || !strings.Contains(clOut, `"ANTHROPIC_DEFAULT_SONNET_MODEL": "custom-sonnet"`) || strings.Contains(clOut, "ANTHROPIC_DEFAULT_HAIKU_MODEL") {
		t.Fatalf("claude render err=%v out=%s", err, clOut)
	}

	// Codex CLI: review_model
	cxSpec, _ := FindSpec("codex")
	cxRaw := "model = \"gpt-5\"\nreview_model = \"gpt-5-mini\"\n\n[ui]\ntheme = \"dark\"\n"
	cx := ParseDoc(cxSpec, cxRaw, "", "")
	if cx.RoleModels["review"] != "gpt-5-mini" {
		t.Fatalf("codex review = %q", cx.RoleModels["review"])
	}
	cx.RoleModels["review"] = "o4-pro"
	cxOut, _, _, err := RenderDoc(cx)
	if err != nil || strings.Count(cxOut, "review_model =") != 1 || !strings.Contains(cxOut, `review_model = "o4-pro"`) {
		t.Fatalf("codex render err=%v out=%s", err, cxOut)
	}

	// MiniMax Code 0.9.2: defaultAdvisor.{enabled, model, thinking, contextWindow}
	mmSpec, _ := FindSpec("minimax")
	mmRaw := "defaultModel: minimax/MiniMax-M3.1-Flash\nminimaxModelSource: token_plan\n"
	mm := ParseDoc(mmSpec, mmRaw, "", "")
	mmEmptyOut, _, _, _ := RenderDoc(mm)
	if strings.Contains(mmEmptyOut, "defaultAdvisor:") || strings.Contains(mmEmptyOut, "smallModel:") {
		t.Fatalf("expected defaultAdvisor omitted when empty:\n%s", mmEmptyOut)
	}
	mmWithAdv := "defaultModel: minimax/MiniMax-M3.1-Flash\ndefaultAdvisor:\n  enabled: true\n  model: minimax/MiniMax-M4\n  thinking:\n    effort: high\n  contextWindow: 1048576\nminimaxModelSource: token_plan\n"
	mm2 := ParseDoc(mmSpec, mmWithAdv, "", "")
	if mm2.RoleModels["advisor"] != "minimax/MiniMax-M4" {
		t.Fatalf("minimax advisor = %q", mm2.RoleModels["advisor"])
	}
	mm2.RoleModels["advisor"] = "deepseek/deepseek-reasoner"
	mmOut, _, _, err := RenderDoc(mm2)
	if err != nil {
		t.Fatalf("minimax render err: %v", err)
	}
	for _, want := range []string{
		"defaultAdvisor:",
		"  enabled: true",
		"  model: deepseek/deepseek-reasoner",
		"  thinking:",
		"    effort: high",
		"  contextWindow: 1048576",
		"minimaxModelSource: token_plan",
	} {
		if !strings.Contains(mmOut, want) {
			t.Fatalf("minimax render missing %q:\n%s", want, mmOut)
		}
	}
	if strings.Count(mmOut, "defaultAdvisor:") != 1 {
		t.Fatalf("duplicate defaultAdvisor block:\n%s", mmOut)
	}
	mmReload := ParseDoc(mmSpec, mmOut, "", "")
	if mmReload.RoleModels["advisor"] != "deepseek/deepseek-reasoner" {
		t.Fatalf("minimax reload advisor = %q", mmReload.RoleModels["advisor"])
	}

	// MiniMax advisor policy block round-trip.
	mmPolRaw := "defaultModel: minimax/MiniMax-M3.1-Flash\nadvisor:\n  enabled: true\n  mode: proactive\n  reviewSchedule: steps\n  reviewEverySteps: 4\n  reviewIntervalMs: 30000\n  timeoutMs: 120000\n"
	mmPol := ParseDoc(mmSpec, mmPolRaw, "", "")
	if mmPol.EnvVars["minimax.advisor.enabled"] != "true" || mmPol.EnvVars["minimax.advisor.mode"] != "proactive" || mmPol.EnvVars["minimax.advisor.reviewEverySteps"] != "4" {
		t.Fatalf("minimax advisor policy parse mismatch: %+v", mmPol.EnvVars)
	}
	mmPol.EnvVars["minimax.advisor.reviewEverySteps"] = "6"
	mmPol.EnvVars["minimax.defaultAdvisor.contextWindow"] = "512000"
	mmPolOut, _, _, err := RenderDoc(mmPol)
	if err != nil {
		t.Fatalf("minimax policy render err: %v", err)
	}
	for _, want := range []string{"advisor:", "  enabled: true", "  mode: proactive", "  reviewSchedule: steps", "  reviewEverySteps: 6", "  reviewIntervalMs: 30000", "  timeoutMs: 120000", "  contextWindow: 512000"} {
		if !strings.Contains(mmPolOut, want) {
			t.Fatalf("minimax policy render missing %q:\n%s", want, mmPolOut)
		}
	}
	if strings.Count(mmPolOut, "advisor:") != 1 {
		t.Fatalf("duplicate advisor: block:\n%s", mmPolOut)
	}
}

func TestModelOptionsGroupedKeepsAggregatorOwner(t *testing.T) {
	pool := &PoolConfig{
		Providers: []ProviderConfig{
			{
				ID:     "kimi-code-plan-cn",
				Name:   "Kimi For Coding",
				Models: []ModelEntry{{ID: "k3.2-flash"}, {ID: "k3"}},
			},
			{
				ID:     "commandcode",
				Name:   "CommandCode",
				Models: []ModelEntry{{ID: "meta/muse-wonder-1.0"}, {ID: "stepfun/Step-3.7-Flash"}},
			},
		},
	}
	pool.Normalize()
	items := pool.ModelOptionsGrouped()
	if len(items) != 4 {
		t.Fatalf("expected 4 grouped items, got %d: %+v", len(items), items)
	}
	for _, it := range items {
		if strings.HasPrefix(it.ID, "meta/") || strings.HasPrefix(it.ID, "stepfun/") {
			if it.GroupID != "commandcode" || it.GroupName != "CommandCode" {
				t.Fatalf("aggregator model %q mis-grouped as (%q, %q), want commandcode", it.ID, it.GroupID, it.GroupName)
			}
		}
		if strings.HasPrefix(it.ID, "kimi-code-plan-cn/") {
			if it.GroupID != "kimi-code-plan-cn" || it.GroupName != "Kimi For Coding" {
				t.Fatalf("kimi model %q mis-grouped as (%q, %q)", it.ID, it.GroupID, it.GroupName)
			}
		}
	}
}

func TestPoolCanonicalRoleSlotsSyncAndLegacyMigration(t *testing.T) {
	// Legacy small_model migrates cleanly into RoleModels[SlotFast].
	legacy := &PoolConfig{SmallModel: "p/legacy-fast"}
	legacy.Normalize()
	if legacy.RoleModel(SlotFast) != "p/legacy-fast" || legacy.SmallModel != "" {
		t.Fatalf("legacy migration failed: %+v", legacy)
	}

	pool := &PoolConfig{
		DefaultModel: "p/main",
		RoleModels: map[string]string{
			SlotFast:      "p/fast",
			SlotSubagent:  "p/sub",
			SlotAdvisor:   "p/advisor",
			SlotReasoning: "p/reason",
		},
		Providers: []ProviderConfig{
			{
				ID:      "p",
				BaseURL: "https://api.example.com/v1",
				APIKey:  "sk-secret",
				API:     "openai-completions",
				Models:  []ModelEntry{{ID: "main"}, {ID: "fast"}, {ID: "sub"}, {ID: "advisor"}, {ID: "reason"}},
			},
		},
	}
	pool.Normalize()

	// omp: maps all 4 canonical slots while preserving commit/vision.
	ompSpec, _ := FindSpec("omp")
	ompDoc := &Doc{Spec: ompSpec, RoleModels: map[string]string{"commit": "keep/commit", "vision": "keep/vision"}}
	ompDirect := BuildSyncedDoc(ompDoc, pool, ModeDirect)
	if ompDirect.DefaultModel != "p/main" ||
		ompDirect.RoleModels["smol"] != "p/fast" ||
		ompDirect.RoleModels["tiny"] != "p/fast" ||
		ompDirect.RoleModels["task"] != "p/sub" ||
		ompDirect.RoleModels["advisor"] != "p/advisor" ||
		ompDirect.RoleModels["slow"] != "p/reason" ||
		ompDirect.RoleModels["plan"] != "p/reason" ||
		ompDirect.RoleModels["commit"] != "keep/commit" ||
		ompDirect.RoleModels["vision"] != "keep/vision" {
		t.Fatalf("omp direct sync unexpected: def=%q roles=%+v", ompDirect.DefaultModel, ompDirect.RoleModels)
	}
	ompGW := BuildSyncedDoc(ompDoc, pool, ModeGateway)
	if ompGW.DefaultModel != "gotta-gateway/p/main" ||
		ompGW.RoleModels["advisor"] != "gotta-gateway/p/advisor" ||
		ompGW.RoleModels["smol"] != "gotta-gateway/p/fast" {
		t.Fatalf("omp gateway sync unexpected: def=%q roles=%+v", ompGW.DefaultModel, ompGW.RoleModels)
	}

	// minimax gets Advisor (NOT fast!).
	mmSpec, _ := FindSpec("minimax")
	mmGW := BuildSyncedDoc(&Doc{Spec: mmSpec}, pool, ModeGateway)
	if mmGW.RoleModels["advisor"] != "gotta-gateway/p/advisor" {
		t.Fatalf("minimax gateway advisor = %q, want gotta-gateway/p/advisor", mmGW.RoleModels["advisor"])
	}

	// codex review_model gets Advisor (NOT fast!).
	cxSpec, _ := FindSpec("codex")
	cxDirect := BuildSyncedDoc(&Doc{Spec: cxSpec}, pool, ModeDirect)
	if cxDirect.RoleModels["review"] != "p/advisor" {
		t.Fatalf("codex direct review = %q, want p/advisor", cxDirect.RoleModels["review"])
	}

	// claude (!SupportsMulti): direct strips provider prefix, gateway keeps provider/model.
	clSpec, _ := FindSpec("claude")
	clDoc := &Doc{Spec: clSpec, RoleModels: map[string]string{"sonnet": "keep-sonnet"}}
	clDirect := BuildSyncedDoc(clDoc, pool, ModeDirect)
	if clDirect.DefaultModel != "main" ||
		clDirect.RoleModels["subagent"] != "sub" ||
		clDirect.RoleModels["haiku"] != "fast" ||
		clDirect.RoleModels["opus"] != "reason" ||
		clDirect.RoleModels["sonnet"] != "keep-sonnet" {
		t.Fatalf("claude direct sync unexpected: def=%q roles=%+v", clDirect.DefaultModel, clDirect.RoleModels)
	}
	clGW := BuildSyncedDoc(clDoc, pool, ModeGateway)
	if clGW.DefaultModel != "p/main" ||
		clGW.RoleModels["subagent"] != "p/sub" ||
		clGW.RoleModels["haiku"] != "p/fast" ||
		clGW.RoleModels["opus"] != "p/reason" {
		t.Fatalf("claude gateway sync unexpected: def=%q roles=%+v", clGW.DefaultModel, clGW.RoleModels)
	}

	// kimi: secondary gets Subagent.
	kSpec, _ := FindSpec("kimi")
	kGW := BuildSyncedDoc(&Doc{Spec: kSpec}, pool, ModeGateway)
	if kGW.RoleModels["secondary"] != "gotta-gateway/p/sub" {
		t.Fatalf("kimi gateway secondary = %q", kGW.RoleModels["secondary"])
	}
}

func TestPerRoleThinkingEffortRoundTrip(t *testing.T) {
	// MiniMax: defaultAdvisor.thinking.effort
	mmSpec, _ := FindSpec("minimax")
	mmRaw := "defaultModel: minimax/MiniMax-M3.1-Flash\ndefaultAdvisor:\n  enabled: true\n  model: minimax/MiniMax-M4\n  thinking:\n    effort: high\n  contextWindow: 1048576\n"
	mm := ParseDoc(mmSpec, mmRaw, "", "")
	if mm.RoleEfforts["advisor"] != "high" {
		t.Fatalf("minimax advisor effort = %q, want high", mm.RoleEfforts["advisor"])
	}
	mm.RoleEfforts["advisor"] = "xhigh"
	mmOut, _, _, err := RenderDoc(mm)
	if err != nil || strings.Count(mmOut, "thinking:") != 1 || !strings.Contains(mmOut, "effort: xhigh") || !strings.Contains(mmOut, "contextWindow: 1048576") {
		t.Fatalf("minimax effort render err=%v out=%s", err, mmOut)
	}
	mm.RoleEfforts["advisor"] = "default"
	mmCleared, _, _, _ := RenderDoc(mm)
	if strings.Contains(mmCleared, "thinking:") {
		t.Fatalf("expected thinking removed on default effort:\n%s", mmCleared)
	}

	// Kimi: [secondary_model].default_effort
	kSpec, _ := FindSpec("kimi")
	kRaw := "default_model = \"kimi-code/k3\"\n\n[secondary_model]\ndefault_model = \"kimi-code/k3-flash\"\ndefault_effort = \"low\"\n\n[secondary_model.models]\nfast = \"kimi-code/k3-flash\"\n"
	k := ParseDoc(kSpec, kRaw, "", "")
	if k.RoleEfforts["secondary"] != "low" {
		t.Fatalf("kimi secondary effort = %q, want low", k.RoleEfforts["secondary"])
	}
	k.RoleEfforts["secondary"] = "max"
	kOut, _, _, err := RenderDoc(k)
	if err != nil || strings.Count(kOut, "default_effort =") != 1 || !strings.Contains(kOut, `default_effort = "max"`) || !strings.Contains(kOut, "[secondary_model.models]") {
		t.Fatalf("kimi effort render err=%v out=%s", err, kOut)
	}

	// OMP: modelRoles.<role>: provider/model:<effort> (preserving ollama/qwen3:8b tag!)
	ompSpec, _ := FindSpec("omp")
	ompCfg := "modelRoles:\n  default: p/main\n  slow: p/reason:xhigh\n  smol: ollama/qwen3:8b\n  advisor: p/adv:high\n"
	omp := ParseDoc(ompSpec, "", ompCfg, "")
	if omp.RoleModels["slow"] != "p/reason" || omp.RoleEfforts["slow"] != "xhigh" {
		t.Fatalf("omp slow = (%q, %q)", omp.RoleModels["slow"], omp.RoleEfforts["slow"])
	}
	if omp.RoleModels["smol"] != "ollama/qwen3:8b" || omp.RoleEfforts["smol"] != "" {
		t.Fatalf("omp ollama tag wrongly split: (%q, %q)", omp.RoleModels["smol"], omp.RoleEfforts["smol"])
	}
	omp.RoleEfforts["smol"] = "low"
	omp.RoleEfforts["advisor"] = "auto"
	_, ompOut, _, err := RenderDoc(omp)
	if err != nil {
		t.Fatalf("omp render err: %v", err)
	}
	for _, want := range []string{`slow: "p/reason:xhigh"`, `smol: "ollama/qwen3:8b:low"`, "advisor: p/adv"} {
		if !strings.Contains(ompOut, want) {
			t.Fatalf("omp effort render missing %q:\n%s", want, ompOut)
		}
	}
	if strings.Contains(ompOut, "p/adv:high") || strings.Contains(ompOut, "p/adv:auto") {
		t.Fatalf("expected advisor suffix cleared on auto:\n%s", ompOut)
	}
}

func TestFetchRemoteModelsParsesNameAndSupportedEndpoints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/provider/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"object": "list",
			"data": [
				{"id": "claude-sonnet-5-6", "name": "Claude Sonnet 5.6", "context_length": 1000000, "supported_endpoints": ["/messages", "/messages"]},
				{"id": "deepseek/deepseek-v4.1-flash", "name": "DeepSeek V4.1 Flash (latest)", "context_length": 1000000, "supported_endpoints": ["/chat/completions", "/responses", "/messages"]},
				{"id": "anthropic-disp", "display_name": "Anthropic Display", "name": "Ignored Fallback", "context_window": 200000}
			]
		}`))
	}))
	defer srv.Close()

	got, err := FetchRemoteModels(context.Background(), srv.URL+"/provider/v1", "test-key", "openai-completions")
	if err != nil {
		t.Fatalf("FetchRemoteModels: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d models, want 3: %+v", len(got), got)
	}
	byID := map[string]ModelEntry{}
	for _, m := range got {
		byID[m.ID] = m
	}
	cs := byID["claude-sonnet-5-6"]
	if cs.Name != "Claude Sonnet 5.6" || cs.ContextWindow != 1000000 || len(cs.Endpoints) != 1 || cs.Endpoints[0] != "/messages" {
		t.Fatalf("unexpected claude-sonnet-5-6 entry: %+v", cs)
	}
	ds := byID["deepseek/deepseek-v4.1-flash"]
	if ds.Name != "DeepSeek V4.1 Flash (latest)" || len(ds.Endpoints) != 3 {
		t.Fatalf("unexpected deepseek entry: %+v", ds)
	}
	ad := byID["anthropic-disp"]
	if ad.Name != "Anthropic Display" || ad.ContextWindow != 200000 {
		t.Fatalf("expected display_name preferred over name: %+v", ad)
	}
}
