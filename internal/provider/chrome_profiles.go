package provider

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ChromeUserDataRoot 描述一个本机 Chromium 系浏览器的 User Data 根目录。
type ChromeUserDataRoot struct {
	Browser      string `json:"browser"`       // "chrome" | "edge" | "chromium"
	BrowserLabel string `json:"browser_label"` // "Google Chrome" | "Microsoft Edge" | "Chromium"
	UserDataDir  string `json:"user_data_dir"`
}

// LocalChromeProfile 描述本机 Chrome/Edge 中扫描到的一个已存在配置文件及其关联 Google 账号信息（不读取或解密 Cookies SQLite）。
type LocalChromeProfile struct {
	Browser      string `json:"browser"`
	BrowserLabel string `json:"browser_label"`
	UserDataDir  string `json:"user_data_dir"`
	ProfileDir   string `json:"profile_dir"`
	DisplayName  string `json:"display_name"`
	Email        string `json:"email,omitempty"`
	GaiaName     string `json:"gaia_name,omitempty"`
	IsActive     bool   `json:"is_active,omitempty"`
}

// DiscoverDefaultChromeUserDataRoots 返回当前操作系统默认的 Chrome / Edge / Chromium User Data 目录列表。
func DiscoverDefaultChromeUserDataRoots() []ChromeUserDataRoot {
	var roots []ChromeUserDataRoot
	switch runtime.GOOS {
	case "windows":
		localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
		if localAppData != "" {
			roots = append(roots,
				ChromeUserDataRoot{
					Browser:      "chrome",
					BrowserLabel: "Google Chrome",
					UserDataDir:  filepath.Join(localAppData, "Google", "Chrome", "User Data"),
				},
				ChromeUserDataRoot{
					Browser:      "edge",
					BrowserLabel: "Microsoft Edge",
					UserDataDir:  filepath.Join(localAppData, "Microsoft", "Edge", "User Data"),
				},
			)
		}
	case "darwin":
		home, _ := os.UserHomeDir()
		if home != "" {
			roots = append(roots,
				ChromeUserDataRoot{
					Browser:      "chrome",
					BrowserLabel: "Google Chrome",
					UserDataDir:  filepath.Join(home, "Library", "Application Support", "Google", "Chrome"),
				},
				ChromeUserDataRoot{
					Browser:      "edge",
					BrowserLabel: "Microsoft Edge",
					UserDataDir:  filepath.Join(home, "Library", "Application Support", "Microsoft Edge"),
				},
			)
		}
	default:
		home, _ := os.UserHomeDir()
		if home != "" {
			roots = append(roots,
				ChromeUserDataRoot{
					Browser:      "chrome",
					BrowserLabel: "Google Chrome",
					UserDataDir:  filepath.Join(home, ".config", "google-chrome"),
				},
				ChromeUserDataRoot{
					Browser:      "chromium",
					BrowserLabel: "Chromium",
					UserDataDir:  filepath.Join(home, ".config", "chromium"),
				},
				ChromeUserDataRoot{
					Browser:      "edge",
					BrowserLabel: "Microsoft Edge",
					UserDataDir:  filepath.Join(home, ".config", "microsoft-edge"),
				},
			)
		}
	}
	return roots
}

// ListLocalChromeProfiles 扫描本机 Chrome/Edge 的 Local State，列出可用 Profile（不接触磁盘 Cookies 数据库）。
func ListLocalChromeProfiles() []LocalChromeProfile {
	return ScanChromeProfilesFromUserDataDirs(DiscoverDefaultChromeUserDataRoots())
}

// ScanChromeProfilesFromUserDataDirs 从给定的 User Data 根目录列表解析 Local State 中的 profile.info_cache 与目录。
func ScanChromeProfilesFromUserDataDirs(roots []ChromeUserDataRoot) []LocalChromeProfile {
	var out []LocalChromeProfile

	for _, root := range roots {
		userDataDir := strings.TrimSpace(root.UserDataDir)
		if userDataDir == "" {
			continue
		}
		info, err := os.Stat(userDataDir)
		if err != nil || !info.IsDir() {
			continue
		}

		browser := strings.TrimSpace(root.Browser)
		if browser == "" {
			browser = "chrome"
		}
		label := strings.TrimSpace(root.BrowserLabel)
		if label == "" {
			label = browserLabelForKey(browser)
		}

		lastUsed, cache := readChromeLocalStateProfiles(filepath.Join(userDataDir, "Local State"))
		seenDirs := make(map[string]bool)
		var dirNames []string

		for dirName := range cache {
			if dirName == "" || dirName == "System Profile" || dirName == "Guest Profile" {
				continue
			}
			dirPath := filepath.Join(userDataDir, dirName)
			if st, statErr := os.Stat(dirPath); statErr == nil && st.IsDir() {
				seenDirs[dirName] = true
				dirNames = append(dirNames, dirName)
			}
		}

		if entries, readErr := os.ReadDir(userDataDir); readErr == nil {
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				name := entry.Name()
				if name != "Default" && !strings.HasPrefix(name, "Profile ") {
					continue
				}
				if !seenDirs[name] {
					seenDirs[name] = true
					dirNames = append(dirNames, name)
				}
			}
		}

		sort.Slice(dirNames, func(i, j int) bool {
			if dirNames[i] == "Default" {
				return true
			}
			if dirNames[j] == "Default" {
				return false
			}
			return dirNames[i] < dirNames[j]
		})

		for _, dirName := range dirNames {
			entry := cache[dirName]
			displayName := strings.TrimSpace(entry.Name)
			if displayName == "" {
				displayName = dirName
			}
			email := strings.TrimSpace(entry.UserName)
			gaiaName := strings.TrimSpace(entry.GaiaName)
			if displayName == dirName && gaiaName != "" {
				displayName = gaiaName
			}
			out = append(out, LocalChromeProfile{
				Browser:      browser,
				BrowserLabel: label,
				UserDataDir:  userDataDir,
				ProfileDir:   dirName,
				DisplayName:  displayName,
				Email:        email,
				GaiaName:     gaiaName,
				IsActive:     lastUsed != "" && dirName == lastUsed,
			})
		}
	}

	return out
}

type localStateProfileEntry struct {
	Name     string `json:"name"`
	UserName string `json:"user_name"`
	GaiaName string `json:"gaia_name"`
}

func readChromeLocalStateProfiles(localStatePath string) (lastUsed string, cache map[string]localStateProfileEntry) {
	cache = make(map[string]localStateProfileEntry)
	raw, err := os.ReadFile(localStatePath)
	if err != nil {
		return "", cache
	}
	var parsed struct {
		Profile struct {
			LastUsed  string                            `json:"last_used"`
			InfoCache map[string]localStateProfileEntry `json:"info_cache"`
		} `json:"profile"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return "", cache
	}
	if parsed.Profile.InfoCache != nil {
		cache = parsed.Profile.InfoCache
	}
	return strings.TrimSpace(parsed.Profile.LastUsed), cache
}

func browserLabelForKey(browser string) string {
	switch strings.ToLower(strings.TrimSpace(browser)) {
	case "edge":
		return "Microsoft Edge"
	case "chromium":
		return "Chromium"
	default:
		return "Google Chrome"
	}
}

// FindBrowserExecutable 根据期望的浏览器类型查找 Chrome/Edge 可执行文件路径。
func FindBrowserExecutable(browser string) (string, error) {
	if strings.EqualFold(strings.TrimSpace(browser), "edge") {
		for _, bin := range []string{"msedge.exe", "microsoft-edge", "microsoft-edge-stable"} {
			if p, err := exec.LookPath(bin); err == nil {
				return p, nil
			}
		}
		if runtime.GOOS == "windows" {
			for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
				if base == "" {
					continue
				}
				cand := filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe")
				if st, err := os.Stat(cand); err == nil && !st.IsDir() {
					return cand, nil
				}
			}
		}
	}
	return resolveChromeExecutable()
}

// ChromeDebugLaunchCommands 同时提供适用于 Windows CMD / Win+R（或 Unix Shell）与 Windows PowerShell 的调试启动命令。
type ChromeDebugLaunchCommands struct {
	CMD        string `json:"cmd"`
	PowerShell string `json:"powershell"`
}

func resolveChromeDebugTempDir() string {
	tempBase := strings.TrimSpace(os.TempDir())
	if tempBase == "" {
		if runtime.GOOS == "windows" {
			tempBase = `C:\Windows\Temp`
		} else {
			tempBase = "/tmp"
		}
	}
	return filepath.Join(tempBase, "ai-web-free-chrome-debug")
}

func escapeCMDArgValue(v string) string {
	return strings.ReplaceAll(strings.TrimSpace(v), `"`, `\"`)
}

func escapePowerShellDoubleQuoted(v string) string {
	s := strings.ReplaceAll(strings.TrimSpace(v), "`", "``")
	s = strings.ReplaceAll(s, `"`, "`\"")
	s = strings.ReplaceAll(s, "$", "`$")
	return s
}

// BuildChromeDebugLaunchCommands 生成同时兼容 CMD / Win+R 与 PowerShell 的带远程调试端口浏览器启动命令。
func BuildChromeDebugLaunchCommands(browser, profileDir string) ChromeDebugLaunchCommands {
	exe, err := FindBrowserExecutable(browser)
	if err != nil || strings.TrimSpace(exe) == "" {
		if runtime.GOOS == "windows" {
			if strings.EqualFold(browser, "edge") {
				exe = `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`
			} else {
				exe = `C:\Program Files\Google\Chrome\Application\chrome.exe`
			}
		} else {
			exe = "google-chrome"
		}
	}

	debugDir := resolveChromeDebugTempDir()
	trimmedProf := strings.TrimSpace(profileDir)

	cmdProfFlag := ""
	psProfFlag := ""
	if trimmedProf != "" {
		cmdProfFlag = fmt.Sprintf(` --profile-directory="%s"`, escapeCMDArgValue(trimmedProf))
		psProfFlag = fmt.Sprintf(` --profile-directory="%s"`, escapePowerShellDoubleQuoted(trimmedProf))
	}

	cmdStr := fmt.Sprintf(
		`"%s" --remote-debugging-port=9222 --user-data-dir="%s"%s https://gemini.google.com/app`,
		escapeCMDArgValue(exe),
		escapeCMDArgValue(debugDir),
		cmdProfFlag,
	)
	psStr := fmt.Sprintf(
		`& "%s" --remote-debugging-port=9222 --user-data-dir="%s"%s https://gemini.google.com/app`,
		escapePowerShellDoubleQuoted(exe),
		escapePowerShellDoubleQuoted(debugDir),
		psProfFlag,
	)

	return ChromeDebugLaunchCommands{
		CMD:        cmdStr,
		PowerShell: psStr,
	}
}

// BuildChromeDebugLaunchCommand 生成用于启动带远程调试端口浏览器的可复制命令行提示（CMD / Win+R / Shell 格式）。
func BuildChromeDebugLaunchCommand(browser, profileDir string) string {
	return BuildChromeDebugLaunchCommands(browser, profileDir).CMD
}
