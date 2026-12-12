package kernel

import (
	"testing"
	"time"
)

func TestADirectionProgressesWhenItsRunnerLaunchesAKernelForMoreTensorGroups(t *testing.T) {
	perUnit := map[string][]string{"pcd027bc02f": {"rms_norm_weighted_kernel", "weighted_rms_norm"}}
	gs := map[string][]string{"input_layernorm.weight": {"rms_norm_weighted_kernel"}, "q_norm.weight": {"weighted_rms_norm"}}
	br := EvalBenchRun{ModelBytes: 100, RunnerGroups: gs, Loaders: []E2ELoader{{PID: 9, Port: true, Weights: 26, TookBytes: 100, PortKernels: []string{"rms_norm_weighted_kernel"}}}}
	m := measureDirection(br, perUnit, 0)
	if m.Groups != 1 || m.GroupsOf != 2 {
		t.Fatalf("%+v", m)
	}
	b := &DirectionBook{Dirs: map[string]*DirectionStat{}}
	at := time.Now()
	for i := 0; i < 3; i++ {
		b.noteDirection("build/generate_cli", "integration_e2e_loader_not_port", at, m)
	}
	if !b.Dirs["build/generate_cli"].Closed() {
		t.Fatal("three runs with no progress and the direction is open")
	}
	b = &DirectionBook{Dirs: map[string]*DirectionStat{}}
	b.noteDirection("build/generate_cli", "integration_e2e_loader_not_port", at, m)
	b.noteDirection("build/generate_cli", "integration_e2e_loader_not_port", at, m)
	br.Loaders[0].PortKernels = append(br.Loaders[0].PortKernels, "weighted_rms_norm")
	d, progressed := b.noteDirection("build/generate_cli", "integration_e2e_loader_not_port", at, measureDirection(br, perUnit, 0))
	if !progressed || d.Closed() || d.BestGroups != 2 || d.Budget != 2*directionLength() {
		t.Fatalf("%v %+v", progressed, d)
	}
}
