package db

import (
	"time"
)

// GalleryWork 图像工坊作品持久化模型
type GalleryWork struct {
	ID            string    `gorm:"primaryKey;size:64" json:"id"`
	Prompt        string    `gorm:"type:text;not null" json:"prompt"`
	RevisedPrompt string    `gorm:"type:text" json:"revised_prompt,omitempty"`
	Model         string    `gorm:"size:64;index" json:"model"`
	Size          string    `gorm:"size:32" json:"size"`
	Quality       string    `gorm:"size:32" json:"quality,omitempty"`
	Mode          string    `gorm:"size:32;default:'generations'" json:"mode"`
	Category      string    `gorm:"size:48;default:'general';index" json:"category"`
	Source        string    `gorm:"size:48;default:'image_studio';index" json:"source"`
	ProjectID     string    `gorm:"size:64;index" json:"project_id,omitempty"`
	ProjectTitle  string    `gorm:"size:255;index" json:"project_title,omitempty"`
	RoleName      string    `gorm:"size:128;index" json:"role_name,omitempty"`
	ShotIndex     int       `gorm:"default:0;index" json:"shot_index,omitempty"`
	BatchID       string    `gorm:"size:64;index" json:"batch_id,omitempty"`
	DerivedFrom   []string  `gorm:"serializer:json;type:text" json:"derived_from,omitempty"`
	Tags          []string  `gorm:"serializer:json;type:text" json:"tags,omitempty"`
	StorageType   string    `gorm:"size:32;default:'local'" json:"storage_type"` // local, s3, blob, remote
	FilePath      string    `gorm:"size:255" json:"file_path,omitempty"`
	URL           string    `gorm:"type:text;not null" json:"url"`
	BlobData      []byte    `json:"-"`                          // 仅在无磁盘模式下兜底
	FileSize      int64     `json:"file_size"`
	MimeType      string    `gorm:"size:64;default:'image/png'" json:"mime_type"`
	LatencyMs     int       `json:"latency_ms"`
	IsFavorite    bool      `gorm:"default:false;index" json:"is_favorite"`
	ClientIP      string    `gorm:"size:64" json:"client_ip,omitempty"`
	CreatedAt     time.Time `gorm:"index" json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Conversation AI 对话工作台会话主模型
type Conversation struct {
	ID            string    `gorm:"primaryKey;size:64" json:"id"`
	Title         string    `gorm:"size:255;index" json:"title"`
	Model         string    `gorm:"size:64" json:"model"`
	SystemPrompt  string    `gorm:"type:text" json:"system_prompt,omitempty"`
	PresetID      string    `gorm:"size:64;index" json:"preset_id,omitempty"`
	HeadMessageID string    `gorm:"size:64" json:"head_message_id,omitempty"`
	CustomJSON    string    `gorm:"type:text" json:"custom_json,omitempty"`
	IsPinned      bool      `gorm:"default:false;index" json:"is_pinned"`
	IsArchived    bool      `gorm:"default:false;index" json:"is_archived"`
	Tags          string    `gorm:"size:255" json:"tags,omitempty"`
	ClientIP      string    `gorm:"size:64" json:"client_ip,omitempty"`
	MessageCount  int       `gorm:"default:0" json:"message_count"`
	CreatedAt     time.Time `gorm:"index" json:"created_at"`
	UpdatedAt     time.Time `gorm:"index" json:"updated_at"`
}

// ChatMessageRecord AI 对话消息记录模型（支持基于 ParentID 的分支树与多模态 Parts）
type ChatMessageRecord struct {
	ID              string    `gorm:"primaryKey;size:64" json:"id"`
	ConversationID  string    `gorm:"size:64;index" json:"conversation_id"` // 对应 Conversation.ID
	ParentID        string    `gorm:"size:64;index" json:"parent_id,omitempty"`
	SessionKey      string    `gorm:"size:64;index;default:'default'" json:"session_key,omitempty"` // 兼容旧版单一会话
	Role            string    `gorm:"size:32" json:"role"`                                         // user, assistant, system
	Content         string    `gorm:"type:text" json:"content"`
	PartsJSON       string    `gorm:"type:text" json:"parts_json,omitempty"`
	AttachmentsJSON string    `gorm:"type:text" json:"attachments_json,omitempty"`
	MetadataJSON    string    `gorm:"type:text" json:"metadata_json,omitempty"`
	StatusJSON      string    `gorm:"type:text" json:"status_json,omitempty"`
	Model           string    `gorm:"size:64" json:"model,omitempty"`
	OpenUIMode      bool      `gorm:"default:false" json:"openui_mode"`
	Skill           string    `gorm:"size:32;default:'auto'" json:"skill,omitempty"`
	TokensPrompt    int       `gorm:"default:0" json:"tokens_prompt,omitempty"`
	TokensComp      int       `gorm:"default:0" json:"tokens_comp,omitempty"`
	LatencyMs       int64     `gorm:"default:0" json:"latency_ms,omitempty"`
	Citations       string    `gorm:"type:text" json:"citations,omitempty"` // 格式化 JSON 字符串存放引用来源
	CreatedAt       time.Time `gorm:"index" json:"created_at"`
}

// ChatAgentSettings 只记录能力要求，不保存授权信息。旧角色为空，保留原来的浏览器偏好。
type ChatAgentSettings struct {
	Provider  string `json:"provider,omitempty"`
	Images    bool   `json:"images"`
	Tools     bool   `json:"tools"`
	Memory    string `json:"memory"`
	Knowledge string `json:"knowledge,omitempty"`
}

// ChatPresetRevision 只保留可编辑的配置，避免历史嵌套或回滚时覆盖服务端身份。
type ChatPresetRevision struct {
	Revision     int                `json:"revision"`
	Name         string             `json:"name"`
	Description  string             `json:"description"`
	SystemPrompt string             `json:"system_prompt"`
	DefaultModel string             `json:"default_model,omitempty"`
	Settings     *ChatAgentSettings `json:"settings,omitempty"`
	UpdatedAt    time.Time          `json:"updated_at"`
}

// ChatPreset AI 角色预设与系统提示词模板
type ChatPreset struct {
	Revision     int                  `gorm:"not null;default:1" json:"revision"`
	Settings     *ChatAgentSettings   `gorm:"serializer:json;type:text" json:"settings,omitempty"`
	Versions     []ChatPresetRevision `gorm:"serializer:json;type:text" json:"versions,omitempty"`
	ID           string               `gorm:"primaryKey;size:64" json:"id"`
	Name         string               `gorm:"size:128;not null" json:"name"`
	Description  string               `gorm:"size:255" json:"description"`
	Icon         string               `gorm:"size:64" json:"icon"`
	SystemPrompt string               `gorm:"type:text;not null" json:"system_prompt"`
	DefaultModel string               `gorm:"size:64" json:"default_model,omitempty"`
	IsBuiltin    bool                 `gorm:"default:false;index" json:"is_builtin"`
	SortOrder    int                  `gorm:"default:0;index" json:"sort_order"`
	CreatedAt    time.Time            `json:"created_at"`
	UpdatedAt    time.Time            `json:"updated_at"`
}

// PromptFavorite 提示词广场收藏持久化模型
type PromptFavorite struct {
	PromptID  string    `gorm:"primaryKey;size:128" json:"prompt_id"`
	CreatedAt time.Time `gorm:"index" json:"created_at"`
}

// VideoTaskRecord 视频生成任务持久化模型
type VideoTaskRecord struct {
	ID                string     `gorm:"primaryKey;size:64" json:"id"`
	TaskID            string     `gorm:"size:64;index" json:"task_id"`
	VidID             string     `gorm:"size:64;index" json:"vid_id,omitempty"`
	AccountEmail      string     `gorm:"size:128;index" json:"account_email,omitempty"`
	Provider          string     `gorm:"size:64;index" json:"provider"`
	Model             string     `gorm:"size:64;index" json:"model"`
	Prompt            string     `gorm:"type:text;not null" json:"prompt"`
	ImageURL          string     `gorm:"type:text" json:"image_url,omitempty"`
	AudioURL          string     `gorm:"type:text" json:"audio_url,omitempty"`
	Duration          int        `gorm:"default:5" json:"duration"`
	AspectRatio       string     `gorm:"size:32" json:"aspect_ratio,omitempty"`
	Resolution        string     `gorm:"size:64" json:"resolution,omitempty"`
	Status            string     `gorm:"size:32;index" json:"status"` // PENDING | RUNNING | SUCCEEDED | FAILED
	Progress          int        `gorm:"default:0" json:"progress"`
	VideoURL          string     `gorm:"type:text" json:"video_url,omitempty"`
	LocalFilePath     string     `gorm:"type:text" json:"local_file_path,omitempty"`
	StorageURL        string     `gorm:"type:text" json:"storage_url,omitempty"`
	FileSize          int64      `gorm:"default:0" json:"file_size,omitempty"`
	Width             int        `gorm:"default:0" json:"width,omitempty"`
	Height            int        `gorm:"default:0" json:"height,omitempty"`
	DurationSec       float64    `gorm:"default:0" json:"duration_sec,omitempty"`
	CoverPath         string     `gorm:"type:text" json:"cover_path,omitempty"`
	ErrorMsg          string     `gorm:"type:text" json:"error_msg,omitempty"`
	UpstreamSessionID string     `gorm:"size:128;index" json:"upstream_session_id,omitempty"`
	UpstreamMsgID     string     `gorm:"size:128;index" json:"upstream_msg_id,omitempty"`
	UpstreamSeq       int64      `gorm:"default:0" json:"upstream_seq,omitempty"`
	UpstreamAssetPath string     `gorm:"type:text" json:"upstream_asset_path,omitempty"`
	UpstreamAssetURL  string     `gorm:"type:text" json:"upstream_asset_url,omitempty"`
	ExpectedBytes     int64      `gorm:"default:0" json:"expected_bytes,omitempty"`
	UpstreamMeta      string     `gorm:"type:text" json:"upstream_meta,omitempty"`
	ParentTaskID      string     `gorm:"size:64;index" json:"parent_task_id,omitempty"`
	RootTaskID        string     `gorm:"size:64;index" json:"root_task_id,omitempty"`
	Revision          int        `gorm:"default:1" json:"revision,omitempty"`
	ProjectID         string     `gorm:"size:64;index" json:"project_id,omitempty"`
	ProjectTitle      string     `gorm:"size:255" json:"project_title,omitempty"`
	RoleName          string     `gorm:"size:128;index" json:"role_name,omitempty"`
	ShotIndex         int        `gorm:"default:0;index" json:"shot_index,omitempty"`
	Source            string     `gorm:"size:48;default:'video_studio';index" json:"source,omitempty"`
	BatchID           string     `gorm:"size:64;index" json:"batch_id,omitempty"`
	DerivedFrom       []string   `gorm:"serializer:json;type:text" json:"derived_from,omitempty"`
	SeriesID          string     `gorm:"size:64;index" json:"series_id,omitempty"`
	EpisodeID         string     `gorm:"size:64;index" json:"episode_id,omitempty"`
	ShotID            string     `gorm:"size:64;index" json:"shot_id,omitempty"`
	MuseBindingID     string     `gorm:"size:64;index" json:"muse_binding_id,omitempty"`
	MuseSessionRole   string     `gorm:"size:24" json:"muse_session_role,omitempty"`
	MuseWorkspaceDir  string     `gorm:"size:255" json:"muse_workspace_dir,omitempty"`
	CreatedAt         time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt         time.Time  `gorm:"index" json:"updated_at,omitempty"`
	CompletedAt       *time.Time `json:"completed_at,omitempty"`
}

// AccountRuntimeState 号池节点运行态持久化模型
type AccountRuntimeState struct {
	AccountID         string     `gorm:"primaryKey;size:128" json:"account_id"`
	Status            string     `gorm:"size:32" json:"status"`
	RateLimitedUntil  *time.Time `json:"rate_limited_until,omitempty"`
	ImageLimitedUntil *time.Time `json:"image_limited_until,omitempty"`
	LastError         string     `gorm:"type:text" json:"last_error,omitempty"`
	ErrorCount        int        `gorm:"default:0" json:"error_count"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// PoolAccountRecord ChatGPT 与通用号池账号完整持久化模型（支持凭据、Token、状态、限流与统计同步至 SQLite）
type PoolAccountRecord struct {
	ID                 string     `gorm:"primaryKey;size:128" json:"id"`
	Provider           string     `gorm:"size:64;default:'chatgpt';index" json:"provider"` // chatgpt, etc.
	Type               string     `gorm:"size:32;index" json:"type"`                     // free, puid, noauth
	Email              string     `gorm:"size:128;index" json:"email"`
	Password           string     `gorm:"type:text" json:"password,omitempty"`
	TOTPSecret         string     `gorm:"column:totp_secret;size:128" json:"totp_secret,omitempty"`
	Token              string     `gorm:"type:text" json:"token,omitempty"`
	RefreshToken       string     `gorm:"type:text" json:"refresh_token,omitempty"`
	SessionToken       string     `gorm:"type:text" json:"session_token,omitempty"`
	PUID               string     `gorm:"column:puid;size:128" json:"puid,omitempty"`
	TeamUserID         string     `gorm:"column:team_user_id;size:128" json:"team_user_id,omitempty"`
	ChatGPTAccountID   string     `gorm:"column:chatgpt_account_id;size:128;index" json:"chatgpt_account_id,omitempty"`
	PlanType           string     `gorm:"size:64" json:"plan_type,omitempty"`
	Proxy              string     `gorm:"size:255" json:"proxy,omitempty"`
	Remark             string     `gorm:"type:text" json:"remark,omitempty"`
	Status             string     `gorm:"size:32;index" json:"status"` // active, standby, rate_limited, expired, banned, disabled, pending
	LastError          string     `gorm:"type:text" json:"last_error,omitempty"`
	RenewState         string     `gorm:"size:32" json:"renew_state,omitempty"`
	RenewFailures      int        `gorm:"default:0" json:"renew_failures"`
	LastRenewError     string     `gorm:"type:text" json:"last_renew_error,omitempty"`
	ExpiresAt          *time.Time `json:"expires_at,omitempty"`
	CooldownUntil      *time.Time `json:"cooldown_until,omitempty"`
	ImageCooldownUntil *time.Time `json:"image_cooldown_until,omitempty"`
	TotalCalls         int64      `gorm:"default:0" json:"total_calls"`
	FailedCalls        int64      `gorm:"default:0" json:"failed_calls"`
	LastUsed           *time.Time `json:"last_used,omitempty"`
	CreatedAt          time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt          time.Time  `gorm:"index" json:"updated_at"`
}

// ProxyNodeRecord 代理节点持久化模型（支持按 Runtime Profile 隔离出口代理 IP 列表、Clash 节点元数据与健康状态持久化）
type ProxyNodeRecord struct {
	ID             string     `gorm:"primaryKey;size:64" json:"id"`
	Profile        string     `gorm:"size:32;default:'home';index" json:"profile"` // home | office | vps | 自定义
	URL            string     `gorm:"size:255;index" json:"url"`
	NodeName       string     `gorm:"size:128" json:"node_name,omitempty"`    // 机场原始节点名称（如 "🇺🇸 美国 01"）或手工别名
	Region         string     `gorm:"size:32;index" json:"region,omitempty"`  // US | JP | SG | TW | KR | OTHER
	Source         string     `gorm:"size:32;default:'manual'" json:"source"` // manual | clash_sub | env_seed
	Port           int        `gorm:"default:0" json:"port,omitempty"`        // 多端口映射端口号（如 20001）
	Protocol       string     `gorm:"size:32" json:"protocol"`
	Remark         string     `gorm:"type:text" json:"remark,omitempty"`           // 节点备注
	Enabled        *bool      `gorm:"default:true;index" json:"enabled,omitempty"` // 独立人工启停开关（nil 兼容旧记录，按 Status != disabled 判定）
	ExitIP         string     `gorm:"size:64" json:"exit_ip,omitempty"`            // 探活识别的真实出口 IP
	DetectedRegion string     `gorm:"size:32" json:"detected_region,omitempty"`    // 探活识别的真实出口地区码
	LatencyMs      int64      `gorm:"default:0" json:"latency_ms"`
	Status         string     `gorm:"size:32;default:'active';index" json:"status"` // active | cooling | disabled
	LastError      string     `gorm:"type:text" json:"last_error,omitempty"`
	LastChecked    *time.Time `gorm:"index" json:"last_checked,omitempty"` // 最近一次测活时间（nil = 从未测活，不得视为在线可用）
	CreatedAt      time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt      time.Time  `gorm:"index" json:"updated_at"`
}

// IsEnabled 返回该代理节点是否处于人工启用状态（与运行期自动熔断 cooling 解耦）。
func (r ProxyNodeRecord) IsEnabled() bool {
	if r.Enabled != nil {
		return *r.Enabled
	}
	return r.Status != "disabled"
}

// HasBeenProbed 返回该节点是否至少有过一次测活记录（旧库记录无 last_checked 列时视为未测活）。
func (r ProxyNodeRecord) HasBeenProbed() bool {
	return r.LastChecked != nil && !r.LastChecked.IsZero()
}

// AccountProfileProxyRecord 按 Runtime Profile 隔离持久化账号粘性代理映射，
// 确保 home / office / vps 等不同运行环境拥有各自独立的粘性出口 IP，切换本地 .env 的 APP_PROFILE 时自动恢复且互不覆盖。
type AccountProfileProxyRecord struct {
	ID         string    `gorm:"primaryKey;size:64" json:"id"`
	Profile    string    `gorm:"size:32;index:idx_acct_profile_key" json:"profile"`
	AccountKey string    `gorm:"size:128;index:idx_acct_profile_key" json:"account_key"`
	ProxyURL   string    `gorm:"size:255" json:"proxy_url"`
	NodeName   string    `gorm:"size:128" json:"node_name,omitempty"`
	CreatedAt  time.Time `gorm:"index" json:"created_at"`
	UpdatedAt  time.Time `gorm:"index" json:"updated_at"`
}

func (AccountProfileProxyRecord) TableName() string {
	return "account_profile_proxies"
}

// AccountRestrictionRecord 账号黑名单/手动禁用名单持久化模型
type AccountRestrictionRecord struct {
	ID        string    `gorm:"primaryKey;size:128" json:"id"` // 邮箱或 chatgpt_account_id（小写去重）
	Type      string    `gorm:"size:32;index" json:"type"`     // banned | disabled
	Reason    string    `gorm:"type:text" json:"reason"`
	CreatedAt time.Time `gorm:"index" json:"created_at"`
	UpdatedAt time.Time `gorm:"index" json:"updated_at"`
}

// CustomVoiceModelRecord 自定义/克隆音色持久化模型
type CustomVoiceModelRecord struct {
	ID            string    `gorm:"primaryKey;size:64" json:"id"`
	Name          string    `gorm:"size:128;index" json:"name"`
	Role          string    `gorm:"size:64" json:"role,omitempty"`
	Category      string    `gorm:"size:64" json:"category,omitempty"`
	Gender        string    `gorm:"size:32" json:"gender,omitempty"`
	Locale        string    `gorm:"size:32" json:"locale,omitempty"`
	Transcript    string    `gorm:"type:text" json:"transcript,omitempty"`
	TagsJSON      string    `gorm:"type:text" json:"tags_json,omitempty"`
	SourceURL     string    `gorm:"type:text" json:"source_url,omitempty"`
	SourcePage    string    `gorm:"type:text" json:"source_page,omitempty"`
	SampleExt     string    `gorm:"size:16" json:"sample_ext,omitempty"`
	SampleBytes   int       `gorm:"default:0" json:"sample_bytes,omitempty"`
	CloneEngine   string    `gorm:"size:64" json:"clone_engine,omitempty"`
	ClonedVoiceID string    `gorm:"size:128;index" json:"cloned_voice_id,omitempty"`
	CloneStatus   string    `gorm:"size:32;index" json:"clone_status"`
	Error         string    `gorm:"type:text" json:"error,omitempty"`
	CreatedAt     time.Time `gorm:"index" json:"created_at"`
	UpdatedAt     time.Time `gorm:"index" json:"updated_at"`
}

// ProviderChannelRecord 记录号池中已录入的多模态渠道与账号（持久化至 SQLite 数据库）
type ProviderChannelRecord struct {
	ID           string    `gorm:"primaryKey;size:64" json:"id"`
	ProviderID   string    `gorm:"size:64;index" json:"provider_id"` // jianying, edge_tts, siliconflow, dashscope, jimeng, meta_muse
	ChannelName  string    `gorm:"size:128" json:"channel_name"`
	AuthType     string    `gorm:"size:32" json:"auth_type"` // no_auth, api_key, cookie
	Credential   string    `gorm:"type:text" json:"credential"`
	Status       string    `gorm:"size:32;index" json:"status"` // active, rate_limited, unconfigured, standby
	IsFreeTier   bool      `gorm:"default:true" json:"is_free_tier"`
	Capabilities string    `gorm:"size:255" json:"capabilities"` // tts, video_generation, image_generation
	Description  string    `gorm:"type:text" json:"description"`
	CreatedAt    time.Time `gorm:"index" json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// CredentialFormatPatternRecord 保存 LLM 成功归一化后的脱敏格式模板，用于后续离线自我进化识别。
// InputTemplate / OutputTemplate 必须只包含固定文案与占位符，绝不保存邮箱、密码、TOTP、Cookie 或代理明文。
type CredentialFormatPatternRecord struct {
	ID             string     `gorm:"primaryKey;size:64" json:"id"`
	Provider       string     `gorm:"size:64;uniqueIndex:idx_credential_format_provider_template" json:"provider"`
	CredentialType string     `gorm:"size:32;index" json:"credential_type"`
	InputTemplate  string     `gorm:"type:text;not null;uniqueIndex:idx_credential_format_provider_template" json:"input_template"`
	OutputTemplate string     `gorm:"type:text;not null" json:"output_template"`
	UseCount       int64      `gorm:"default:0" json:"use_count"`
	SuccessCount   int64      `gorm:"default:0" json:"success_count"`
	FailureCount   int64      `gorm:"default:0" json:"failure_count"`
	Enabled        bool       `gorm:"default:true;index" json:"enabled"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
	CreatedAt      time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt      time.Time  `gorm:"index" json:"updated_at"`
}

// AudioGenerationRecord 语音工坊配音作品历史记录持久化模型
type AudioGenerationRecord struct {
	ID        string    `gorm:"primaryKey;size:64" json:"id"`
	VoiceID   string    `gorm:"size:64;index" json:"voice_id"`
	VoiceName string    `gorm:"size:128" json:"voice_name"`
	Provider  string    `gorm:"size:64;index" json:"provider"`
	InputText string    `gorm:"type:text;not null" json:"input_text"`
	Speed     float64   `gorm:"default:1.0" json:"speed"`
	Format    string    `gorm:"size:16;default:'mp3'" json:"format"`
	AudioURL     string    `gorm:"type:text" json:"audio_url"`
	BlobData     []byte    `json:"-"`
	Duration     float64   `json:"duration"`
	ProjectID    string    `gorm:"size:64;index" json:"project_id,omitempty"`
	ProjectTitle string    `gorm:"size:255" json:"project_title,omitempty"`
	RoleName     string    `gorm:"size:128;index" json:"role_name,omitempty"`
	ShotIndex    int       `gorm:"default:0;index" json:"shot_index,omitempty"`
	Source       string    `gorm:"size:48;default:'tts_studio';index" json:"source,omitempty"`
	BatchID      string    `gorm:"size:64;index" json:"batch_id,omitempty"`
	DerivedFrom  []string  `gorm:"serializer:json;type:text" json:"derived_from,omitempty"`
	CreatedAt    time.Time `gorm:"index" json:"created_at"`
}

// ProviderAccountRecord 记录各外部供应商（如 Meta Muse / 即梦等）账号、密码、代理、身份资料、备注与会话 Cookie 持久化
type ProviderAccountRecord struct {
	ID             string     `gorm:"primaryKey;size:128" json:"id"`
	Provider       string     `gorm:"size:64;index" json:"provider"` // meta_muse, jimeng, etc.
	Email          string     `gorm:"size:128;index" json:"email"`
	AccountName    string     `gorm:"size:128" json:"account_name,omitempty"`
	ExternalUserID string     `gorm:"size:128;index" json:"external_user_id,omitempty"`
	ProfileMeta    string     `gorm:"type:text" json:"profile_meta,omitempty"`
	Remark         string     `gorm:"type:text" json:"remark,omitempty"`
	Password       string     `gorm:"type:text" json:"password,omitempty"`
	Cookie         string     `gorm:"type:text" json:"cookie,omitempty"`
	Proxy          string     `gorm:"size:255" json:"proxy,omitempty"`
	Status         string     `gorm:"size:32;index" json:"status"` // active, pending_login, failed, rate_limited
	LastError      string     `gorm:"type:text" json:"last_error,omitempty"`
	TotalCalls     int64      `gorm:"default:0" json:"total_calls"`
	FailedCalls    int64      `gorm:"default:0" json:"failed_calls"`
	LastChecked    *time.Time `json:"last_checked,omitempty"`
	CreatedAt      time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt      time.Time  `gorm:"index" json:"updated_at"`
}

// DramaProjectRecord 短剧工坊无限画布多工程持久化模型
type DramaProjectRecord struct {
	ID            string    `gorm:"primaryKey;size:64" json:"id"`
	Title         string    `gorm:"size:255;index" json:"title"`
	Genre         string    `gorm:"size:64" json:"genre"`
	AspectRatio   string    `gorm:"size:16;default:'9:16'" json:"aspect_ratio"`
	StylePreset   string    `gorm:"size:64" json:"style_preset"`
	RoutingPolicy string    `gorm:"size:32;default:'free_first'" json:"routing_policy"`
	Outline       string    `gorm:"type:text" json:"outline"`
	SchemaVersion int       `gorm:"default:1" json:"schema_version"`
	Revision      int64     `gorm:"default:1" json:"revision"`
	ProjectJSON   string    `gorm:"type:text" json:"project_json,omitempty"`
	LayoutJSON    string    `gorm:"type:text" json:"layout_json,omitempty"`
	GraphJSON     string    `gorm:"type:text" json:"graph_json,omitempty"`
	Status        string    `gorm:"size:32;default:'draft'" json:"status"`
	ShotCount     int       `gorm:"default:0" json:"shot_count"`
	CreatedAt     time.Time `gorm:"index" json:"created_at"`
	UpdatedAt     time.Time `gorm:"index" json:"updated_at"`
}

// DramaRunRecord 短剧后台 DAG 执行 Run 记录
type DramaRunRecord struct {
	ID              string     `gorm:"primaryKey;size:64" json:"id"`
	ProjectID       string     `gorm:"size:64;index" json:"project_id"`
	Status          string     `gorm:"size:32;index" json:"status"` // running, completed, partial, failed, cancelled
	TargetsJSON     string     `gorm:"type:text" json:"targets_json,omitempty"`
	ForceJSON       string     `gorm:"type:text" json:"force_json,omitempty"`
	CandidateNode   string     `json:"candidate_node,omitempty"`
	CandidateTaskID string     `json:"-"`
	Until           string     `gorm:"size:64" json:"until,omitempty"`
	SummaryJSON     string     `gorm:"type:text" json:"summary_json,omitempty"`
	LogsJSON        string     `gorm:"type:text" json:"logs_json,omitempty"`
	Error           string     `gorm:"type:text" json:"error,omitempty"`
	CreatedAt       time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt       time.Time  `gorm:"index" json:"updated_at"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
}

// FreebieDeal 羊毛与免费额度资讯持久化模型
type FreebieDeal struct {
	ID          string    `gorm:"primaryKey;size:64" json:"id"`
	Title       string    `gorm:"size:512;not null;index" json:"title"`
	Summary     string    `gorm:"type:text" json:"summary"`
	URL         string    `gorm:"size:512;uniqueIndex" json:"url"`
	Source      string    `gorm:"size:64;index" json:"source"`       // linuxdo, nodeseek, v2ex, openrouter, official
	Category    string    `gorm:"size:64;default:'welfare';index" json:"category"` // ai, api, vps, card, general
	Author      string    `gorm:"size:128" json:"author,omitempty"`
	Likes       int       `gorm:"default:0" json:"likes"`
	Replies     int       `gorm:"default:0" json:"replies"`
	Views       int       `gorm:"default:0" json:"views"`
	Score       float64   `gorm:"index" json:"score"`                // 综合热度得分
	IsHot       bool      `gorm:"default:false;index" json:"is_hot"` // 是否上热榜
	TagsJSON    string    `gorm:"type:text" json:"tags_json,omitempty"`
	PublishedAt time.Time `gorm:"index" json:"published_at"`
	CrawledAt   time.Time `gorm:"index" json:"crawled_at"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// BatchActionTaskRecord 账号池批量运维异步任务持久化模型
type BatchActionTaskRecord struct {
	ID                string    `gorm:"primaryKey;size:64" json:"id"`
	Provider          string    `gorm:"size:64;index" json:"provider"`
	Action            string    `gorm:"size:64;index" json:"action"`
	ActionLabel       string    `gorm:"size:64" json:"action_label"`
	Status            string    `gorm:"size:32;index" json:"status"` // running | completed | cancelled
	Total             int       `gorm:"default:0" json:"total"`
	Completed         int       `gorm:"default:0" json:"completed"`
	Success           int       `gorm:"default:0" json:"success"`
	Failed            int       `gorm:"default:0" json:"failed"`
	Cancelled         int       `gorm:"default:0" json:"cancelled"`
	CurrentAccountID  string    `gorm:"size:128" json:"current_account_id,omitempty"`
	CurrentEmail      string    `gorm:"size:128" json:"current_email,omitempty"`
	CurrentPhaseLabel string    `gorm:"size:128" json:"current_phase_label,omitempty"`
	CurrentStartedAt  string    `gorm:"size:64" json:"current_started_at,omitempty"`
	QueuedAccountIDs  string    `gorm:"type:text" json:"queued_account_ids,omitempty"` // JSON string
	Results           string    `gorm:"type:text" json:"results"`                     // JSON string
	Dismissed         bool      `gorm:"default:false;index" json:"dismissed"`
	CreatedAt         time.Time `gorm:"index" json:"created_at"`
	UpdatedAt         time.Time `gorm:"index" json:"updated_at"`
}

func (BatchActionTaskRecord) TableName() string {
	return "batch_action_task_records"
}

// SystemSettingRecord 系统配置中心持久化模型（支持 global 与 profile 两级作用域及 AES-GCM 敏感加密）
type SystemSettingRecord struct {
	ID          string    `gorm:"primaryKey;size:128" json:"id"`               // "<scope>:<key>"
	Scope       string    `gorm:"size:32;default:'global';index" json:"scope"` // "global" | "home" | "office" | "vps" | 自定义
	Key         string    `gorm:"size:96;index" json:"key"`
	Category    string    `gorm:"size:32;index" json:"category"`               // gateway | multimodal | pool | proxy | storage
	Value       string    `gorm:"type:text" json:"value,omitempty"`
	ValueCipher string    `gorm:"type:text" json:"-"`
	IsSecret    bool      `gorm:"default:false" json:"is_secret"`
	UpdatedBy   string    `gorm:"size:32;default:'admin'" json:"updated_by"`
	CreatedAt   time.Time `gorm:"index" json:"created_at"`
	UpdatedAt   time.Time `gorm:"index" json:"updated_at"`
}

func (SystemSettingRecord) TableName() string {
	return "system_setting_records"
}

// AssetCollection 用户创意资产合集/分组模型
type AssetCollection struct {
	ID          string    `gorm:"primaryKey;size:64" json:"id"`
	Name        string    `gorm:"size:128;not null;index" json:"name"`
	Description string    `gorm:"type:text" json:"description,omitempty"`
	Color       string    `gorm:"size:32;default:'zinc'" json:"color,omitempty"`
	Icon        string    `gorm:"size:64;default:'folder'" json:"icon,omitempty"`
	SortOrder   int       `gorm:"default:0;index" json:"sort_order"`
	CreatedAt   time.Time `gorm:"index" json:"created_at"`
	UpdatedAt   time.Time `gorm:"index" json:"updated_at"`
}

func (AssetCollection) TableName() string {
	return "asset_collections"
}

// UserAsset 统一用户收藏与创意资产库模型（支持 prompt/image/video/audio/character/scene/prop/text/file）
type UserAsset struct {
	ID             string     `gorm:"primaryKey;size:64" json:"id"`
	Type           string     `gorm:"size:32;not null;index" json:"type"`                  // prompt | image | video | audio | character | scene | prop | text | file
	SubType        string     `gorm:"size:48;index" json:"sub_type,omitempty"`           // image | video | chat_system | general | reference | portrait | voice_sample | etc.
	Title          string     `gorm:"size:255;not null;index" json:"title"`
	Description    string     `gorm:"type:text" json:"description,omitempty"`
	Content        string     `gorm:"type:text" json:"content,omitempty"`                // 提示词正文（英文/主正文）、角色设定、脚本文本等
	ContentZH      string     `gorm:"type:text" json:"content_zh,omitempty"`             // 中文提示词/双语对照正文
	NegativePrompt string     `gorm:"type:text" json:"negative_prompt,omitempty"`        // 负向提示词
	VariablesJSON  string     `gorm:"type:text" json:"variables_json,omitempty"`         // JSON 数组，兼容 PromptPlaza Variable 槽位
	MetaJSON       string     `gorm:"type:text" json:"meta_json,omitempty"`              // JSON 对象（推荐模型/尺寸/模式/运镜/音色/角色属性等）
	CollectionID   string     `gorm:"size:64;index" json:"collection_id,omitempty"`
	ParentAssetID  string     `gorm:"size:64;index" json:"parent_asset_id,omitempty"`    // 所属父资产 ID（如效果图关联的 prompt/character）
	GroupID        string     `gorm:"size:64;index" json:"group_id,omitempty"`           // 复合资产分组 ID
	CoverURL       string     `gorm:"type:text" json:"cover_url,omitempty"`              // 主资产封面图 URL（用于 prompt/character 卡片预览）
	Tags           []string   `gorm:"serializer:json;type:text" json:"tags,omitempty"`
	IsPinned       bool       `gorm:"default:false;index" json:"is_pinned"`
	IsFavorite     bool       `gorm:"default:false;index" json:"is_favorite"`
	Source         string     `gorm:"size:64;default:'manual';index" json:"source"`      // manual | upload | clipboard | url_fetch | image_studio | video_studio | tts_studio | drama_studio | chat | prompt_plaza | gallery | copilot | import
	SourceRefID    string     `gorm:"size:128;index" json:"source_ref_id,omitempty"`     // 源对象 ID（用于幂等同步转存）
	SourceURL      string     `gorm:"type:text" json:"source_url,omitempty"`
	StorageType    string     `gorm:"size:32" json:"storage_type,omitempty"`             // local | tiered_qiniu | memory | blob | remote | inline
	FilePath       string     `gorm:"size:255" json:"file_path,omitempty"`
	URL            string     `gorm:"type:text" json:"url,omitempty"`
	ThumbURL       string     `gorm:"type:text" json:"thumb_url,omitempty"`
	BlobData       []byte     `json:"-"`                                                 // 无磁盘或内存模式下二进制兜底
	FileSize       int64      `gorm:"default:0" json:"file_size"`
	MimeType       string     `gorm:"size:128" json:"mime_type,omitempty"`
	ContentHash    string     `gorm:"size:64;index" json:"content_hash,omitempty"`       // SHA-256 十六进制摘要（用于内容去重）
	UseCount       int64      `gorm:"default:0" json:"use_count"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
	CreatedAt      time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt      time.Time  `gorm:"index" json:"updated_at"`
}

func (UserAsset) TableName() string {
	return "user_assets"
}

// MuseSessionBindingRecord 记录 Meta Muse 双场景（短剧按集 / 视频工坊按批次或任务）主聊/旁聊绑定与 Rollover 链（ADR-0028）。
type MuseSessionBindingRecord struct {
	ID                string     `gorm:"primaryKey;size:64" json:"id"`                                      // "msb_" + uuid[:12]
	ScopeType         string     `gorm:"size:32;not null;index:idx_msb_scope" json:"scope_type"`            // drama_episode | studio_batch | studio_task
	ScopeKey          string     `gorm:"size:192;not null;index:idx_msb_scope" json:"scope_key"`            // drama:{series}:{ep} | studio:batch:{batch} | studio:task:{task}
	SeriesID          string     `gorm:"size:64;index" json:"series_id,omitempty"`
	ProjectID         string     `gorm:"size:64;index" json:"project_id,omitempty"`
	EpisodeID         string     `gorm:"size:64;index" json:"episode_id,omitempty"`
	ShotID            string     `gorm:"size:64;index" json:"shot_id,omitempty"`                            // 旁聊专属：短剧分镜 ID
	BatchID           string     `gorm:"size:64;index" json:"batch_id,omitempty"`
	RootTaskID        string     `gorm:"size:64;index" json:"root_task_id,omitempty"`                       // 视频工坊版本链根任务 ID
	Role              string     `gorm:"size:24;not null;index" json:"role"`                                // master | sidechat
	ProtocolMode      string     `gorm:"size:32;not null;default:'native_sidechat'" json:"protocol_mode"`   // native_sidechat | degraded_thread | legacy_primary
	Status            string     `gorm:"size:24;not null;default:'active';index" json:"status"`             // active | archiving | archived | rolled_over | failed
	AccountID         string     `gorm:"size:128;not null;index:idx_msb_acct_sess" json:"account_id"`
	AccountEmail      string     `gorm:"size:128;index" json:"account_email,omitempty"`
	UpstreamSessionID string     `gorm:"size:128;index:idx_msb_acct_sess" json:"upstream_session_id"`
	Title             string     `gorm:"size:255" json:"title,omitempty"`
	WorkspaceDir      string     `gorm:"size:255;not null" json:"workspace_dir"`                            // /workspace/drama/{series}/{ep} 或 /workspace/studio/{batch}
	ManifestVersion   int        `gorm:"default:0" json:"manifest_version"`                                 // 创建/最近同步时注入的 manifest 版本号
	MasterBindingID   string     `gorm:"size:64;index" json:"master_binding_id,omitempty"`                  // 旁聊指向所属主聊 binding ID
	RootBindingID     string     `gorm:"size:64;index" json:"root_binding_id,omitempty"`                    // Rollover 链首节点 ID
	PrevBindingID     string     `gorm:"size:64;index" json:"prev_binding_id,omitempty"`                    // 上一代主聊 / 上一轮定稿旁聊
	NextBindingID     string     `gorm:"size:64;index" json:"next_binding_id,omitempty"`                    // 滚动后的新一代主聊
	Generation        int        `gorm:"default:1" json:"generation"`                                       // 主聊滚动代数（1, 2, 3...）或同镜头旁聊轮次
	MessageCount      int        `gorm:"default:0" json:"message_count"`
	ShotCount         int        `gorm:"default:0" json:"shot_count"`                                       // 本代主聊承载/定稿的镜头数
	LastSeq           int64      `gorm:"default:0" json:"last_seq"`                                         // 上游最新 seq
	ConfirmedTaskID   string     `gorm:"size:64;index" json:"confirmed_task_id,omitempty"`                  // 旁聊定稿关联的视频任务 ID
	ConfirmedPath     string     `gorm:"size:255" json:"confirmed_path,omitempty"`                          // 旁聊定稿写入 finals/ 的 workspace 路径
	ArchiveReason     string     `gorm:"size:128" json:"archive_reason,omitempty"`                          // confirmed | rollover_seq | rollover_msgs | rollover_shots | rollover_age | manual | account_switch
	MetaJSON          string     `gorm:"type:text" json:"meta_json,omitempty"`
	LastActivityAt    *time.Time `gorm:"index" json:"last_activity_at,omitempty"`
	ArchivedAt        *time.Time `json:"archived_at,omitempty"`
	CreatedAt         time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt         time.Time  `gorm:"index" json:"updated_at"`
}

func (MuseSessionBindingRecord) TableName() string {
	return "muse_session_bindings"
}

// MuseWorkspaceSyncCacheRecord 记录各 Muse 账号沙箱 Workspace 文件与统一资产库 v2 的同步状态缓存（ADR-0028）。
type MuseWorkspaceSyncCacheRecord struct {
	ID             string     `gorm:"primaryKey;size:64" json:"id"`                                      // "mws_" + uuid[:12]
	AccountID      string     `gorm:"size:128;not null;uniqueIndex:idx_mws_acct_path" json:"account_id"`
	WorkspacePath  string     `gorm:"size:255;not null;uniqueIndex:idx_mws_acct_path" json:"workspace_path"` // 归一化 /workspace/...
	ScopeKey       string     `gorm:"size:192;index" json:"scope_key,omitempty"`
	VaultAssetID   string     `gorm:"size:64;index" json:"vault_asset_id,omitempty"`
	SourceRefType  string     `gorm:"size:32;default:'vault_asset'" json:"source_ref_type"`              // vault_asset | video_task | gallery_work | manifest | inline
	SourceRefID    string     `gorm:"size:128;index" json:"source_ref_id,omitempty"`
	ContentHash    string     `gorm:"size:64;not null;index" json:"content_hash"`                        // SHA-256 hex
	FileSize       int64      `gorm:"default:0" json:"file_size"`
	MimeType       string     `gorm:"size:128" json:"mime_type,omitempty"`
	SyncMethod     string     `gorm:"size:32;default:'noise_fs_write'" json:"sync_method"`               // noise_fs_write | dom_upload | upstream_native
	Status         string     `gorm:"size:24;default:'synced';index" json:"status"`                      // pending | synced | stale | failed
	LastError      string     `gorm:"type:text" json:"last_error,omitempty"`
	LastVerifiedAt *time.Time `json:"last_verified_at,omitempty"`
	SyncedAt       *time.Time `json:"synced_at,omitempty"`
	CreatedAt      time.Time  `gorm:"index" json:"created_at"`
	UpdatedAt      time.Time  `gorm:"index" json:"updated_at"`
}

func (MuseWorkspaceSyncCacheRecord) TableName() string {
	return "muse_workspace_sync_cache"
}

// MuseWorkspaceManifestRecord 保存每个作用域精简 manifest.md 的本地持久化真源快照与结构化元数据（ADR-0028）。
type MuseWorkspaceManifestRecord struct {
	ScopeKey       string    `gorm:"primaryKey;size:192" json:"scope_key"`
	ScopeType      string    `gorm:"size:32;not null;index" json:"scope_type"`
	WorkspaceDir   string    `gorm:"size:255;not null" json:"workspace_dir"`
	ManifestPath   string    `gorm:"size:255;not null" json:"manifest_path"` // {workspace_dir}/manifest.md
	Version        int       `gorm:"default:1" json:"version"`
	ContentHash    string    `gorm:"size:64;not null" json:"content_hash"`
	ContentMD      string    `gorm:"type:text;not null" json:"content_md"`
	StructuredJSON string    `gorm:"type:text" json:"structured_json,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `gorm:"index" json:"updated_at"`
}

func (MuseWorkspaceManifestRecord) TableName() string {
	return "muse_workspace_manifests"
}


