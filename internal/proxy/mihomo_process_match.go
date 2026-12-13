package proxy

import (
	"context"
	"net"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"time"
)

type mihomoProcessInfo struct {
	PID         int    `json:"pid"`
	Name        string `json:"name"`
	CommandLine string `json:"command_line"`
}

func matchesInstanceMihomoProcess(procs []mihomoProcessInfo, runtimeDir, configPath string) bool {
	targetDir := normalizeComparablePath(runtimeDir)
	var targetConfigs []string
	if cleanCfg := normalizeComparablePath(configPath); cleanCfg != "" {
		targetConfigs = append(targetConfigs, cleanCfg)
		if abs, err := filepath.Abs(configPath); err == nil {
			if normAbs := normalizeComparablePath(abs); normAbs != "" && normAbs != cleanCfg {
				targetConfigs = append(targetConfigs, normAbs)
			}
		}
	}
	if targetDir == "" && len(targetConfigs) == 0 {
		return false
	}

	for _, proc := range procs {
		if !isAllowedMihomoExecutableName(proc.Name) {
			continue
		}
		if strings.TrimSpace(proc.CommandLine) == "" {
			continue
		}
		procDir, procCfg, isPipeMode := parseMihomoCommandLinePaths(proc.CommandLine)
		if isPipeMode {
			continue
		}
		if targetDir != "" && procDir != "" && normalizeComparablePath(procDir) == targetDir {
			return true
		}
		if procCfg != "" {
			normProcCfg := normalizeComparablePath(procCfg)
			for _, tc := range targetConfigs {
				if normProcCfg == tc {
					return true
				}
			}
		}
	}
	return false
}

func parseMihomoCommandLinePaths(cmdLine string) (workDir, configPath string, isPipeMode bool) {
	args := splitWindowsCommandLine(cmdLine)
	for i := 1; i < len(args); i++ {
		arg := args[i]
		lower := strings.ToLower(arg)
		switch {
		case lower == "--ext-ctl-pipe" || lower == "-ext-ctl-pipe" ||
			strings.HasPrefix(lower, "--ext-ctl-pipe=") || strings.HasPrefix(lower, "-ext-ctl-pipe="):
			isPipeMode = true
		case (arg == "-d" || arg == "--directory") && i+1 < len(args):
			workDir = args[i+1]
			i++
		case strings.HasPrefix(arg, "-d="):
			workDir = strings.TrimPrefix(arg, "-d=")
		case strings.HasPrefix(arg, "--directory="):
			workDir = strings.TrimPrefix(arg, "--directory=")
		case (arg == "-f" || arg == "--config") && i+1 < len(args):
			configPath = args[i+1]
			i++
		case strings.HasPrefix(arg, "-f="):
			configPath = strings.TrimPrefix(arg, "-f=")
		case strings.HasPrefix(arg, "--config="):
			configPath = strings.TrimPrefix(arg, "--config=")
		}
	}
	return workDir, configPath, isPipeMode
}

// splitWindowsCommandLine parses a Windows process command line into argv tokens
// following CommandLineToArgvW quoting rules.
func splitWindowsCommandLine(cmd string) []string {
	var args []string
	var cur strings.Builder
	inQuotes := false
	hasToken := false
	n := len(cmd)

	for i := 0; i < n; {
		ch := cmd[i]
		if !inQuotes && (ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n') {
			if hasToken {
				args = append(args, cur.String())
				cur.Reset()
				hasToken = false
			}
			i++
			continue
		}
		hasToken = true
		if ch == '\\' {
			bsCount := 0
			for i < n && cmd[i] == '\\' {
				bsCount++
				i++
			}
			if i < n && cmd[i] == '"' {
				for j := 0; j < bsCount/2; j++ {
					cur.WriteByte('\\')
				}
				if bsCount%2 == 0 {
					inQuotes = !inQuotes
				} else {
					cur.WriteByte('"')
				}
				i++
			} else {
				for j := 0; j < bsCount; j++ {
					cur.WriteByte('\\')
				}
			}
			continue
		}
		if ch == '"' {
			if inQuotes && i+1 < n && cmd[i+1] == '"' {
				cur.WriteByte('"')
				i += 2
				continue
			}
			inQuotes = !inQuotes
			i++
			continue
		}
		cur.WriteByte(ch)
		i++
	}
	if hasToken {
		args = append(args, cur.String())
	}
	return args
}

func normalizeComparablePath(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\\", "/")
	s = path.Clean(s)
	if len(s) > 1 {
		s = strings.TrimRight(s, "/")
	}
	return strings.ToLower(s)
}

func controllerHostPort(rawURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return "", false
	}
	port := u.Port()
	if port == "" {
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	return net.JoinHostPort(u.Hostname(), port), true
}

func controllerPortListening(ctx context.Context, rawURL string) bool {
	addr, ok := controllerHostPort(rawURL)
	if !ok {
		return false
	}
	dialCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", addr)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
