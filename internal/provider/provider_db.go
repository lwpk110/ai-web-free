package provider

import (
	"time"

	"ai-web-free/internal/db"

	"gorm.io/gorm/clause"
)

func loadProviderAccountRecords(providerID string) []db.ProviderAccountRecord {
	database := db.GetDB()
	if database == nil {
		return nil
	}
	var records []db.ProviderAccountRecord
	if err := database.Where("provider = ?", providerID).Order("created_at asc").Find(&records).Error; err != nil {
		return nil
	}
	return records
}

func upsertProviderAccountRecord(rec db.ProviderAccountRecord) bool {
	database := db.GetDB()
	if database == nil || rec.ID == "" || rec.Provider == "" {
		return false
	}
	now := time.Now()
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now
	updateCols := []string{
		"provider",
		"email",
		"account_name",
		"external_user_id",
		"profile_meta",
		"cookie",
		"status",
		"last_error",
		"total_calls",
		"failed_calls",
		"updated_at",
	}
	if rec.Remark != "" {
		updateCols = append(updateCols, "remark")
	}
	return database.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns(updateCols),
	}).Create(&rec).Error == nil
}

func updateProviderAccountStateInDB(providerID, id, status string, totalCalls, failedCalls int64) {
	database := db.GetDB()
	if database == nil || id == "" || providerID == "" {
		return
	}
	_ = database.Model(&db.ProviderAccountRecord{}).
		Where("provider = ? AND id = ?", providerID, id).
		Updates(map[string]interface{}{
			"status":       status,
			"total_calls":  totalCalls,
			"failed_calls": failedCalls,
			"updated_at":   time.Now(),
		}).Error
}

func deleteProviderAccountFromDB(providerID, id string) {
	database := db.GetDB()
	if database == nil || id == "" || providerID == "" {
		return
	}
	_ = database.Where("provider = ? AND id = ?", providerID, id).Delete(&db.ProviderAccountRecord{}).Error
}
