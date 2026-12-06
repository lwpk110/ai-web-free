package provider

import "strings"

// VideoSubmitOptions 统一描述视频生成请求的可选画幅与分辨率参数。
type VideoSubmitOptions struct {
	AspectRatio string
	Resolution  string
}

// NormalizeVideoAspectRatio 规范化画幅比例字符串（如 "9:16"、"16:9"、"1:1"）。
func NormalizeVideoAspectRatio(raw string) string {
	return strings.TrimSpace(raw)
}

// NormalizeVideoResolution 规范化分辨率字符串，剥离展示标签后缀（如 "720x1280 (9:16)" -> "720x1280"）。
func NormalizeVideoResolution(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if idx := strings.Index(trimmed, " ("); idx > 0 && strings.HasSuffix(trimmed, ")") {
		return strings.TrimSpace(trimmed[:idx])
	}
	return trimmed
}

func resolveSiliconFlowImageSize(opts VideoSubmitOptions) string {
	if res := NormalizeVideoResolution(opts.Resolution); res != "" {
		return res
	}
	switch NormalizeVideoAspectRatio(opts.AspectRatio) {
	case "9:16":
		return "720x1280"
	case "16:9":
		return "1280x720"
	case "1:1":
		return "1024x1024"
	case "3:2", "":
		return "720x480"
	default:
		return "720x480"
	}
}

func resolveDashScopeVideoSize(opts VideoSubmitOptions) string {
	if res := NormalizeVideoResolution(opts.Resolution); res != "" {
		return strings.ReplaceAll(strings.ToLower(res), "x", "*")
	}
	switch NormalizeVideoAspectRatio(opts.AspectRatio) {
	case "9:16":
		return "720*1280"
	case "16:9":
		return "1280*720"
	case "1:1":
		return "960*960"
	default:
		return ""
	}
}
