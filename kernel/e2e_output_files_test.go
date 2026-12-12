package kernel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAFailedRunsProgramOutputFilesAreSentBack(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "e2e_generate_cli.log")
	body := "backend: gpu-bf16 (Qwen3.5-MoE text model)\npcie_num: 128/256\nerror: baloon::q35::gdn_state_reset(gdn_states_[i], s): invalid argument\n"
	os.WriteFile(log, []byte(body), 0o644)
	if !outputFile(log) || outputFile("/dev/null") || outputFile("pipe:[123]") || outputFile(dir) {
		t.Fatal("outputFile")
	}
	procs := []ProcSeen{
		{PID: 7, Exe: "/usr/bin/bash", Cmdline: "bash e2e.sh"},
		{PID: 9, Exe: "/tmp/v/build/generate_cli", Cmdline: "generate_cli --model /tmp/model", Outputs: []string{log, log + " (deleted)"}},
	}
	out := "e2e: MODEL_DIR=/tmp/model\ne2e: generate_cli --model starting ...\n"
	got := e2eOutputFilesText(procs, out)
	if !strings.Contains(got, "gdn_state_reset(gdn_states_[i], s): invalid argument") || !strings.Contains(got, "pid 9 /tmp/v/build/generate_cli") || strings.Count(got, log) != 1 {
		t.Fatalf("%q", got)
	}
	if e2eOutputFilesText(procs, out+body) != "" {
		t.Fatal("a file whose text the run's output already holds is sent again")
	}
}
