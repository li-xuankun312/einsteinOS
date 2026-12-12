package kernel

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestAWeightFilesMappingIsTakenInAtItsSize(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "model-00001-of-00026.safetensors")
	b := filepath.Join(dir, "model-00002-of-00026.safetensors")
	os.WriteFile(a, make([]byte, 8<<20), 0o644)
	os.WriteFile(b, make([]byte, 4<<20), 0o644)
	smaps := fmt.Sprintf(`7f0000000000-7f0000800000 r--s 00000000 08:01 11 %[1]s
Size:               8192 kB
Rss:                 256 kB
7f0001000000-7f0001400000 r--s 00000000 08:01 12 %[2]s
Size:               4096 kB
Rss:                 128 kB
7f0002000000-7f0002400000 r--s 00000000 08:01 12 %[2]s
Size:               4096 kB
Rss:                  64 kB
7f0003000000-7f0003100000 rw-p 00000000 00:00 0 [heap]
Size:               1024 kB
Rss:                1024 kB
7f0004000000-7f0004100000 r--p 00000000 08:01 13 /usr/lib/libc.so.6
Size:               1024 kB
Rss:                1024 kB
`, a, b)
	proc := t.TempDir()
	os.WriteFile(filepath.Join(proc, "smaps"), []byte(smaps), 0o644)
	rss, size := procMappedWeight(proc)
	if rss != (256+128+64)<<10 {
		t.Fatalf("rss %d", rss)
	}
	if size != (8+4)<<20 {
		t.Fatalf("size %d: each file at most its own size", size)
	}
	if procMappedWeightRss(proc) != rss {
		t.Fatal("procMappedWeightRss")
	}
	if r, s := procMappedWeight(t.TempDir()); r != 0 || s != 0 {
		t.Fatal("no smaps")
	}
}
