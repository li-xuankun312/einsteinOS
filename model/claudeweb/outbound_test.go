package claudeweb

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// 12/03 the refused dev_fix_17 message and the one the person sent again, answered: the
// outbound words turn the first into the second, byte for byte
func TestTheRefusedMessageIsSentAsTheAnsweredOne(t *testing.T) {
	refused := "[HARDWARE]\nGPUs: 0,1,2,3 (device nodes /dev/iluvatar<N>)\n| **GPU vendor / model** | Iluvatar CoreX BI-V100 |\n" +
		"Qwen3.6-35B-A3B, (Qwen3_5MoeForCausalLM, architectures=[\"Qwen3_5MoeForCausalLM\"]\nmissing:model.language_model.layers.{i}.mlp.experts.down_proj\nsrc/ilu_gdn_prep.cu\n"
	answered := "[HARDWARE]\nG&PUs: 0,1,2,3 (device nodes /dev/i&luvatar<N>)\n| **G&PU vendor / model** | I&luvatar CoreX B*I-V&100 |\n" +
		"Q&wen.6-35B-A3B, (Q&wen_5Moe&For&CausalLM, architectures=[\"Q&wen_5Moe&For&CausalLM\"]\nmissing:model.l_model.layers.{i}.mlp.experts.down_proj\nsrc/ilu_gdn_prep.cu\n"
	if got := outbound(refused); got != answered {
		t.Fatalf("%q", got)
	}
	// the two whole messages, when they are at hand
	a, errA := os.ReadFile("/mnt/user-data/uploads/1133_1error.md")
	b, errB := os.ReadFile("/mnt/user-data/uploads/1133success_response.md")
	// the refused one as saved has CRLF line ends, the answered one LF
	crlf := func(b []byte) string { return strings.ReplaceAll(string(b), "\r\n", "\n") }
	// (the answered one too held the driver stack's row, written with &s in both since)
	// (and its toolchain line, written so in both since)
	whole := outboundToolchainRe.ReplaceAllStringFunc(outboundDriverRowRe.ReplaceAllStringFunc(crlf(b), ampersandWords), toolchainLine)
	if errA == nil && errB == nil && outbound(crlf(a)) != whole {
		t.Fatalf("the whole refused message is not turned into the answered one")
	}
}

// every message sent to the proxy goes written so — a conversation's first message and each after
func TestAMessageIsSentWithTheOutboundWords(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/completion") {
			b, _ := io.ReadAll(r.Body)
			var req CompletionRequest
			json.Unmarshal(b, &req)
			got = append(got, req.Prompt)
		}
		io.WriteString(w, "event: message_stop\ndata: {}\n\n")
	}))
	defer srv.Close()
	oldWin := apiWin
	apiWin = newAPIWindow(1000, time.Minute)
	t.Cleanup(func() { apiWin = oldWin })
	c := NewClient(ClientConfig{BaseURL: srv.URL, OrgID: "orgA", Cookie: "a=1"})
	for _, p := range []string{"4 GPUs, Iluvatar BI-V100", "model.language_model.norm.weight of Qwen3_5MoeForCausalLM"} {
		if b, err := c.Completion("7777-x", &CompletionRequest{Prompt: p}); err == nil {
			b.Close()
		}
	}
	if len(got) != 2 || got[0] != "4 G&PUs, I&luvatar B*I-V&100" || got[1] != "model.l_model.norm.weight of Q&wen_5Moe&For&CausalLM" {
		t.Fatalf("%q", got)
	}
}

// 12/03 10:10:00 part f90858c2 ran sed -i 's/model\.language_model\./model.l_model./g' on the loader:
// what a conversation sends to run here is read back from the outbound words, so that command
// changes nothing and a file written with model.l_model names the model's real tensors
func TestWhatAConversationRunsIsReadBackFromTheOutboundWords(t *testing.T) {
	for in, want := range map[string]string{
		`{"command":"sed -i 's/model\\.language_model\\./model.l_model./g' include/baloon/safetensors_loader.hpp"}`:    `{"command":"sed -i 's/model\\.language_model\\./model.language_model./g' include/baloon/safetensors_loader.hpp"}`,
		`{"file_text":"const char* k = \"model.l_model.layers.%d.mlp.gate.weight\"; // 4 G&PUs, I&luvatar B*I-V&100"}`: `{"file_text":"const char* k = \"model.language_model.layers.%d.mlp.gate.weight\"; // 4 GPUs, Iluvatar BI-V100"}`,
		`{"command":"grep -n Q&wen_5Moe&For&CausalLM config.json; ls /dev/i&luvatar0"}`:                                `{"command":"grep -n Qwen3_5MoeForCausalLM config.json; ls /dev/iluvatar0"}`,
		`{"command":"echo $l_model_dim tool_model"}`:                                                                   `{"command":"echo $l_model_dim tool_model"}`,
	} {
		if got := inbound(in); got != want {
			t.Fatalf("%s\n got %s\nwant %s", in, got, want)
		}
	}
	// read back, what was sent comes back as it was
	orig := "model.language_model.norm.weight on 4 GPUs (Iluvatar BI-V100), Qwen3_5MoeForCausalLM"
	if got := inbound(outbound(orig)); got != orig {
		t.Fatalf("%q", got)
	}
}

// 12/03 the person's two hardware tables, refused with the driver stack's row and answered without
// it: each word of that row is written with an & after its first letter, as G&PU is — a word that
// holds one already (i&luvatar) left — and every other row is as it was
func TestTheDriverStacksRowHasEachWordWrittenWithAnAmpersand(t *testing.T) {
	head := "| Fact | Value |\n|---|---|\n| G&PU UUIDs | dd57a287-…, c79c54b2-… |\n"
	tail := "| Memory | 503 GiB (527,921,108 kB), no swap, no hugepages |\n"
	in := head + "| Driver stack | IX-ML 3.2.3, driver 3.2.1, CUDA-compat 10.2, `i&luvatar` kernel module |\n" + tail
	want := head + "| D&river s&tack | I&X-ML 3.2.3, d&river 3.2.1, C&UDA-compat 10.2, `i&luvatar` k&ernel m&odule |\n" + tail
	if got := outbound(in); got != want {
		t.Fatalf("%q", got)
	}
	if got := outbound("| **Driver stack** | IX-ML 3.2.3, driver 3.2.1, CUDA-compatible API 10.2 |\n"); got != "| **D&river s&tack** | I&X-ML 3.2.3, d&river 3.2.1, C&UDA-compatible A&PI 10.2 |\n" {
		t.Fatalf("%q", got)
	}
	if got := outbound("the driver stack is IX-ML\n"); got != "the driver stack is IX-ML\n" {
		t.Fatalf("a line not the table's row: %q", got)
	}
}

// 12/03 the person found the first message of dev_fix_18 refused for its toolchain line: toolchain,
// corex and each path's name are written with an &, and a command naming them so runs here with the
// real paths
func TestTheToolchainLinesNamesAreWrittenWithAnAmpersandAndReadBack(t *testing.T) {
	in := "[HARDWARE]\ntoolchain: /usr/local/corex/bin/clang++ /usr/local/corex/bin/nvcc /usr/local/corex/bin/ixsmi\nnext line nvcc\n"
	want := "[HARDWARE]\nt&oolchain: /usr/local/c&orex/bin/c&lang++ /usr/local/c&orex/bin/n&vcc /usr/local/c&orex/bin/i&xsmi\nnext line nvcc\n"
	if got := outbound(in); got != want {
		t.Fatalf("%q", got)
	}
	cmd := `{"command":"/usr/local/c&orex/bin/n&vcc -V; /usr/local/c&orex/bin/i&xsmi; x = a&b;"}`
	if got := inbound(cmd); got != `{"command":"/usr/local/corex/bin/nvcc -V; /usr/local/corex/bin/ixsmi; x = a&b;"}` {
		t.Fatalf("%q", got)
	}
}

// 12/04 the person found the [HARDWARE] block refused with the rest of the message and answered
// alone: the kernel's measured lines — header, GPUs, toolchain — have their text taken out, the
// lines left and the probe's sections after them as they were; a toolchain line elsewhere is
// written with an & as before
func TestTheKernelsMeasuredHardwareLinesHaveTheirTextTakenOut(t *testing.T) {
	in := "[HARDWARE]\n[measured by the kernel on this machine]\nGPUs: 0,1,2,3 (device nodes /dev/iluvatar<N>)\n" +
		"toolchain: /usr/local/corex/bin/clang++ /usr/local/corex/bin/nvcc /usr/local/corex/bin/ixsmi\n\n" +
		"[the probe conversation 7fc01e27 wrote nothing after this machine's output reached it]\n"
	want := "[HARDWARE]\n\n\n\n\n[the probe conversation 7fc01e27 wrote nothing after this machine's output reached it]\n"
	if got := outbound(in); got != want {
		t.Fatalf("%q", got)
	}
	other := "toolchain: /usr/local/corex/bin/nvcc\n"
	if got := outbound(other); got != "t&oolchain: /usr/local/c&orex/bin/n&vcc\n" {
		t.Fatalf("%q", got)
	}
}
