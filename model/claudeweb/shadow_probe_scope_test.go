package claudeweb

import "testing"

// 12/13 07:55:30 u4a7e1aef92's build.sh, written with create_file, was not written here for a
// word of its text the probe pattern takes for a command; the unit failed for "no build.sh was
// written" at 08:00:49. At 07:49:31 and 07:49:35 two str_replace edits of u25c78c49e6 were dropped.
func TestAFileWrittenOrAHereDocumentIsNotAProbeOfTheNetwork(t *testing.T) {
	build := "#!/bin/bash\nset -e\n# == host tests ==\nclang++ tests/k50_u4a7/test_u4a7_host.cpp -o /tmp/t\n"
	createCmd := "mkdir -p \"$(dirname 'b.sh')\" && cat > 'b.sh' << 'SHADOWEOF'\n" + build + "\nSHADOWEOF"
	if c := shadowClassScoped(createCmd, probeScope("create_file", createCmd)); c == routeProbe {
		t.Errorf("create_file taken for a probe")
	}
	if c := shadowClassScoped("python3 -c 'x' # host lookup", probeScope("str_replace", "python3 -c 'x' # host lookup")); c == routeProbe {
		t.Errorf("str_replace taken for a probe")
	}
	bashHere := "cd /home/claude/baloon-u4a7e1aef92 && cat > .einsteinOS/verify/u4a7e1aef92/build.sh << 'EOF'\n# host tests\nping -c1 x || true\nEOF\nchmod +x .einsteinOS/verify/u4a7e1aef92/build.sh"
	if c := shadowClassScoped(bashHere, probeScope("bash_tool", bashHere)); c == routeProbe {
		t.Errorf("a here-document's body taken for a probe")
	}
	// a probe the command itself runs still is one
	for _, c := range []string{"ping -c1 github.com", "cat > a << EOF\nx\nEOF\nnslookup api.github.com", "cd x && host github.com"} {
		if got := shadowClassScoped(c, probeScope("bash_tool", c)); got != routeProbe {
			t.Errorf("%q: %s", c, got)
		}
	}
	if got := withoutHeredocBodies("a <<-END\n\tbody host x\n\tEND\nb"); got != "a <<-END\n\tEND\nb" {
		t.Errorf("%q", got)
	}
}

// 12/24 19:16:05 to 19:26:56 nine commands of u7fb2c42158's conversation, fixing its build.sh, were
// not run here for a probe word in a comment or a sed script; the kernel saw no change three times.
func TestACommentOrASingleQuotedWordIsNotAProbeOfTheNetwork(t *testing.T) {
	for _, c := range []string{
		"cd /home/claude/baloon-u7fb2c42158\n# host compile of load_main.cpp needs the corex include\nsed -i 's|HFLAGS=|HFLAGS=\"-I$COREX/include\" |' .einsteinOS/verify/u7fb2c42158/build.sh",
		"sed -i 's/ping -c1 x/true/' a.sh",
		"echo 'host x' > notes.txt",
	} {
		if got := shadowClassScoped(c, probeScope("bash_tool", c)); got == routeProbe {
			t.Errorf("%q taken for a probe", c)
		}
	}
	for _, c := range []string{"ping -c1 github.com # check", "bash -c \"x; host github.com\"", "x=1; dig api.github.com", "python3 -c 'import socket; socket.getaddrinfo(\"h\", 1)'"} {
		if got := shadowClassScoped(c, probeScope("bash_tool", c)); got != routeProbe {
			t.Errorf("%q: %s", c, got)
		}
	}
	if got := withoutCommentsAndSingleQuoted("a 'b # c' # d\ne \"f # g\""); got != "a '' \ne \"f # g\"" {
		t.Errorf("%q", got)
	}
}
