package claudeweb

import "testing"

// a package install is the sandbox's, never run here. 12/04 12:30:04 to 12:38:37 the gdn part's
// commands ran pip install --break-system-packages nvidia-cuda-nvcc-cu12 and three more nvidia
// packages and apt-get install clang on this machine, and 1492 files of its Python packages
// changed while the unit's build.sh and test.sh ran.
func TestAPackageInstallIsNotRunHere(t *testing.T) {
	for _, c := range []string{
		"cd /tmp; pip install -q --break-system-packages nvidia-cuda-nvcc-cu12==12.4.131 nvidia-cuda-runtime-cu12==12.4.127 2>&1 | tail -1",
		"pip install -q --break-system-packages nvidia-curand-cu12==10.3.5.147 2>&1|tail -1; cp -rn /usr/local/lib/python3.12/dist-packages/nvidia/curand/include/* /opt/cuda/include/",
		"(apt-get update -q >/dev/null 2>&1; apt-get install -y -q clang 2>&1 | tail -1); which clang++",
		"which clang clang++ || (apt-get install -y -q clang >/dev/null 2>&1; which clang++)",
		"python3 -m pip install numpy",
		"sudo PIP_NO_CACHE_DIR=1 pip3 install torch",
		"conda install -y -c conda-forge go",
	} {
		if packageInstall(c) == "" {
			t.Errorf("not recognized: %q", c)
		}
	}
	for _, c := range []string{
		"pip list | grep nvidia",
		"pip show nvidia-cuda-nvcc-cu12",
		"apt-get update -q",
		"grep -n 'pip install' README.md",
		"cat install.sh",
		"bash .einsteinOS/verify/uintegration01529aaa82b9/build.sh 2>&1 | tail -60",
	} {
		if m := packageInstall(c); m != "" {
			t.Errorf("not an install: %q (%q)", c, m)
		}
	}
}
