package kernel

import "sync"

// gpuStageMu: held by a test.sh run on this machine's GPUs, and by a run of a copy with a
// kernel's body skipped (gpu_mutation.go): with verifications running beside each other
// (EINSTEINOS_VERIFY_AT_ONCE), their builds run at once and their GPU tests one after another,
// as a verification's own copies always were (ac70e28e: never a test beside another on the
// shared GPUs). 11/24–11/25 router_top10_wave_kernel brought the machine down twice in one
// test; two tests on the same devices at once are not what any test was verified alone in.
var gpuStageMu sync.Mutex

// onGPUs runs f holding the GPUs' test stage.
func onGPUs(f func()) {
	gpuStageMu.Lock()
	defer gpuStageMu.Unlock()
	f()
}
