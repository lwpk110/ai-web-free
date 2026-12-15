package db

import "time"

// StudioVoiceRecord 保留定制音色绑定，避免后续合成随机切换账号或模型。
type StudioVoiceRecord struct {
	ID            string    `gorm:"primaryKey;size:64" json:"voice_id"`
	Scope         string    `gorm:"size:128;uniqueIndex:studio_voice_request,priority:1" json:"-"`
	RequestKey    string    `gorm:"size:128;uniqueIndex:studio_voice_request,priority:2" json:"-"`
	Digest        string    `gorm:"size:64" json:"-"`
	Provider      string    `json:"provider"`
	Name          string    `json:"name"`
	Kind          string    `json:"kind"`
	Model         string    `json:"model"`
	Workspace     string    `json:"-"`
	Endpoint      string    `json:"-"`
	CredentialRef string    `json:"-"`
	UpstreamID    string    `json:"-"`
	RequestID     string    `json:"request_id,omitempty"`
	Status        string    `json:"status"`
	Failure       string    `json:"status_reason,omitempty"`
	PreviewText   string    `json:"-"`
	PreviewData   []byte    `json:"-"`
	PreviewMIME   string    `json:"-"`
	PreviewState  string    `json:"-"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}
