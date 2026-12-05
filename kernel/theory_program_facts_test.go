package kernel

import (
	"encoding/json"
	"strings"
	"testing"
)

const factsTheory = "## FILE: /o/GenerateDriver.lean\n/-!\n# MODULE: generate_driver\nSOURCES: src/program/generate.cpp\nThe driver.\n-/\ndef x : Nat := 1\n" +
	"## FILE: /o/WeightLoader.lean\n/-!\n# MODULE: weight_loader\nSOURCES: src/core/weights.cpp\n-/\n" +
	"## FILE: /o/Pack.lean\n/-!\n# MODULE: canonical_quant_pack\nSOURCES: tools/ref_pack.py, tools/mtp_pack.py\n-/\n"

// 11/29 the dev stage read the reference's source for which program prints tok/s and where it
// reads the model from: a theory conversation's answer is read for modules the theory has, written
// into those modules' sections, and read back by the dev stage from the theory alone
func TestProgramFactsAreReadFromATheoryConversationAndWrittenIntoTheTheory(t *testing.T) {
	mods := theoryModules(factsTheory)
	if len(mods) != 3 || strings.Join(mods[2].Sources, " ") != "tools/ref_pack.py tools/mtp_pack.py" {
		t.Fatalf("%+v", mods)
	}
	answer := "rate: generate_driver\nrate: nosuch_module\nreads: weight_loader canonical_quant_pack\nreads: weight_loader weight_loader\n  reads: generate_driver weight_loader extra\nEINSTEINOS_DONE"
	rate, reads := parseTheoryFacts(answer, mods)
	if strings.Join(rate, " ") != "generate_driver" || len(reads) != 1 || reads[0] != [2]string{"weight_loader", "canonical_quant_pack"} {
		t.Fatalf("%v %v", rate, reads)
	}
	out, n := insertTheoryFacts(factsTheory, "c0nv", rate, reads)
	if n != 2 || !strings.Contains(out, "SOURCES: src/program/generate.cpp\nPROGRAM FACT (the kernel read it from theory conversation c0nv): this module's program prints the rate it generates tokens at\nThe driver.") ||
		!strings.Contains(out, "SOURCES: src/core/weights.cpp\nPROGRAM FACT (the kernel read it from theory conversation c0nv): this module's program reads the model from files the programs of module canonical_quant_pack write\n-/") {
		t.Fatalf("%s", out)
	}
	r2, rd2 := theoryProgramFactsIn(out)
	if strings.Join(r2, " ") != "generate_driver" || len(rd2) != 1 || rd2[0] != [2]string{"weight_loader", "canonical_quant_pack"} {
		t.Fatalf("%v %v", r2, rd2)
	}
	if len(theoryModules(out)) != 3 {
		t.Fatal("a module was lost")
	}
}

// the conversation is asked once: a theory that holds the facts already is returned as it is
func TestATheoryWithItsProgramFactsIsNotAskedAgain(t *testing.T) {
	old := theoryFactsRunner
	defer func() { theoryFactsRunner = old }()
	asked := 0
	theoryFactsRunner = func(int64, string, string) (string, string) { asked++; return "rate: generate_driver", "c1" }
	with, _ := insertTheoryFacts(factsTheory, "c0", []string{"generate_driver"}, nil)
	if got := withTheoryProgramFacts(0, "o/r", "0123456789abcdef", with, "o/nodev"); got != with || asked != 0 {
		t.Fatalf("asked %d", asked)
	}
}

// 11/29 14:51:30 the facts written into generate_driver's section changed its hash and two units
// passed on it ran again: a module's hash and size are those of its text without the facts
func TestProgramFactsLeaveAModulesHashAsItWas(t *testing.T) {
	with, _ := insertTheoryFacts(factsTheory, "c0", []string{"generate_driver"}, [][2]string{{"weight_loader", "canonical_quant_pack"}})
	a := devModulesFromSections(dev_extract_file_sections(factsTheory))
	b := devModulesFromSections(dev_extract_file_sections(with))
	if len(a) == 0 || len(a) != len(b) {
		t.Fatalf("%d %d", len(a), len(b))
	}
	for i := range a {
		if a[i].Hash != b[i].Hash || a[i].Bytes != b[i].Bytes {
			t.Fatalf("%s changed: %+v %+v", a[i].Name, a[i], b[i])
		}
	}
}

// 11/29 15:22:30 the planner's answer and done marker came in a round whose stream broke, two more
// rounds followed, and the last message, "受到。…", was taken: the answer is read from the
// conversation's last message ending with the marker — its fenced block — and not from what the
// tools showed before it
func TestAnAnswerIsReadFromTheMessageThatEndedWithTheDoneMarker(t *testing.T) {
	transcript := "[DATA] ...\n## the previous answer to this question\n```\nop: old u k\n```\nI have read both files.\n```\nop: lm_head.weight pcd bf16_f32_mmvf_kernel\npart: generate_driver: runs the decode loop\npartfile: generate_driver src/driver/generate_cli.cpp\n```\n\nEINSTEINOS_DONE\n\n受到。上一轮内核输出已完成\n受到。无工具调用\n"
	got := answerWithDoneMarker(transcript)
	if !strings.Contains(got, "partfile: generate_driver src/driver/generate_cli.cpp") || strings.Contains(got, "op: old u k") || !strings.HasSuffix(got, "EINSTEINOS_DONE") || strings.Contains(got, "受到") {
		t.Fatalf("%q", got)
	}
	if answerWithDoneMarker("no marker here\n") != "" {
		t.Fatal("an answer without a marker")
	}
}

// 11/30 04:16:20 the planner 520d27d9 wrote its answer and, after it, a short fenced block
// and the done marker; the transcript's fenced block was read, 83 bytes with no line the
// kernel reads. The answer is the assistant's text of that message, its tool output left out.
func TestAnAnswerIsTheAssistantTextOfTheMessageThatEndedWithTheDoneMarker(t *testing.T) {
	text := func(s string) map[string]any { return map[string]any{"type": "text", "text": s} }
	raw, _ := json.Marshal(map[string]any{"chat_messages": []any{
		map[string]any{"sender": "human", "content": []any{text("op: asked u k")}},
		map[string]any{"sender": "assistant", "content": []any{
			text("I read the data."),
			map[string]any{"type": "tool_use", "name": "bash_tool", "input": map[string]any{"command": "cat data.md"}},
			map[string]any{"type": "tool_result", "content": []any{text("## the previous answer to this question\nop: old u k")}},
			text("op: lm_head.weight pcd bf16_f32_mmvf_kernel\npart: generate_driver: runs the decode loop\n\n```\n5 parts\n```\n\nEINSTEINOS_DONE\n"),
		}},
		map[string]any{"sender": "human", "content": []any{text("Continue")}},
		map[string]any{"sender": "assistant", "content": []any{text("受到。上一轮内核输出已完成")}},
	}})
	got := answerWithDoneMarkerRaw(raw)
	if !strings.Contains(got, "part: generate_driver: runs the decode loop") || !strings.Contains(got, "op: lm_head.weight") ||
		strings.Contains(got, "op: old u k") || strings.Contains(got, "op: asked u k") || strings.Contains(got, "受到") ||
		!strings.HasSuffix(got, "EINSTEINOS_DONE") {
		t.Fatalf("%q", got)
	}
	if answerWithDoneMarkerRaw([]byte(`{"chat_messages":[{"sender":"assistant","content":[{"type":"text","text":"no marker"}]}]}`)) != "" ||
		answerWithDoneMarkerRaw([]byte("not json")) != "" {
		t.Fatal("an answer without a marker")
	}
}

// 11/30 02:20:52 the facts were written from theory conversation (no id), and 12/03 11:20:48 the
// theory holding them gave 0 rate programs: a fact line naming its conversation (no id) is read back
func TestAFactLineOfAConversationWithNoIDIsReadBack(t *testing.T) {
	mods := theoryModules(factsTheory)
	rate, reads := parseTheoryFacts("rate: generate_driver\nreads: weight_loader canonical_quant_pack\n", mods)
	out, _ := insertTheoryFacts(factsTheory, "(no id)", rate, reads)
	r2, rd2 := theoryProgramFactsIn(out)
	if strings.Join(r2, " ") != "generate_driver" || len(rd2) != 1 || rd2[0] != [2]string{"weight_loader", "canonical_quant_pack"} {
		t.Fatalf("%v %v", r2, rd2)
	}
	if ps := theoryRatePrograms(out); len(ps) != 1 || ps[0].Target != "generate_driver" || strings.Join(rateSources(ps[0]), " ") != "src/program/generate.cpp" {
		t.Fatalf("%+v", ps)
	}
}
