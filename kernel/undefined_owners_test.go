package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 12/11 12:46–12:51 four units failed to link on native_flash_attn_step, called in
// src/kernels/gpu/flash_short.cu and defined in src/native_flash_attn.cu, neither theirs; the
// lines they were given said nothing of whose the files were. Each file is given with the units
// whose port maps write into it, the unit verified marked.
func TestTheLinksMissingFunctionsAreGivenWithWhoseFilesTheyAre(t *testing.T) {
	ws := t.TempDir()
	put := func(f, text string) {
		os.MkdirAll(filepath.Dir(filepath.Join(ws, f)), 0o755)
		os.WriteFile(filepath.Join(ws, f), []byte(text), 0o644)
	}
	put("src/native_flash_attn.cu", "namespace baloon { namespace attn_kernels {\nint native_flash_attn_step(const FlashArgs& a, void* stream) {\n  return 0;\n}\n} }\n")
	put("src/kernels/gpu/flash_short.cu", "int flash_short(const FlashArgs& a, void* stream) {\n  return native_flash_attn_step(a, stream);\n}\n")
	put(".einsteinOS/port/u52d156705c.tsv", "src/kernels/cuda/native_flash_attn.cu\tnative_flash_attn_step\tsrc/native_flash_attn.cu\tnative_flash_attn_step\n")
	put(".einsteinOS/port/uintegration01529aaa82b9.tsv", "missing:attn\t-\tsrc/kernels/gpu/flash_short.cu\tflash_short\n")
	put(".einsteinOS/port/u649794726a.tsv", "src/kernels/f16_bits.hpp\tf16\tinclude/baloon/f16_bits.hpp\tf16\n")
	out := "flash_short.cu:(.text+0x3d2): undefined reference to `baloon::attn_kernels::native_flash_attn_step(baloon::attn_kernels::FlashArgs const&, void*)'\n"
	got := undefinedRefNearFor(ws, "u649794726a", out)
	for _, want := range []string{
		"src/native_flash_attn.cu:2:",
		"the port map of u52d156705c writes into this file",
		"the port map of uintegration01529aaa82b9 writes into this file",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "the unit verified") {
		t.Fatalf("neither file is u649794726a's:\n%s", got)
	}
	if got := undefinedRefNearFor(ws, "u52d156705c", out); !strings.Contains(got, "u52d156705c (the unit verified)") {
		t.Fatalf("the unit's own file:\n%s", got)
	}
}
