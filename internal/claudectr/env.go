package claudectr

import (
	"path/filepath"
	"strings"
)

// allowed is whether a variable of a run's goes into its container. Only
// what magpie sets for Claude Code and its helpers does, and the proxy:
// the rest of magpie's environment is this machine's (TERM_PROGRAM, TMPDIR,
// SSH_*, a Mac's __CF* and XPC_*), and HOME, USER, PATH, LANG, TZ and SHELL
// are the container's own, set as it was made.
func allowed(name string) bool {
	if name == ShimEnv || name == RunEnv || name == LoginEnv {
		return false
	}
	for _, p := range []string{"CLAUDE_", "DISABLE_", "MAGPIE_CLAUDE_"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	switch name {
	case "ANTHROPIC_BETAS", "DO_NOT_TRACK", "ENABLE_CLAUDEAI_MCP_SERVERS", "IS_SANDBOX",
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
		"http_proxy", "https_proxy", "all_proxy", "no_proxy":
		return true
	}
	return false
}

// dockerOwn are the variables the docker CLI itself reads, kept in its
// own environment and never passed into the container.
var dockerOwn = []string{"PATH", "HOME", "USER", "LOGNAME", "TMPDIR", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "SSH_AUTH_SOCK",
	"DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY", "DOCKER_API_VERSION"}

// split is env as the run's docker exec takes it: the names to pass with
// -e NAME, their values (in a container's paths) in the docker CLI's own
// environment beside what the CLI reads itself. No value is ever on the
// command line, which docker events and ps show (T-304 spike, 4).
func split(env []string, ms []Map) (names, cli []string) {
	var own []string
	for _, e := range env {
		k, v, ok := strings.Cut(e, "=")
		if !ok || k == "" {
			continue
		}
		switch {
		case allowed(k):
			c, ok := mapPath(ms, v)
			if !ok && filepath.IsAbs(v) {
				// a path of this machine's that the container hasn't
				// (CLAUDE_CODE_TMPDIR set on the host): left out
				continue
			}
			if !ok {
				c = v
			}
			names = append(names, k)
			cli = append(cli, k+"="+c)
		case isDockerOwn(k):
			own = append(own, e)
		}
	}
	return names, append(own, cli...)
}

func isDockerOwn(k string) bool {
	for _, o := range dockerOwn {
		if k == o {
			return true
		}
	}
	return false
}

// rewriteJSON is a --mcp-config's JSON with the host paths in it as the
// container sees them. Only magpie's own JSON is: a caller's (a
// --json-schema) is passed as it is.
func rewriteJSON(v string, ms []Map) string {
	for _, m := range ms {
		// quoted, a whole path or one inside the folder
		v = strings.ReplaceAll(v, `"`+m.Host+`"`, `"`+m.Ctr+`"`)
		v = strings.ReplaceAll(v, `"`+m.Host+`/`, `"`+m.Ctr+`/`)
	}
	return v
}
