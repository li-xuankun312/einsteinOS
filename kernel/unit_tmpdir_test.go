package kernel

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// 12/12 u5e0736f9b8's conversation and the kernel's verification of u8d6745405d each ran
// u2e9aa362e3's build.sh here at once, both writing ${TMPDIR:-/tmp}/baloon_u2e9_prev; u8d6745405d's
// failed to compile on an output file of that directory gone.
func TestEachUnitsVerificationRunsItsScriptsWithATmpdirOfItsOwn(t *testing.T) {
	a, b := unitTmpEnv("u8d6745405d"), unitTmpEnv("u5e0736f9b8")
	defer os.RemoveAll(unitTmpDir("u8d6745405d"))
	defer os.RemoveAll(unitTmpDir("u5e0736f9b8"))
	if a == "" || a == b || unitTmpEnv("u8d6745405d") != a {
		t.Fatalf("envs: %q %q", a, b)
	}
	out, err := exec.Command("bash", "-c", a+`echo "${TMPDIR:-/tmp}/baloon_u2e9_prev"`).Output()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.TrimSpace(string(out))
	if got == "/tmp/baloon_u2e9_prev" || !strings.HasPrefix(got, unitTmpDir("u8d6745405d")) {
		t.Errorf("a script's ${TMPDIR:-/tmp} is %q", got)
	}
	if fi, err := os.Stat(unitTmpDir("u8d6745405d")); err != nil || !fi.IsDir() {
		t.Errorf("the directory is not made: %v", err)
	}
	if env := devVerifyEnvISA("", nil) + unitTmpEnv("u1"); !strings.Contains(env, "export TMPDIR=") {
		t.Errorf("env: %q", env)
	}
	os.RemoveAll(unitTmpDir("u1"))
}

func TestAVerificationsBuildShSeesTheUnitsOwnTmpdir(t *testing.T) {
	bootKernel()
	ws := t.TempDir()
	write(t, ws, ".einsteinOS/verify/u_tmp1/build.sh", "echo \"$TMPDIR\" > tmpdir.txt\n")
	write(t, ws, ".einsteinOS/verify/u_tmp1/test.sh", "exit 0\n")
	defer os.RemoveAll(unitTmpDir("u_tmp1"))
	res := runUnitVerifyWith(ws, "u_tmp1", "", UnitRequirements{}, []string{".einsteinOS/verify/u_tmp1/build.sh"}, 30e9, 30e9)
	t.Logf("compile=%s smoke=%s", res.Compile, res.Smoke)
	b, err := os.ReadFile(ws + "/tmpdir.txt")
	if err != nil {
		t.Fatalf("build.sh did not run: %v", err)
	}
	if got := strings.TrimSpace(string(b)); got != unitTmpDir("u_tmp1") {
		t.Errorf("build.sh's TMPDIR: %q", got)
	}
}
