package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"ai-web-free/internal/db"

	"gorm.io/gorm/clause"
)

const maxAccountRemarkRunes = 500

// normalizeAccountRemark 规范化并校验账号备注文本长度。
func normalizeAccountRemark(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if len([]rune(trimmed)) > maxAccountRemarkRunes {
		return "", fmt.Errorf("备注长度不能超过 %d 个字符", maxAccountRemarkRunes)
	}
	return trimmed, nil
}

func stableProviderCredID(providerID, credential string) string {
	sum := sha256.Sum256([]byte(providerID + ":" + strings.TrimSpace(credential)))
	return fmt.Sprintf("%s_%s", providerID, hex.EncodeToString(sum[:8]))
}

func loadProviderRemarksMap(providerID string) map[string]string {
	database := db.GetDB()
	if database == nil {
		return nil
	}
	var records []db.ProviderAccountRecord
	if err := database.Select("id", "remark").
		Where("provider = ? AND remark != ''", providerID).
		Find(&records).Error; err != nil || len(records) == 0 {
		return nil
	}
	out := make(map[string]string, len(records))
	for _, r := range records {
		if r.ID != "" && r.Remark != "" {
			out[r.ID] = r.Remark
		}
	}
	return out
}

func saveProviderAccountRemark(providerID, credential, displayEmail, remark string) error {
	database := db.GetDB()
	if database == nil {
		return nil
	}
	now := time.Now()
	id := stableProviderCredID(providerID, credential)
	rec := db.ProviderAccountRecord{
		ID:        id,
		Provider:  providerID,
		Email:     strings.TrimSpace(displayEmail),
		Remark:    remark,
		Status:    "active",
		CreatedAt: now,
		UpdatedAt: now,
	}
	return database.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"email", "remark", "updated_at"}),
	}).Create(&rec).Error
}

func matchesProviderSearch(search string, fields ...string) bool {
	if search == "" {
		return true
	}
	for _, f := range fields {
		if f != "" && strings.Contains(strings.ToLower(f), search) {
			return true
		}
	}
	return false
}
