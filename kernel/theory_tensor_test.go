package kernel

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const theoryTensorSample = "## FILE: core/norm.lean\n# MODULE: core_norm\nSOURCES: src/core/norm.cpp\n" +
	"/-- RMS normalisation of a row, the weight applied as (1 + w i). -/\n" +
	"def rmsNorm (x w : Vec n) (eps : Float) : Vec n := fun i => x i / rms x eps * (1 + w i)\n" +
	"theorem rmsNorm_unit_weight : rmsNorm x 0 eps = x / rms x eps := by simp\n" +
	"## FILE: core/layer.lean\n# MODULE: core_layer\nSOURCES: src/core/layer.cpp\n" +
	"def layerOut (h : Vec n) := h + mlp (rmsNorm h postAttentionLayernorm eps)\n" +
	"## FILE: core/attn.lean\n# MODULE: core_attn\nSOURCES: src/core/attn.cpp\n" +
	"def attention (q k v : Mat) := softmax (q * kᵀ) * v\n"

// 12/07 09:09:08 and 11:54:34 build/gen_run12 stopped on its own check of the model's norm weights
// and no text said what the theory says of them: the theory's modules naming the tensor are given,
// by module name, with the lines that name it.
func TestAFailedRunNamingATensorIsGivenWhatTheTheorySaysOfIt(t *testing.T) {
	tensors := []string{"model.language_model.norm.weight", "model.language_model.layers.33.post_attention_layernorm.weight", "model.language_model.layers.33.mlp.gate.weight"}
	out := "error: load_model: model.language_model.norm.weight: stored values have mean 1.627906, centred near 1, not 0; the (1+w) fold would double the scale"
	got := theoryTensorText(theoryTensorSample, out, tensors)
	for _, w := range []string{
		"[WHAT THE THEORY SAYS OF THE TENSOR(S) THE RUN'S OUTPUT NAMES — measured from the theory on the dev branch",
		"  model.language_model.norm.weight — the theory's lines naming \"norm\":\n    module core_norm, 3 line(s):\n      /-- RMS normalisation of a row, the weight applied as (1 + w i). -/\n      def rmsNorm (x w : Vec n) (eps : Float) : Vec n := fun i => x i / rms x eps * (1 + w i)\n",
		"    module core_layer, 1 line(s):\n      def layerOut (h : Vec n) := h + mlp (rmsNorm h postAttentionLayernorm eps)\n",
	} {
		if !strings.Contains(got, w) {
			t.Fatalf("missing %q in:\n%s", w, got)
		}
	}
	if strings.Contains(got, "core_attn") || strings.Contains(got, "SOURCES") || strings.Contains(got, "src/core") {
		t.Fatalf("a module not naming it, or the reference's paths:\n%s", got)
	}
	// the component whole first: post_attention_layernorm found as postAttentionLayernorm
	got = theoryTensorText(theoryTensorSample, "error: load_model: model.language_model.layers.33.post_attention_layernorm.weight: mean 0.514001", tensors)
	if !strings.Contains(got, "the theory's lines naming \"postattentionlayernorm\":\n    module core_layer, 1 line(s):") || strings.Contains(got, "core_norm") {
		t.Fatalf("%s", got)
	}
	// none named
	got = theoryTensorText(theoryTensorSample, "x model.language_model.layers.33.mlp.gate.weight y", tensors)
	if !strings.Contains(got, "model.language_model.layers.33.mlp.gate.weight — no line of the theory names any of \"gate\"") {
		t.Fatalf("%s", got)
	}
	if theoryTensorText(theoryTensorSample, "error: nothing named", tensors) != "" || theoryTensorText("", out, tensors) != "" {
		t.Fatal("no tensor named, or no theory")
	}
}

func TestATensorIsLookedForUnderItsComponentThenItsWords(t *testing.T) {
	got := tensorNameWords("model.language_model.layers.33.post_attention_layernorm.weight")
	if strings.Join(got, " ") != "postattentionlayernorm attention layernorm post" {
		t.Fatalf("%v", got)
	}
	if got := tensorNameWords("model.language_model.norm.weight"); strings.Join(got, " ") != "norm" {
		t.Fatalf("%v", got)
	}
}

func TestTheTensorsAnOutputNamesAreWholeNames(t *testing.T) {
	names := []string{"lm_head.weight", "model.norm.weight", "model.layers.1.norm.weight"}
	got := outputTensors("x model.layers.1.norm.weight: bad; then lm_head.weight. and model.norm.weights", names)
	if strings.Join(got, " ") != "model.layers.1.norm.weight lm_head.weight" {
		t.Fatalf("%v", got)
	}
}

// the integration unit's failed run is given it against the theory its planner was given and
// the tensors of the model the run was given
func TestAnIntegrationUnitsFailedRunIsGivenTheTheorysLines(t *testing.T) {
	model := t.TempDir()
	head := []byte(`{"model.language_model.norm.weight":{"dtype":"BF16","shape":[2],"data_offsets":[0,4]}}`)
	var b []byte
	b = binary.LittleEndian.AppendUint64(b, uint64(len(head)))
	b = append(append(b, head...), 0, 0, 0, 0)
	os.WriteFile(filepath.Join(model, "model.safetensors"), b, 0o644)
	os.WriteFile(filepath.Join(model, "config.json"), []byte(`{"architectures":["Qwen3_5MoeForCausalLM"]}`), 0o644)
	RegisterIntegrationTheory("uthr", theoryTensorSample)
	defer RegisterIntegrationTheory("uthr", "")
	out := "error: load_model: model.language_model.norm.weight: stored values have mean 1.627906"
	if got := integrationTheoryTensorText("uthr", out, model); !strings.Contains(got, "module core_norm, 3 line(s)") {
		t.Fatalf("%q", got)
	}
	if got := integrationTheoryTensorText("uother", out, model); got != "" {
		t.Fatalf("a unit with no theory registered: %q", got)
	}
}
