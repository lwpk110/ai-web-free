package handler

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"ai-web-free/internal/db"
	"ai-web-free/internal/provider"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	studioAdminScope    = "studio:admin"
	studioVoiceScopeKey = "studio_voice_scope"
	studioSampleLimit   = 8 << 20
	studioPreviewText   = "你好，这是一段用于试听音色的台词。"
)

type studioVoiceInput struct {
	Provider    string `json:"provider"`
	Model       string `json:"model"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Prompt      string `json:"voice_prompt"`
	PreviewText string `json:"preview_text"`
	AudioURL    string `json:"audio_url"`
	Audio       string `json:"-"`
}

type studioVoiceService struct {
	db       *gorm.DB
	registry *provider.Registry
}

func (h *AudioHandler) studioVoices() studioVoiceService {
	database := h.ensureRuntime().DB
	if database == nil {
		database = db.GetDB()
	}
	return studioVoiceService{db: database, registry: h.registry}
}

func studioVoiceErr(status int, code, message string) *provider.StudioVoiceError {
	return &provider.StudioVoiceError{Status: status, Code: code, Message: message}
}

func (s studioVoiceService) adapter(id string) (provider.StudioVoiceProvider, error) {
	if s.registry != nil {
		raw, _ := s.registry.Get(id)
		if p, ok := raw.(provider.StudioVoiceProvider); ok {
			return p, nil
		}
	}
	return nil, studioVoiceErr(503, "voice_channel_unavailable", "未配置该付费音色渠道")
}

func (s studioVoiceService) get(ctx context.Context, scope, id string) (db.StudioVoiceRecord, error) {
	var r db.StudioVoiceRecord
	if scope == "" {
		return r, studioVoiceErr(404, "voice_not_found", "找不到该定制音色")
	}
	if s.db == nil {
		return r, studioVoiceErr(503, "voice_storage_unavailable", "音色存储不可用")
	}
	err := s.db.WithContext(ctx).Where("scope = ? AND id = ?", scope, id).First(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = studioVoiceErr(404, "voice_not_found", "找不到该定制音色")
	}
	return r, err
}

func studioBinding(r db.StudioVoiceRecord) provider.VoiceBinding {
	return provider.VoiceBinding{Model: r.Model, Workspace: r.Workspace, Endpoint: r.Endpoint, CredentialRef: r.CredentialRef}
}

func (s studioVoiceService) create(ctx context.Context, scope, key string, in studioVoiceInput) (db.StudioVoiceRecord, error) {
	var record db.StudioVoiceRecord
	if scope == "" || s.db == nil {
		return record, studioVoiceErr(503, "voice_storage_unavailable", "音色存储不可用")
	}
	if key == "" || len(key) > 128 {
		return record, studioVoiceErr(400, "voice_request_id_invalid", "请提供有效的 Idempotency-Key")
	}
	if in.Kind != "clone" && in.Kind != "design" {
		return record, studioVoiceErr(400, "voice_kind_invalid", "请选择复刻或设计")
	}
	if in.Provider == "" {
		return record, studioVoiceErr(400, "voice_channel_required", "请选择音色渠道")
	}
	in.Name, in.Prompt, in.PreviewText, in.AudioURL = strings.TrimSpace(in.Name), strings.TrimSpace(in.Prompt), strings.TrimSpace(in.PreviewText), strings.TrimSpace(in.AudioURL)
	if in.Name == "" {
		if in.Kind == "clone" {
			in.Name = "复刻音色"
		} else {
			in.Name = "设计音色"
		}
	}
	if in.PreviewText == "" {
		in.PreviewText = studioPreviewText
	}
	if utf8.RuneCountInString(in.Name) > 80 || utf8.RuneCountInString(in.PreviewText) > 100 || utf8.RuneCountInString(in.Prompt) > 500 {
		return record, studioVoiceErr(400, "voice_text_invalid", "请缩短音色名称、音色描述或试听文案")
	}
	if in.Kind == "design" && in.Prompt == "" {
		return record, studioVoiceErr(400, "voice_prompt_required", "请填写音色描述")
	}
	if in.Kind == "clone" && (in.Audio == "") == (in.AudioURL == "") {
		return record, studioVoiceErr(400, "voice_audio_required", "请上传参考音频或填写音频直链，二选一")
	}
	raw, _ := json.Marshal(in)
	sum := sha256.New()
	sum.Write(raw)
	sum.Write([]byte(in.Audio))
	digest := hex.EncodeToString(sum.Sum(nil))
	getExisting := func() (db.StudioVoiceRecord, error) {
		var saved db.StudioVoiceRecord
		err := s.db.WithContext(ctx).Where("scope = ? AND request_key = ?", scope, key).First(&saved).Error
		if err == nil && saved.Digest != digest {
			return saved, studioVoiceErr(409, "voice_request_conflict", "该提交编号已用于另一份表单")
		}
		return saved, err
	}
	if r, err := getExisting(); !errors.Is(err, gorm.ErrRecordNotFound) {
		return r, err
	}
	if in.AudioURL != "" {
		u, err := provider.ValidatePublicMediaURL(in.AudioURL, false)
		if err != nil || u.User != nil || len(in.AudioURL) > 2048 {
			return record, studioVoiceErr(400, "voice_audio_url_invalid", "请输入可公开访问的 HTTP(S) 音频直链")
		}
		in.Audio = in.AudioURL
	}
	p, err := s.adapter(in.Provider)
	if err != nil {
		return record, err
	}
	b, err := p.BindStudioVoice(in.Kind, in.Model)
	if err != nil {
		return record, err
	}
	correlation := strings.ReplaceAll(uuid.NewString(), "-", "")[:9]
	record = db.StudioVoiceRecord{ID: provider.StudioVoiceIDPrefix + correlation, Scope: scope, RequestKey: key, Digest: digest, Provider: in.Provider, Model: b.Model, Workspace: b.Workspace, Endpoint: b.Endpoint, CredentialRef: b.CredentialRef, Name: in.Name, Kind: in.Kind, Status: "creating", PreviewText: in.PreviewText}
	inserted := s.db.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "scope"}, {Name: "request_key"}}, DoNothing: true}).Create(&record)
	if inserted.Error != nil {
		return record, inserted.Error
	}
	if inserted.RowsAffected == 0 {
		return getExisting()
	}
	// 创建调用不可重放。即使浏览器已断开，也要记录上游结果。
	upstream, cancel := context.WithTimeout(context.WithoutCancel(ctx), 65*time.Second)
	defer cancel()
	created, err := p.CreateStudioVoice(upstream, b, provider.StudioVoiceCreate{Kind: in.Kind, Name: in.Name, Prompt: in.Prompt, PreviewText: in.PreviewText, Audio: in.Audio, Correlation: correlation})
	saveCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	updates := map[string]any{}
	if err != nil {
		detail := provider.StudioVoiceErrorDetails(err)
		updates["status"], updates["failure"], updates["request_id"] = "unknown", "提交结果待确认。刷新状态即可查询，请勿重复创建。", detail.RequestID
		if detail.Status < 500 || detail.Code == "voice_binding_unavailable" {
			updates["status"], updates["failure"] = "failed", detail.Message
		}
	} else {
		updates["upstream_id"], updates["request_id"] = created.ID, created.RequestID
		if len(created.Preview) > 0 {
			updates["preview_data"], updates["preview_mime"] = created.Preview, created.PreviewMIME
		}
	}
	if err := s.db.WithContext(saveCtx).Model(&record).Updates(updates).Error; err != nil {
		return record, err
	}
	return s.get(saveCtx, scope, record.ID)
}

func (s studioVoiceService) refresh(ctx context.Context, scope, id string) (db.StudioVoiceRecord, error) {
	r, err := s.get(ctx, scope, id)
	if err != nil || (r.Status != "creating" && r.Status != "unknown") {
		return r, err
	}
	if r.UpstreamID == "" && r.Status == "creating" && time.Since(r.UpdatedAt) < 70*time.Second {
		return r, nil
	}
	p, err := s.adapter(r.Provider)
	if err != nil {
		return r, err
	}
	b := studioBinding(r)
	if r.UpstreamID == "" {
		if finder, ok := p.(provider.StudioVoiceReconciler); ok {
			r.UpstreamID, err = finder.FindStudioVoice(ctx, b, provider.StudioVoiceCreate{Kind: r.Kind, Correlation: strings.TrimPrefix(r.ID, provider.StudioVoiceIDPrefix)})
			if err != nil {
				return r, err
			}
		}
		if r.UpstreamID == "" {
			if err := s.db.WithContext(ctx).Model(&r).Where("upstream_id = ? AND status = ?", "", "creating").Updates(map[string]any{"status": "unknown", "failure": "找不到可确认的上游音色，可稍后再查询"}).Error; err != nil {
				return r, err
			}
			return s.get(ctx, scope, id)
		}
	}
	status, err := p.QueryStudioVoice(ctx, b, r.UpstreamID)
	if err != nil {
		return r, err
	}
	failure := ""
	if status == "failed" {
		failure = "渠道未能部署该音色，请检查样本或描述"
	}
	if err := s.db.WithContext(ctx).Model(&r).Where("status IN ?", []string{"creating", "unknown"}).Updates(map[string]any{"status": status, "upstream_id": r.UpstreamID, "failure": failure}).Error; err != nil {
		return r, err
	}
	return s.get(ctx, scope, id)
}

func (s studioVoiceService) synthesize(ctx context.Context, scope, id, text string, speed float64) (db.StudioVoiceRecord, provider.StudioVoiceAudio, error) {
	r, err := s.get(ctx, scope, id)
	var a provider.StudioVoiceAudio
	if err != nil {
		return r, a, err
	}
	if r.Status == "creating" && r.UpstreamID != "" {
		r, err = s.refresh(ctx, scope, id)
		if err != nil {
			return r, a, err
		}
	}
	if r.Status != "ready" {
		return r, a, studioVoiceErr(409, "voice_not_ready", "定制音色还未就绪，请先查看音色状态")
	}
	p, err := s.adapter(r.Provider)
	if err != nil {
		return r, a, err
	}
	a, err = p.SynthesizeStudioVoice(ctx, studioBinding(r), r.UpstreamID, text, speed)
	if err == nil && (len(a.Data) == 0 || !strings.HasPrefix(a.MIME, "audio/")) {
		err = studioVoiceErr(502, "voice_audio_missing", "渠道未返回有效音频")
	}
	return r, a, err
}

func writeStudioVoiceError(c *gin.Context, err error) {
	detail := provider.StudioVoiceErrorDetails(err)
	c.JSON(detail.Status, gin.H{"error": gin.H{"code": detail.Code, "message": detail.Message, "request_id": detail.RequestID}})
}

func markStudioVoiceAdmin(c *gin.Context) {
	c.Set(studioVoiceScopeKey, studioAdminScope)
	c.Next()
}

func studioVoiceScope(c *gin.Context) string { return c.GetString(studioVoiceScopeKey) }

func (h *AudioHandler) StudioVoiceCapabilities(c *gin.Context) {
	s := h.studioVoices()
	out := []provider.StudioVoiceCapability{}
	if s.registry != nil {
		for _, d := range s.registry.ListDescriptors() {
			if p, err := s.adapter(d.ID); err == nil {
				out = append(out, p.StudioVoiceCapability())
			}
		}
	}
	c.JSON(200, gin.H{"channels": out})
}

type studioVoiceView struct {
	db.StudioVoiceRecord
	HasPreview bool `json:"has_preview"`
}

func viewStudioVoice(r db.StudioVoiceRecord) studioVoiceView {
	return studioVoiceView{r, r.PreviewMIME != ""}
}

func (h *AudioHandler) ListStudioVoices(c *gin.Context) {
	s := h.studioVoices()
	records := []db.StudioVoiceRecord{}
	if s.db == nil {
		writeStudioVoiceError(c, studioVoiceErr(503, "voice_storage_unavailable", "音色存储不可用"))
		return
	}
	if err := s.db.WithContext(c.Request.Context()).Where("scope = ?", studioVoiceScope(c)).Omit("PreviewData").Order("created_at DESC").Find(&records).Error; err != nil {
		writeStudioVoiceError(c, err)
		return
	}
	voices := make([]studioVoiceView, 0, len(records))
	for _, record := range records {
		voices = append(voices, viewStudioVoice(record))
	}
	c.JSON(200, gin.H{"voices": voices})
}

func (h *AudioHandler) CreateStudioVoice(c *gin.Context) {
	var in studioVoiceInput
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, studioSampleLimit+(1<<20))
	if strings.HasPrefix(c.GetHeader("Content-Type"), "multipart/form-data") {
		if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
			writeStudioVoiceError(c, studioVoiceErr(400, "voice_audio_invalid", "无法读取参考音频，最大支持 8 MB"))
			return
		}
		defer c.Request.MultipartForm.RemoveAll()
		in = studioVoiceInput{Provider: c.PostForm("provider"), Model: c.PostForm("model"), Kind: c.PostForm("kind"), Name: c.PostForm("name"), PreviewText: c.PostForm("preview_text"), AudioURL: c.PostForm("audio_url")}
		f, _, err := c.Request.FormFile("audio")
		if err == nil {
			defer f.Close()
			data, err := io.ReadAll(io.LimitReader(f, studioSampleLimit+1))
			mime := http.DetectContentType(data)
			if err != nil || len(data) > studioSampleLimit || (mime != "audio/wave" && mime != "audio/wav" && mime != "audio/mpeg" && mime != "audio/ogg" && mime != "audio/flac") {
				writeStudioVoiceError(c, studioVoiceErr(400, "voice_audio_invalid", "请上传 8 MB 以内可识别的 WAV、MP3、OGG 或 FLAC 文件"))
				return
			}
			if mime == "audio/wave" {
				mime = "audio/wav"
			}
			in.Audio = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
		}
	} else if err := c.ShouldBindJSON(&in); err != nil {
		writeStudioVoiceError(c, studioVoiceErr(400, "voice_input_invalid", "无法读取音色表单"))
		return
	}
	h.createStudioVoiceResponse(c, in, false)
}

func (h *AudioHandler) createStudioVoiceResponse(c *gin.Context, in studioVoiceInput, legacy bool) {
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if legacy && key == "" {
		key = uuid.NewString()
	}
	rec, err := h.studioVoices().create(c.Request.Context(), studioVoiceScope(c), key, in)
	if err != nil {
		writeStudioVoiceError(c, err)
		return
	}
	if legacy {
		if rec.Status == "failed" || rec.Status == "unknown" {
			c.JSON(502, gin.H{"error": rec.Failure, "voice_id": rec.ID})
			return
		}
		c.JSON(200, gin.H{"voice_id": rec.ID, "status": rec.Status, "preview_url": "/admin/api/v1/audio/custom-voices/" + rec.ID + "/preview"})
		return
	}
	c.JSON(202, viewStudioVoice(rec))
}

func (h *AudioHandler) RefreshStudioVoice(c *gin.Context) {
	r, err := h.studioVoices().refresh(c.Request.Context(), studioVoiceScope(c), c.Param("id"))
	if err != nil {
		writeStudioVoiceError(c, err)
		return
	}
	c.JSON(200, viewStudioVoice(r))
}

func (h *AudioHandler) PreviewStudioVoice(c *gin.Context) {
	h.previewStudioVoice(c, c.Param("id"), c.Request.Method == http.MethodPost)
}

func (h *AudioHandler) previewStudioVoice(c *gin.Context, id string, create bool) {
	s := h.studioVoices()
	ctx := c.Request.Context()
	scope := studioVoiceScope(c)
	r, err := s.get(ctx, scope, id)
	if err != nil {
		writeStudioVoiceError(c, err)
		return
	}
	if len(r.PreviewData) == 0 && create {
		if r.Status != "ready" {
			writeStudioVoiceError(c, studioVoiceErr(409, "voice_not_ready", "音色就绪后才能生成试听"))
			return
		}
		lock := s.db.WithContext(ctx).Model(&r).Where("(preview_state = ? OR preview_state IS NULL) AND (preview_mime = ? OR preview_mime IS NULL)", "", "").Update("preview_state", "generating")
		if lock.Error != nil {
			writeStudioVoiceError(c, lock.Error)
			return
		}
		if lock.RowsAffected == 0 {
			writeStudioVoiceError(c, studioVoiceErr(409, "voice_preview_pending", "试听已提交或结果待确认，可直接使用已就绪的音色合成"))
			return
		}
		previewCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 65*time.Second)
		defer stop()
		_, a, err := s.synthesize(previewCtx, scope, id, r.PreviewText, 1)
		save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err != nil {
			detail := provider.StudioVoiceErrorDetails(err)
			next := "unknown"
			if detail.Status < 500 || detail.Code == "voice_binding_unavailable" {
				next = ""
			}
			if updateErr := s.db.WithContext(save).Model(&r).Update("preview_state", next).Error; updateErr != nil {
				writeStudioVoiceError(c, updateErr)
				return
			}
			writeStudioVoiceError(c, err)
			return
		}
		r.PreviewData, r.PreviewMIME = a.Data, a.MIME
		if err := s.db.WithContext(save).Model(&r).Updates(map[string]any{"preview_data": a.Data, "preview_mime": a.MIME, "preview_state": "ready"}).Error; err != nil {
			writeStudioVoiceError(c, err)
			return
		}
	}
	if len(r.PreviewData) == 0 {
		writeStudioVoiceError(c, studioVoiceErr(404, "voice_preview_missing", "尚无试听音频"))
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Voice-Cache", "hit")
	c.Data(200, r.PreviewMIME, r.PreviewData)
}
