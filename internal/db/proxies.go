package db

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const customProfilesSettingKey = "_PROXY_CUSTOM_PROFILES"

func boolPtr(v bool) *bool { return &v }

// ValidateProxyURL 校验并规范化代理 URL（仅允许 http / https / socks5 / socks5h 且必须含有效主机）。
func ValidateProxyURL(rawURL string) (cleanURL, protocol string, port int, err error) {
	cleanURL = strings.TrimSpace(rawURL)
	if cleanURL == "" {
		return "", "", 0, errors.New("代理地址不能为空")
	}
	parsed, parseErr := url.Parse(cleanURL)
	if parseErr != nil {
		return "", "", 0, fmt.Errorf("代理地址格式无效: %w", parseErr)
	}
	scheme := strings.ToLower(strings.TrimSpace(parsed.Scheme))
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", "", 0, fmt.Errorf("不支持的代理协议 %q（仅支持 http://、https://、socks5://、socks5h://）", parsed.Scheme)
	}
	if strings.TrimSpace(parsed.Hostname()) == "" {
		return "", "", 0, errors.New("代理地址缺少主机名或 IP")
	}
	if pStr := parsed.Port(); pStr != "" {
		n, convErr := strconv.Atoi(pStr)
		if convErr != nil || n <= 0 || n > 65535 {
			return "", "", 0, fmt.Errorf("代理端口号无效: %q（须为 1..65535）", pStr)
		}
		port = n
	}
	return cleanURL, scheme, port, nil
}

// NormalizeProfileName 规范化代理 Profile 名称（空字符串默认归入 "home"）。
func NormalizeProfileName(profile string) string {
	p := strings.ToLower(strings.TrimSpace(profile))
	if p == "" {
		return "home"
	}
	return p
}

func proxyID(rawURL string) string {
	h := sha1.Sum([]byte(strings.TrimSpace(rawURL)))
	return hex.EncodeToString(h[:8])
}

func proxyProfileID(profile, rawURL string) string {
	normProfile := NormalizeProfileName(profile)
	cleanURL := strings.TrimSpace(rawURL)
	if normProfile == "home" {
		// 保持与历史单 Profile 主键向后兼容
		return proxyID(cleanURL)
	}
	h := sha1.Sum([]byte(normProfile + "|" + cleanURL))
	return hex.EncodeToString(h[:10])
}

func accountProfileProxyID(profile, accountKey string) string {
	normProfile := NormalizeProfileName(profile)
	normKey := strings.ToLower(strings.TrimSpace(accountKey))
	h := sha1.Sum([]byte(normProfile + "|" + normKey))
	return hex.EncodeToString(h[:12])
}

func parseProtocolAndPort(rawURL string) (string, int) {
	proto := "http"
	port := 0
	if parsed, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		if parsed.Scheme != "" {
			proto = strings.ToLower(parsed.Scheme)
		}
		if pStr := parsed.Port(); pStr != "" {
			if n, err := strconv.Atoi(pStr); err == nil && n > 0 {
				port = n
			}
		}
	}
	return proto, port
}

// ProfileSummary 描述数据库中单个 Runtime Profile 的代理节点统计。
type ProfileSummary struct {
	Profile      string `json:"profile"`
	Label        string `json:"label"`
	Total        int    `json:"total"`
	EnabledTotal int    `json:"enabled_total"`
	ManualCount  int    `json:"manual_count"`
	ClashCount   int    `json:"clash_count"`
	Builtin      bool   `json:"builtin"`
}

func isBuiltinProfile(profile string) bool {
	switch NormalizeProfileName(profile) {
	case "home", "office", "vps":
		return true
	default:
		return false
	}
}

func profileLabel(profile string) string {
	switch NormalizeProfileName(profile) {
	case "home":
		return "家里开发环境 (home)"
	case "office":
		return "公司办公环境 (office)"
	case "vps":
		return "生产 VPS 多端口 (vps)"
	default:
		return profile
	}
}

// RegisterCustomProxyProfile 持久化记录自定义 Profile 名称，避免新建空 Profile 刷新页面后丢失。
func RegisterCustomProxyProfile(database *gorm.DB, profile string) error {
	if database == nil {
		return nil
	}
	norm := NormalizeProfileName(profile)
	if norm == "" || isBuiltinProfile(norm) {
		return nil
	}
	existing := loadCustomProxyProfileNames(database)
	for _, p := range existing {
		if p == norm {
			return nil
		}
	}
	existing = append(existing, norm)
	return saveCustomProxyProfileNames(database, existing)
}

// DeleteCustomProxyProfile 删除自定义 Profile 及其名下代理节点与粘性映射（禁止删除内置 home/office/vps）。
func DeleteCustomProxyProfile(database *gorm.DB, profile string) error {
	if database == nil {
		return nil
	}
	norm := NormalizeProfileName(profile)
	if isBuiltinProfile(norm) {
		return fmt.Errorf("内置环境 Profile [%s] 不允许删除", norm)
	}
	_ = database.Where("profile = ?", norm).Delete(&ProxyNodeRecord{}).Error
	_ = database.Where("profile = ?", norm).Delete(&AccountProfileProxyRecord{}).Error
	_ = database.Where("scope = ?", norm).Delete(&SystemSettingRecord{}).Error
	existing := loadCustomProxyProfileNames(database)
	next := make([]string, 0, len(existing))
	for _, p := range existing {
		if p != norm {
			next = append(next, p)
		}
	}
	return saveCustomProxyProfileNames(database, next)
}

func loadCustomProxyProfileNames(database *gorm.DB) []string {
	if database == nil {
		return nil
	}
	var rec SystemSettingRecord
	if err := database.Where("scope = ? AND key = ?", "global", customProfilesSettingKey).First(&rec).Error; err != nil {
		return nil
	}
	parts := strings.Split(rec.Value, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool)
	for _, p := range parts {
		norm := NormalizeProfileName(p)
		if norm == "" || isBuiltinProfile(norm) || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out
}

func saveCustomProxyProfileNames(database *gorm.DB, names []string) error {
	if database == nil {
		return nil
	}
	val := strings.Join(names, ",")
	now := time.Now().UTC()
	rec := SystemSettingRecord{
		ID:        SystemSettingID("global", customProfilesSettingKey),
		Scope:     "global",
		Key:       customProfilesSettingKey,
		Category:  "proxy",
		Value:     val,
		IsSecret:  false,
		UpdatedBy: "proxy_profile",
		CreatedAt: now,
		UpdatedAt: now,
	}
	return database.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "updated_by", "updated_at"}),
	}).Create(&rec).Error
}

// ListProxyProfiles 汇总数据库中所有已配置（以及内置标准 home/office/vps 与已注册自定义）的 Profile 概览。
func ListProxyProfiles(database *gorm.DB) []ProfileSummary {
	standard := []string{"home", "office", "vps"}
	counts := make(map[string]*ProfileSummary, len(standard))
	order := make([]string, 0, len(standard)+4)
	ensure := func(p string) *ProfileSummary {
		norm := NormalizeProfileName(p)
		if sum, ok := counts[norm]; ok {
			return sum
		}
		sum := &ProfileSummary{
			Profile: norm,
			Label:   profileLabel(norm),
			Builtin: isBuiltinProfile(norm),
		}
		counts[norm] = sum
		order = append(order, norm)
		return sum
	}
	for _, p := range standard {
		ensure(p)
	}

	if database != nil {
		for _, custom := range loadCustomProxyProfileNames(database) {
			ensure(custom)
		}
		var records []ProxyNodeRecord
		if err := database.Find(&records).Error; err == nil {
			for _, r := range records {
				sum := ensure(r.Profile)
				sum.Total++
				if r.IsEnabled() {
					sum.EnabledTotal++
				}
				if r.Source == "clash_sub" {
					sum.ClashCount++
				} else {
					sum.ManualCount++
				}
			}
		}
	}

	out := make([]ProfileSummary, 0, len(order))
	for _, p := range order {
		if sum, ok := counts[p]; ok {
			out = append(out, *sum)
		}
	}
	return out
}

func hydrateProxyRecord(r *ProxyNodeRecord) {
	if r == nil {
		return
	}
	r.Profile = NormalizeProfileName(r.Profile)
	if r.Protocol == "" || r.Port == 0 {
		proto, port := parseProtocolAndPort(r.URL)
		if r.Protocol == "" {
			r.Protocol = proto
		}
		if r.Port == 0 {
			r.Port = port
		}
	}
	if r.Enabled == nil {
		r.Enabled = boolPtr(r.Status != "disabled")
	}
}

// LoadAllProxyRecordsByProfile 读取指定 Profile 下的全部代理节点记录（含人工停用节点，供代理管理表格展示）。
func LoadAllProxyRecordsByProfile(database *gorm.DB, profile string) ([]ProxyNodeRecord, error) {
	if database == nil {
		return nil, nil
	}
	normProfile := NormalizeProfileName(profile)
	var records []ProxyNodeRecord
	q := database.Model(&ProxyNodeRecord{})
	if normProfile == "home" {
		q = q.Where("(profile = ? OR profile = '' OR profile IS NULL)", normProfile)
	} else {
		q = q.Where("profile = ?", normProfile)
	}
	if err := q.Order("port asc, created_at asc").Find(&records).Error; err != nil {
		return nil, err
	}
	for i := range records {
		hydrateProxyRecord(&records[i])
	}
	return records, nil
}

// LoadProxyRecordsByProfile 读取指定 Profile 下的全部已启用代理节点记录（含节点名、地区、端口元数据）。
func LoadProxyRecordsByProfile(database *gorm.DB, profile string) ([]ProxyNodeRecord, error) {
	all, err := LoadAllProxyRecordsByProfile(database, profile)
	if err != nil {
		return nil, err
	}
	out := make([]ProxyNodeRecord, 0, len(all))
	for _, r := range all {
		if r.IsEnabled() {
			out = append(out, r)
		}
	}
	return out, nil
}

// GetProxyNodeByID 按主键 ID 查询单条代理节点记录。
func GetProxyNodeByID(database *gorm.DB, id string) (*ProxyNodeRecord, error) {
	if database == nil || strings.TrimSpace(id) == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var rec ProxyNodeRecord
	if err := database.Where("id = ?", strings.TrimSpace(id)).First(&rec).Error; err != nil {
		return nil, err
	}
	hydrateProxyRecord(&rec)
	return &rec, nil
}

func findProxyByProfileAndURL(database *gorm.DB, profile, rawURL, excludeID string) (*ProxyNodeRecord, error) {
	if database == nil {
		return nil, gorm.ErrRecordNotFound
	}
	normProfile := NormalizeProfileName(profile)
	cleanURL := strings.TrimSpace(rawURL)
	var rec ProxyNodeRecord
	q := database.Where("url = ?", cleanURL)
	if normProfile == "home" {
		q = q.Where("(profile = ? OR profile = '' OR profile IS NULL)", normProfile)
	} else {
		q = q.Where("profile = ?", normProfile)
	}
	if strings.TrimSpace(excludeID) != "" {
		q = q.Where("id != ?", strings.TrimSpace(excludeID))
	}
	if err := q.First(&rec).Error; err != nil {
		return nil, err
	}
	hydrateProxyRecord(&rec)
	return &rec, nil
}

// CreateProxyNode 新增单条结构化代理节点（使用稳定 UUID 主键，支持后续原地改 URL 不丢元数据）。
func CreateProxyNode(database *gorm.DB, item ProxyNodeRecord) (ProxyNodeRecord, error) {
	if database == nil {
		return ProxyNodeRecord{}, errors.New("数据库未初始化")
	}
	cleanURL, proto, port, err := ValidateProxyURL(item.URL)
	if err != nil {
		return ProxyNodeRecord{}, err
	}
	normProfile := NormalizeProfileName(item.Profile)
	if dup, findErr := findProxyByProfileAndURL(database, normProfile, cleanURL, ""); findErr == nil && dup != nil {
		return ProxyNodeRecord{}, fmt.Errorf("Profile [%s] 中已存在相同代理地址: %s", normProfile, cleanURL)
	}
	if item.Port > 0 {
		port = item.Port
	}
	if strings.TrimSpace(item.Protocol) != "" {
		proto = strings.ToLower(strings.TrimSpace(item.Protocol))
	}
	source := strings.TrimSpace(item.Source)
	if source == "" {
		source = "manual"
	}
	enabled := item.IsEnabled()
	status := "active"
	if !enabled {
		status = "disabled"
	}
	id := strings.TrimSpace(item.ID)
	if id == "" {
		id = uuid.NewString()
	}
	now := time.Now().UTC()
	rec := ProxyNodeRecord{
		ID:             id,
		Profile:        normProfile,
		URL:            cleanURL,
		NodeName:       strings.TrimSpace(item.NodeName),
		Region:         strings.ToUpper(strings.TrimSpace(item.Region)),
		Source:         source,
		Port:           port,
		Protocol:       proto,
		Remark:         strings.TrimSpace(item.Remark),
		Enabled:        boolPtr(enabled),
		ExitIP:         strings.TrimSpace(item.ExitIP),
		DetectedRegion: strings.ToUpper(strings.TrimSpace(item.DetectedRegion)),
		LatencyMs:      item.LatencyMs,
		Status:         status,
		LastError:      strings.TrimSpace(item.LastError),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := database.Create(&rec).Error; err != nil {
		return ProxyNodeRecord{}, err
	}
	_ = RegisterCustomProxyProfile(database, normProfile)
	return rec, nil
}

// ProxyNodePatch 描述单条代理节点的可更新字段。
type ProxyNodePatch struct {
	URL      *string `json:"url"`
	NodeName *string `json:"node_name"`
	Region   *string `json:"region"`
	Remark   *string `json:"remark"`
	Enabled  *bool   `json:"enabled"`
}

// UpdateProxyNode 原地编辑单条代理节点（保持 ID 不变，校验 URL 合法性与同 Profile 去重），返回更新前与更新后记录。
func UpdateProxyNode(database *gorm.DB, id string, patch ProxyNodePatch) (oldRec ProxyNodeRecord, nextRec ProxyNodeRecord, err error) {
	if database == nil {
		return oldRec, nextRec, errors.New("数据库未初始化")
	}
	existing, findErr := GetProxyNodeByID(database, id)
	if findErr != nil || existing == nil {
		return oldRec, nextRec, fmt.Errorf("未找到代理节点: %s", id)
	}
	oldRec = *existing
	nextRec = *existing

	if patch.URL != nil {
		cleanURL, proto, port, valErr := ValidateProxyURL(*patch.URL)
		if valErr != nil {
			return oldRec, nextRec, valErr
		}
		if cleanURL != oldRec.URL {
			if dup, dupErr := findProxyByProfileAndURL(database, oldRec.Profile, cleanURL, oldRec.ID); dupErr == nil && dup != nil {
				return oldRec, nextRec, fmt.Errorf("Profile [%s] 中已存在相同代理地址: %s", oldRec.Profile, cleanURL)
			}
			nextRec.URL = cleanURL
			nextRec.Protocol = proto
			nextRec.Port = port
			nextRec.LastError = ""
			nextRec.LastChecked = nil
			nextRec.LatencyMs = 0
			nextRec.ExitIP = ""
			nextRec.DetectedRegion = ""
		}
	}
	if patch.NodeName != nil {
		nextRec.NodeName = strings.TrimSpace(*patch.NodeName)
	}
	if patch.Region != nil {
		nextRec.Region = strings.ToUpper(strings.TrimSpace(*patch.Region))
	}
	if patch.Remark != nil {
		nextRec.Remark = strings.TrimSpace(*patch.Remark)
	}
	if patch.Enabled != nil {
		en := *patch.Enabled
		nextRec.Enabled = boolPtr(en)
		if en {
			nextRec.Status = "active"
		} else {
			nextRec.Status = "disabled"
		}
	}
	nextRec.UpdatedAt = time.Now().UTC()

	updates := map[string]any{
		"url":             nextRec.URL,
		"node_name":       nextRec.NodeName,
		"region":          nextRec.Region,
		"remark":          nextRec.Remark,
		"port":            nextRec.Port,
		"protocol":        nextRec.Protocol,
		"enabled":         nextRec.IsEnabled(),
		"status":          nextRec.Status,
		"last_error":      nextRec.LastError,
		"last_checked":    nextRec.LastChecked,
		"latency_ms":      nextRec.LatencyMs,
		"exit_ip":         nextRec.ExitIP,
		"detected_region": nextRec.DetectedRegion,
		"updated_at":      nextRec.UpdatedAt,
	}
	if err := database.Model(&ProxyNodeRecord{}).Where("id = ?", oldRec.ID).Updates(updates).Error; err != nil {
		return oldRec, nextRec, err
	}
	return oldRec, nextRec, nil
}

// DeleteProxyNodeByID 按主键 ID 删除单条代理节点，返回被删记录。
func DeleteProxyNodeByID(database *gorm.DB, id string) (ProxyNodeRecord, error) {
	if database == nil {
		return ProxyNodeRecord{}, errors.New("数据库未初始化")
	}
	existing, err := GetProxyNodeByID(database, id)
	if err != nil || existing == nil {
		return ProxyNodeRecord{}, fmt.Errorf("未找到代理节点: %s", id)
	}
	if err := database.Where("id = ?", existing.ID).Delete(&ProxyNodeRecord{}).Error; err != nil {
		return ProxyNodeRecord{}, err
	}
	return *existing, nil
}

// UpdateProxyNodeProbeResult 将单节点测活结果（延迟、出口 IP、真实地区与错误）回写持久化。
// 无论成功或失败均记录 last_checked：成功时清空 last_error 并写入 latency_ms，
// 失败时（lastErr 非空）将 latency_ms 置 0，避免残留历史成功延迟而误判为在线可用。
func UpdateProxyNodeProbeResult(database *gorm.DB, profile, rawURL string, latencyMs int64, exitIP, detectedRegion, lastErr string) {
	SaveProxyProbeResult(database, profile, rawURL, ProxyProbeResult{
		CheckedAt:      time.Now().UTC(),
		LatencyMs:      latencyMs,
		ExitIP:         exitIP,
		DetectedRegion: detectedRegion,
		LastError:      lastErr,
	})
}

// ProxyProbeResult 描述一次单节点测活（或重置清空）需要回写的健康字段。
// CheckedAt 为零值表示「清空测活结果」（如解除熔断/重置节点）：last_error、latency_ms 与 last_checked 一并清空。
type ProxyProbeResult struct {
	CheckedAt      time.Time
	LatencyMs      int64
	ExitIP         string
	DetectedRegion string
	LastError      string
}

// SaveProxyProbeResult 按 ProxyProbeResult 回写指定 Profile 下某代理节点的测活健康字段。
func SaveProxyProbeResult(database *gorm.DB, profile, rawURL string, result ProxyProbeResult) {
	if database == nil || strings.TrimSpace(rawURL) == "" {
		return
	}
	normProfile := NormalizeProfileName(profile)
	cleanURL := strings.TrimSpace(rawURL)
	lastErr := strings.TrimSpace(result.LastError)
	updates := map[string]any{
		"updated_at": time.Now().UTC(),
	}
	if result.CheckedAt.IsZero() {
		updates["last_error"] = ""
		updates["latency_ms"] = 0
		updates["last_checked"] = nil
	} else {
		updates["last_error"] = lastErr
		updates["last_checked"] = result.CheckedAt.UTC()
		if lastErr == "" {
			updates["latency_ms"] = result.LatencyMs
		} else {
			updates["latency_ms"] = 0
		}
		if strings.TrimSpace(result.ExitIP) != "" {
			updates["exit_ip"] = strings.TrimSpace(result.ExitIP)
		}
		if strings.TrimSpace(result.DetectedRegion) != "" {
			updates["detected_region"] = strings.ToUpper(strings.TrimSpace(result.DetectedRegion))
		}
	}
	q := database.Model(&ProxyNodeRecord{}).Where("url = ?", cleanURL)
	if normProfile == "home" {
		q = q.Where("(profile = ? OR profile = '' OR profile IS NULL)", normProfile)
	} else {
		q = q.Where("profile = ?", normProfile)
	}
	_ = q.Updates(updates).Error
}

// ClearProxyProbeResult 清空指定 Profile 下某代理节点的全部测活结果（解除熔断/重置节点后回到「未检测」）。
func ClearProxyProbeResult(database *gorm.DB, profile, rawURL string) {
	SaveProxyProbeResult(database, profile, rawURL, ProxyProbeResult{})
}

// InsertMissingProxiesByProfile 仅向数据库增量插入该 Profile 尚不存在的代理 URL，绝不覆写既有节点的 NodeName/Region/Source/Remark。
func InsertMissingProxiesByProfile(database *gorm.DB, profile string, nodes []ProxyNodeRecord) error {
	if database == nil || len(nodes) == 0 {
		return nil
	}
	normProfile := NormalizeProfileName(profile)
	existing, err := LoadAllProxyRecordsByProfile(database, normProfile)
	if err != nil {
		return err
	}
	existingURLs := make(map[string]bool, len(existing))
	for _, r := range existing {
		existingURLs[strings.TrimSpace(r.URL)] = true
	}
	var toInsert []ProxyNodeRecord
	for _, item := range nodes {
		clean := strings.TrimSpace(item.URL)
		if clean == "" || strings.HasPrefix(clean, "#") || existingURLs[clean] {
			continue
		}
		existingURLs[clean] = true
		toInsert = append(toInsert, item)
	}
	if len(toInsert) == 0 {
		return nil
	}
	return SaveProxyRecordsByProfile(database, normProfile, toInsert)
}

// LoadProxiesByProfile 读取指定 Profile 下的全部有效代理 URL 列表。
func LoadProxiesByProfile(database *gorm.DB, profile string) ([]string, error) {
	records, err := LoadProxyRecordsByProfile(database, profile)
	if err != nil {
		return nil, err
	}
	urls := make([]string, 0, len(records))
	seen := make(map[string]bool, len(records))
	for _, r := range records {
		u := strings.TrimSpace(r.URL)
		if u != "" && !seen[u] {
			seen[u] = true
			urls = append(urls, u)
		}
	}
	return urls, nil
}

// LoadProxiesFromDB 从数据库读取默认 ("home") Profile 的全部有效代理 URL（保持旧函数签名兼容）。
func LoadProxiesFromDB(database *gorm.DB) ([]string, error) {
	return LoadProxiesByProfile(database, "home")
}

// SaveProxyRecordsByProfile 批量 Upsert 指定 Profile 的结构化代理节点记录。
func SaveProxyRecordsByProfile(database *gorm.DB, profile string, nodes []ProxyNodeRecord) error {
	if database == nil || len(nodes) == 0 {
		return nil
	}
	normProfile := NormalizeProfileName(profile)
	existingByURL := make(map[string]ProxyNodeRecord)
	if oldRecords, err := LoadAllProxyRecordsByProfile(database, normProfile); err == nil {
		for _, r := range oldRecords {
			existingByURL[strings.TrimSpace(r.URL)] = r
		}
	}

	now := time.Now().UTC()
	records := make([]ProxyNodeRecord, 0, len(nodes))
	seenID := make(map[string]bool, len(nodes))

	for _, item := range nodes {
		clean := strings.TrimSpace(item.URL)
		if clean == "" || strings.HasPrefix(clean, "#") {
			continue
		}
		id := strings.TrimSpace(item.ID)
		if id == "" {
			if existing, ok := existingByURL[clean]; ok && existing.ID != "" {
				id = existing.ID
			} else {
				id = proxyProfileID(normProfile, clean)
			}
		}
		if seenID[id] {
			continue
		}
		seenID[id] = true

		proto, port := parseProtocolAndPort(clean)
		if item.Protocol != "" {
			proto = item.Protocol
		}
		if item.Port > 0 {
			port = item.Port
		}
		source := strings.TrimSpace(item.Source)
		if source == "" {
			source = "manual"
		}
		enabled := item.IsEnabled()
		status := strings.TrimSpace(item.Status)
		if !enabled {
			status = "disabled"
		} else if status == "" || status == "disabled" {
			status = "active"
		}

		records = append(records, ProxyNodeRecord{
			ID:             id,
			Profile:        normProfile,
			URL:            clean,
			NodeName:       strings.TrimSpace(item.NodeName),
			Region:         strings.ToUpper(strings.TrimSpace(item.Region)),
			Source:         source,
			Port:           port,
			Protocol:       proto,
			Remark:         strings.TrimSpace(item.Remark),
			Enabled:        boolPtr(enabled),
			ExitIP:         strings.TrimSpace(item.ExitIP),
			DetectedRegion: strings.ToUpper(strings.TrimSpace(item.DetectedRegion)),
			LatencyMs:      item.LatencyMs,
			Status:         status,
			LastError:      item.LastError,
			CreatedAt:      now,
			UpdatedAt:      now,
		})
	}
	if len(records) == 0 {
		return nil
	}
	return database.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"profile", "url", "node_name", "region", "source", "port", "protocol", "remark", "enabled", "exit_ip", "detected_region", "status", "updated_at",
		}),
	}).CreateInBatches(records, 100).Error
}

// SaveProxiesByProfile 批量增量写入指定 Profile 的代理 URL 列表。
func SaveProxiesByProfile(database *gorm.DB, profile string, urls []string) error {
	if database == nil || len(urls) == 0 {
		return nil
	}
	nodes := make([]ProxyNodeRecord, 0, len(urls))
	for _, raw := range urls {
		clean := strings.TrimSpace(raw)
		if clean == "" || strings.HasPrefix(clean, "#") {
			continue
		}
		nodes = append(nodes, ProxyNodeRecord{
			URL:     clean,
			Source:  "manual",
			Enabled: boolPtr(true),
			Status:  "active",
		})
	}
	return SaveProxyRecordsByProfile(database, profile, nodes)
}

// SaveProxiesToDB 批量增量写入默认 ("home") Profile 代理列表。
func SaveProxiesToDB(database *gorm.DB, urls []string) error {
	return SaveProxiesByProfile(database, "home", urls)
}

// ReplaceProxiesByProfile 全量替换指定 Profile 下的代理列表（不影响其他 Profile 的节点数据）。
func ReplaceProxiesByProfile(database *gorm.DB, profile string, urls []string) error {
	if database == nil {
		return nil
	}
	normProfile := NormalizeProfileName(profile)
	// 先保留已有同 URL 节点的 ID / NodeName / Region / Source / Port / Remark / ExitIP 元数据，避免手工保存列表时冲掉 Clash 订阅节点标签
	existingMeta := make(map[string]ProxyNodeRecord)
	if oldRecords, err := LoadAllProxyRecordsByProfile(database, normProfile); err == nil {
		for _, r := range oldRecords {
			existingMeta[strings.TrimSpace(r.URL)] = r
		}
	}

	if normProfile == "home" {
		_ = database.Where("profile = ? OR profile = '' OR profile IS NULL", normProfile).Delete(&ProxyNodeRecord{}).Error
	} else {
		_ = database.Where("profile = ?", normProfile).Delete(&ProxyNodeRecord{}).Error
	}

	nodes := make([]ProxyNodeRecord, 0, len(urls))
	for _, raw := range urls {
		clean := strings.TrimSpace(raw)
		if clean == "" || strings.HasPrefix(clean, "#") {
			continue
		}
		if old, ok := existingMeta[clean]; ok {
			old.Status = "active"
			old.Enabled = boolPtr(true)
			nodes = append(nodes, old)
		} else {
			nodes = append(nodes, ProxyNodeRecord{
				ID:      uuid.NewString(),
				URL:     clean,
				Source:  "manual",
				Enabled: boolPtr(true),
				Status:  "active",
			})
		}
	}
	return SaveProxyRecordsByProfile(database, normProfile, nodes)
}

// ReplaceClashProxiesByProfile 刷新指定 Profile 下由 Clash 订阅同步生成的代理节点（source='clash_sub'），保留用户手工添加的节点与已有节点备注/启停偏好。
func ReplaceClashProxiesByProfile(database *gorm.DB, profile string, clashNodes []ProxyNodeRecord) error {
	if database == nil {
		return nil
	}
	normProfile := NormalizeProfileName(profile)
	existingByURL := make(map[string]ProxyNodeRecord)
	if oldRecords, err := LoadAllProxyRecordsByProfile(database, normProfile); err == nil {
		for _, r := range oldRecords {
			if r.Source == "clash_sub" {
				existingByURL[strings.TrimSpace(r.URL)] = r
			}
		}
	}
	_ = database.Where("profile = ? AND source = ?", normProfile, "clash_sub").Delete(&ProxyNodeRecord{}).Error
	for i := range clashNodes {
		clashNodes[i].Source = "clash_sub"
		if old, ok := existingByURL[strings.TrimSpace(clashNodes[i].URL)]; ok {
			if clashNodes[i].ID == "" {
				clashNodes[i].ID = old.ID
			}
			if clashNodes[i].Remark == "" {
				clashNodes[i].Remark = old.Remark
			}
			if clashNodes[i].Enabled == nil {
				clashNodes[i].Enabled = boolPtr(old.IsEnabled())
			}
			if clashNodes[i].ExitIP == "" {
				clashNodes[i].ExitIP = old.ExitIP
			}
			if clashNodes[i].DetectedRegion == "" {
				clashNodes[i].DetectedRegion = old.DetectedRegion
			}
		}
		if clashNodes[i].Enabled == nil {
			clashNodes[i].Enabled = boolPtr(true)
		}
	}
	return SaveProxyRecordsByProfile(database, normProfile, clashNodes)
}

// ReplaceProxiesInDB 全量替换默认 ("home") Profile 中的代理列表。
func ReplaceProxiesInDB(database *gorm.DB, urls []string) error {
	return ReplaceProxiesByProfile(database, "home", urls)
}

// DeleteProxyFromDBByProfile 从数据库删除指定 Profile 下的某个代理节点。
func DeleteProxyFromDBByProfile(database *gorm.DB, profile, rawURL string) error {
	if database == nil || strings.TrimSpace(rawURL) == "" {
		return nil
	}
	normProfile := NormalizeProfileName(profile)
	clean := strings.TrimSpace(rawURL)
	id := proxyProfileID(normProfile, clean)
	if normProfile == "home" {
		return database.Where("id = ? OR ((profile = 'home' OR profile = '' OR profile IS NULL) AND url = ?)", id, clean).
			Delete(&ProxyNodeRecord{}).Error
	}
	return database.Where("id = ? OR (profile = ? AND url = ?)", id, normProfile, clean).
		Delete(&ProxyNodeRecord{}).Error
}

// DeleteProxyFromDB 从默认 ("home") Profile 删除指定代理节点。
func DeleteProxyFromDB(database *gorm.DB, rawURL string) error {
	return DeleteProxyFromDBByProfile(database, "home", rawURL)
}

// ─── 按 Profile 隔离的账号粘性代理绑定持久化 ─────────────────────────

// LoadAccountProfileProxies 读取指定 Runtime Profile 下所有账号的粘性代理映射（key 为小写 account_key -> proxy_url）。
func LoadAccountProfileProxies(database *gorm.DB, profile string) map[string]string {
	out := make(map[string]string)
	if database == nil {
		return out
	}
	normProfile := NormalizeProfileName(profile)
	var rows []AccountProfileProxyRecord
	if err := database.Where("profile = ?", normProfile).Find(&rows).Error; err != nil {
		return out
	}
	for _, r := range rows {
		k := strings.ToLower(strings.TrimSpace(r.AccountKey))
		u := strings.TrimSpace(r.ProxyURL)
		if k != "" && u != "" {
			out[k] = u
		}
	}
	return out
}

func resolveProfileProxyNodeName(database *gorm.DB, profile, proxyURL string) string {
	if database == nil || strings.TrimSpace(proxyURL) == "" {
		return ""
	}
	if rec, err := findProxyByProfileAndURL(database, profile, proxyURL, ""); err == nil && rec != nil {
		return rec.NodeName
	}
	return ""
}

// SaveAccountProfileProxiesBatch 批量保存指定 Runtime Profile 下的账号粘性代理映射（自动补齐节点名元数据）。
func SaveAccountProfileProxiesBatch(database *gorm.DB, profile string, bindings map[string]string) error {
	if database == nil || len(bindings) == 0 {
		return nil
	}
	normProfile := NormalizeProfileName(profile)
	nodeNameByURL := make(map[string]string)
	if recs, err := LoadAllProxyRecordsByProfile(database, normProfile); err == nil {
		for _, r := range recs {
			if strings.TrimSpace(r.NodeName) != "" {
				nodeNameByURL[strings.TrimSpace(r.URL)] = strings.TrimSpace(r.NodeName)
			}
		}
	}
	now := time.Now().UTC()
	records := make([]AccountProfileProxyRecord, 0, len(bindings))
	for rawKey, rawProxy := range bindings {
		k := strings.ToLower(strings.TrimSpace(rawKey))
		u := strings.TrimSpace(rawProxy)
		if k == "" || u == "" {
			continue
		}
		records = append(records, AccountProfileProxyRecord{
			ID:         accountProfileProxyID(normProfile, k),
			Profile:    normProfile,
			AccountKey: k,
			ProxyURL:   u,
			NodeName:   nodeNameByURL[u],
			CreatedAt:  now,
			UpdatedAt:  now,
		})
	}
	if len(records) == 0 {
		return nil
	}
	return database.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"profile", "account_key", "proxy_url", "node_name", "updated_at"}),
	}).CreateInBatches(records, 100).Error
}

// SaveAccountProfileProxy 保存单个账号在指定 Runtime Profile 下的粘性代理绑定。
func SaveAccountProfileProxy(database *gorm.DB, profile, accountKey, proxyURL string) error {
	return SaveAccountProfileProxyWithMeta(database, profile, accountKey, proxyURL, "")
}

// SaveAccountProfileProxyWithMeta 保存单个账号在指定 Runtime Profile 下的粘性代理绑定（含节点名）。
func SaveAccountProfileProxyWithMeta(database *gorm.DB, profile, accountKey, proxyURL, nodeName string) error {
	k := strings.ToLower(strings.TrimSpace(accountKey))
	u := strings.TrimSpace(proxyURL)
	if database == nil || k == "" {
		return nil
	}
	normProfile := NormalizeProfileName(profile)
	id := accountProfileProxyID(normProfile, k)
	if u == "" {
		return database.Where("id = ?", id).Delete(&AccountProfileProxyRecord{}).Error
	}
	resolvedName := strings.TrimSpace(nodeName)
	if resolvedName == "" {
		resolvedName = resolveProfileProxyNodeName(database, normProfile, u)
	}
	now := time.Now().UTC()
	rec := AccountProfileProxyRecord{
		ID:         id,
		Profile:    normProfile,
		AccountKey: k,
		ProxyURL:   u,
		NodeName:   resolvedName,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	return database.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"profile", "account_key", "proxy_url", "node_name", "updated_at"}),
	}).Create(&rec).Error
}

// UpdateAccountProfileProxyURL 当某代理节点的 URL 被原地编辑后，批量同步更新该 Profile 下绑定旧 URL 的粘性映射记录。
func UpdateAccountProfileProxyURL(database *gorm.DB, profile, oldURL, newURL, newNodeName string) (int64, error) {
	if database == nil || strings.TrimSpace(oldURL) == "" || strings.TrimSpace(newURL) == "" {
		return 0, nil
	}
	normProfile := NormalizeProfileName(profile)
	updates := map[string]any{
		"proxy_url":  strings.TrimSpace(newURL),
		"updated_at": time.Now().UTC(),
	}
	if strings.TrimSpace(newNodeName) != "" {
		updates["node_name"] = strings.TrimSpace(newNodeName)
	}
	res := database.Model(&AccountProfileProxyRecord{}).
		Where("profile = ? AND proxy_url = ?", normProfile, strings.TrimSpace(oldURL)).
		Updates(updates)
	return res.RowsAffected, res.Error
}
