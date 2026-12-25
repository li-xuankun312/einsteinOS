package claudeweb

// shadow_routes.go — which machine's result of a conversation's command counts, by the kind of
// command it is. The sandbox the conversation runs in has the network the conversation was
// given and no GPU; this machine has the GPUs, the toolchain, the unit's files and the route to
// Axle. Each kind is one key; shadowExecute's branches decide by it, and the note a writeback
// carries when the two machines' exits differ says the reason the kind's entry gives.

import (
	"encoding/json"
	"regexp"
	"strings"
)

// shadowRoute: where a kind of command runs for the result that counts, and why.
type shadowRoute struct {
	Here bool   // this machine's result counts (it runs here); else the sandbox's stands
	Why  string // said in the note when the two machines' exits differ
}

// the kinds of command (shadowClass)
const (
	routeAxle        = "axle"
	routeProbeAxle   = "network_probe_axle"
	routeProbe       = "network_probe"
	routeCurlWget    = "curl_wget"
	routeGit         = "git"
	routeGitWrites   = "git_writes_files"
	routeSSH         = "ssh"
	routeLeanInstall = "lean_install"
	routeTwinRead    = "git_twin_read"
	routeLocal       = "local"
	routeKernelFiles = "kernel_files"
)

// shadowRoutes: each kind of command, and which machine's result of it counts.
var shadowRoutes = map[string]shadowRoute{
	routeKernelFiles: {false, "it touches the kernel's credentials or directories, which are not a conversation's"},
	routeAxle:        {true, "the sandbox has no route to " + axleHost + "; Axle requests are sent from this machine"},
	routeProbeAxle:   {true, "Axle requests are sent from this machine, so its network is the one that reaches " + axleHost},
	routeProbe:       {false, "the network a command reaches is the sandbox's"},
	routeCurlWget:    {false, "the network a command reaches is the sandbox's"},
	routeGit:         {false, "git's network is the sandbox's; this machine keeps a twin of what it cloned"},
	routeGitWrites:   {true, "the files it writes are this machine's, with git's network commands no-ops here"},
	routeSSH:         {false, "the network a command reaches is the sandbox's"},
	routeLeanInstall: {false, "Axle verifies Lean; nothing is installed here"},
	routeTwinRead:    {false, "the sandbox has the whole output of a read inside a clone"},
	routeLocal:       {true, "its files, its toolchain, its GPUs"},
}

// networkProbeRe: commands that ask whether a host resolves or answers, not what it serves.
// 11/30 08:10:44 and 08:10:50 a part ran nslookup, dig and socket.getaddrinfo on axle's host
// after its sandbox's Axle requests had exited 6; each was taken for an Axle request and sent
// through the Axle curl path with its retries.
var networkProbeRe = regexp.MustCompile(`(^|[\s;&|(` + "`" + `])(nslookup|dig|host|ping|traceroute|getent\s+hosts)\s|getaddrinfo|gethostbyname|create_connection\(`)

// shadowClass: the kind of command (a key of shadowRoutes), the kernel's files apart
// (touchesKernel, which needs the directory the command runs from).
func shadowClass(command string) string { return shadowClassScoped(command, command) }

// shadowClassScoped is shadowClass with the probe of the network looked for in probeText alone
// (probeScope): the text of a file a command writes probes nothing.
func shadowClassScoped(command, probeText string) string {
	switch {
	case networkProbeRe.MatchString(probeText) && strings.Contains(command, "axle"):
		return routeProbeAxle
	case networkProbeRe.MatchString(probeText):
		return routeProbe
	case isAxleCommand(command):
		return routeAxle
	case isGitCommand(command) && gitCommandWritesFiles(command):
		return routeGitWrites
	case isGitCommand(command):
		return routeGit
	case strings.Contains(command, "ssh -T ") || strings.Contains(command, "ssh git@"):
		return routeSSH
	case isCurlOrWget(command):
		return routeCurlWget
	case strings.Contains(command, "elan") || strings.Contains(command, "leanprover") ||
		strings.Contains(command, "lean4") || strings.Contains(command, "lean --version"):
		return routeLeanInstall
	}
	return routeLocal
}

// routeWhyOf: the reason the result that counts is this machine's, for a tool call's input.
func routeWhyOf(inputJSON string) string {
	var c struct {
		Command string `json:"command"`
	}
	if json.Unmarshal([]byte(inputJSON), &c) != nil || c.Command == "" {
		return shadowRoutes[routeLocal].Why
	}
	return shadowRoutes[shadowClass(c.Command)].Why
}
