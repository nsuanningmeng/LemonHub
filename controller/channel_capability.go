package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var (
	errCapabilityInvalid = errors.New("invalid capability configuration")
	errCapabilityUnsafe  = errors.New("unsupported probe route")
	errCapabilityBusy    = errors.New("probe worker busy")
)

func capabilityError(c *gin.Context, err error) {
	key := i18n.MsgDatabaseError
	switch {
	case errors.Is(err, errCapabilityInvalid):
		key = i18n.MsgInvalidParams
	case errors.Is(err, gorm.ErrRecordNotFound):
		key = i18n.MsgNotFound
	case errors.Is(err, model.ErrCapabilityDuplicate):
		key = i18n.MsgAlreadyExists
	case errors.Is(err, model.ErrCapabilityBudget):
		key = i18n.MsgCapabilityBudget
	case errors.Is(err, model.ErrCapabilityDisabled):
		key = i18n.MsgFeatureDisabled
	case errors.Is(err, model.ErrCapabilityRunning), errors.Is(err, errCapabilityBusy):
		key = i18n.MsgCapabilityBusy
	case errors.Is(err, model.ErrCapabilityCooldown):
		key = i18n.MsgCapabilityCooldown
	case errors.Is(err, model.ErrCapabilityLocked):
		key = i18n.MsgCapabilityLocked
	case errors.Is(err, model.ErrCapabilityChanged):
		key = i18n.MsgCapabilityChanged
	case errors.Is(err, errCapabilityUnsafe):
		key = i18n.MsgCapabilityUnsupported
	}
	common.ApiErrorI18n(c, key)
}

// Only aggregates cross the admin API. Prompt groups, actors and replay
// fingerprints are private to the learner.
type capabilityProtocolSelection struct {
	Status           string `json:"status"`
	UpstreamProtocol string `json:"upstream_protocol,omitempty"`
	ProbeIngress     string `json:"probe_ingress,omitempty"`
	Source           string `json:"source,omitempty"`
	SucceededAt      int64  `json:"succeeded_at,omitempty"`
	UnsupportedAt    int64  `json:"unsupported_at,omitempty"`
}

type capabilityView struct {
	ProtocolSelection capabilityProtocolSelection `json:"protocol_selection"`
	model.ChannelCapability
	Behavior          service.BehaviorSummary `json:"behavior"`
	RecallGuardTokens int                     `json:"recall_guard_tokens,omitempty"`
	RecallGuardUntil  int64                   `json:"recall_guard_until,omitempty"`
	EffectiveTokens   int                     `json:"effective_tokens"`
	ProbeOutputLimit  int                     `json:"probe_output_limit"`
}

func channelCapabilityView(p model.ChannelCapability, peers ...model.ChannelCapability) capabilityView {
	if p.InitialProbeMode == "" {
		p.InitialProbeMode = "on_demand"
	}
	if p.BehaviorMode == "" {
		p.BehaviorMode = "auto"
	}
	summary := service.CapabilityBehaviorSummary(&p)
	selection := capabilityProtocolSelection{Status: "unknown"}
	if p.State != "stale" {
		if candidates := service.CapabilityProtocolCandidates(p, peers, time.Now()); len(candidates) != 0 {
			e := candidates[0]
			selection.UpstreamProtocol, selection.ProbeIngress, selection.Source = e.UpstreamProtocol, e.Ingress, e.Source
			if e.Unsupported {
				selection.Status, selection.UnsupportedAt = "unsupported", e.At/1000
			} else {
				selection.Status, selection.SucceededAt = "ready", e.At/1000
			}
		}
	}
	var guardTokens int
	var guardUntil int64
	for _, g := range service.ActiveRecallGuards(&p, time.Now()) {
		if guardTokens == 0 || g.Tokens < guardTokens {
			guardTokens = g.Tokens
		}
		if guardUntil == 0 || g.Until < guardUntil {
			guardUntil = g.Until
		}
	}
	p.BehaviorData, p.ProtocolData, p.RecallData = "", "", ""
	window := service.CapabilityProtectionWindow(p)
	if p.State == "stale" {
		window, p.ProtectionReason = 0, "route_changed"
	} else if p.ProtectionAt == 0 {
		switch {
		case p.Strategy == "monitor" && p.ReinforceAt == 0:
			p.ProtectionReason = "monitor"
		case guardTokens > 0:
			p.ProtectionReason = "prefix_loss"
		case p.Strategy == "auto" && p.DeclineUntil > time.Now().Unix():
			p.ProtectionReason = "instruction_decline"
		case p.Strategy == "auto" && p.State == "pending":
			p.ProtectionReason = "usage_anomaly"
		case p.Strategy == "auto" && window == 0:
			p.ProtectionReason = "unconfirmed"
		case window == 0:
			p.ProtectionReason = "unknown_window"
		default:
			p.ProtectionReason = "within_window"
		}
	}
	return capabilityView{RecallGuardTokens: guardTokens, RecallGuardUntil: guardUntil, EffectiveTokens: window, ChannelCapability: p, ProtocolSelection: selection, Behavior: summary, ProbeOutputLimit: capabilityProbeOutputLimit(p)}
}

func ListChannelCapabilities(c *gin.Context) {
	profiles, settings, _, err := loadCapabilityProfiles(c.Request.Context(), false)
	if err != nil {
		capabilityError(c, err)
		return
	}
	total, byChannel, err := model.CapabilityUsageToday()
	if err != nil {
		capabilityError(c, err)
		return
	}
	history, err := model.RecentCapabilityProbes()
	if err != nil {
		capabilityError(c, err)
		return
	}
	// Bound resident learner data even for a large admin list. The response
	// contains summaries only and must never retain the private histories.
	// Index once. A key-specific view needs at most four matching
	// siblings and four channel-wide profiles, even on large key pools.
	grouped := make(map[capabilityRoute][]model.ChannelCapability)
	for _, p := range profiles {
		if p.ProtocolData == "" || p.State == "stale" {
			continue
		}
		key := capabilityRoute{channel: p.ChannelID, model: p.Model, key: p.KeyFingerprint}
		grouped[key] = append(grouped[key], p)
		key.key = "*"
		grouped[key] = append(grouped[key], p)
	}
	views := make([]capabilityView, 0, len(profiles))
	for chunk := range slices.Chunk(profiles, 64) {
		ids := make([]int, len(chunk))
		for i := range chunk {
			ids[i] = chunk[i].ID
		}
		histories, err := model.CapabilityHistories(c.Request.Context(), ids)
		if err != nil {
			capabilityError(c, err)
			return
		}
		for _, p := range chunk {
			if h := histories[p.ID]; h.ConfigVersion == p.ConfigVersion {
				p.BehaviorData = h.BehaviorData
			}
			key := capabilityRoute{channel: p.ChannelID, model: p.Model, key: "*"}
			peers := grouped[key]
			if p.KeyFingerprint != "" {
				key.key = p.KeyFingerprint
				matching := grouped[key]
				key.key = ""
				peers = slices.Concat(matching, grouped[key])
			}
			view := channelCapabilityView(p, peers...)
			if !settings.Enabled {
				view.RecallGuardTokens, view.RecallGuardUntil = 0, 0
				view.EffectiveTokens, view.ProtectionReason = 0, "disabled"
			}
			views = append(views, view)
		}
	}
	if settings.GeminiDefaults == nil {
		settings.GeminiDefaults = common.GetPointer(true)
	}
	common.ApiSuccess(c, gin.H{"profiles": views, "settings": settings, "history": history, "used_today": total, "channel_usage": byChannel})
}

func SaveCapabilitySettings(c *gin.Context) {
	// Older dashboards must not accidentally lift the Gemini-only spending restriction.
	var opt struct {
		model.CapabilitySettings
		GeminiOnly *bool `json:"gemini_only"`
	}
	if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 16384), &opt); err != nil ||
		opt.DailyTokens < 0 || opt.DailyTokens > 100000000 || opt.ChannelDailyTokens < 0 || opt.ChannelDailyTokens > 100000000 ||
		opt.CooldownHours < 1 || opt.CooldownHours > 720 || opt.AnomalyThreshold < 2 || opt.AnomalyThreshold > 100 {
		capabilityError(c, errCapabilityInvalid)
		return
	}
	if opt.GeminiOnly != nil {
		opt.CapabilitySettings.GeminiOnly = *opt.GeminiOnly
	}
	if err := model.SaveCapabilitySettingsPatch(opt.CapabilitySettings, opt.GeminiOnly == nil); err != nil {
		capabilityError(c, err)
		return
	}
	saved, err := model.GetCapabilitySettingsContext(c.Request.Context())
	if err != nil {
		capabilityError(c, err)
		return
	}
	if saved.GeminiDefaults == nil {
		saved.GeminiDefaults = common.GetPointer(true)
	}
	refreshCapabilityPolicies()
	common.ApiSuccess(c, saved)
}

// Only this allowlist can be set by the administrator. All measurements,
// fingerprints, lease and accounting fields belong to the server.
type capabilityEdit struct {
	ChannelID        int    `json:"channel_id"`
	Model            string `json:"model"`
	Protocol         string `json:"protocol"`
	KeyIndex         *int   `json:"key_index"`
	Strategy         string `json:"strategy"`
	ContextLimit     int    `json:"context_limit"`
	ReserveTokens    int    `json:"reserve_tokens"`
	ReinforceAt      int    `json:"reinforce_at"`
	Reminder         string `json:"reminder"`
	ProbeTarget      int    `json:"probe_target"`
	AutoProbe        bool   `json:"auto_probe"`
	InitialProbeMode string `json:"initial_probe_mode"`
	Locked           bool   `json:"locked"`
	ConfigVersion    int64  `json:"config_version"`
	BehaviorMode     string `json:"behavior_mode"`
	RequireJSON      bool   `json:"require_json"`
	RequiredText     string `json:"required_text"`
	ForbiddenText    string `json:"forbidden_text"`
	ReplyLanguage    string `json:"reply_language"`
	RequiredTool     string `json:"required_tool"`
	BehaviorRetest   bool   `json:"behavior_retest"`
}

func (edit capabilityEdit) apply(p *model.ChannelCapability) error {
	if !slices.Contains([]string{"", "on_demand", "health_check"}, edit.InitialProbeMode) ||
		!slices.Contains([]string{"auto", "monitor", "reject", "reroute", "trim"}, edit.Strategy) ||
		edit.ContextLimit < 0 || edit.ContextLimit > 2000000 || edit.ReserveTokens < 0 || edit.ReserveTokens > 2000000 ||
		(edit.ContextLimit > 0 && edit.ReserveTokens >= edit.ContextLimit) ||
		edit.ReinforceAt < 0 || edit.ReinforceAt > 2000000 || (edit.ReinforceAt > 0 && strings.TrimSpace(edit.Reminder) == "") ||
		utf8.RuneCountInString(edit.Reminder) > 1024 || edit.ProbeTarget < 1024 || edit.ProbeTarget > 262144 {
		return errCapabilityInvalid
	}
	// Older management clients omit the entire behavior section. Preserve an
	// existing opt-out and never infer paid consent from the AutoProbe switch.
	if edit.BehaviorMode == "" && p.ConfigVersion == 0 {
		edit.BehaviorMode = "auto"
	}
	if edit.BehaviorMode != "" {
		switch edit.BehaviorMode {
		case "off", "auto":
			edit.RequireJSON, edit.RequiredText, edit.ForbiddenText, edit.ReplyLanguage, edit.RequiredTool = false, "", "", "", ""
		case "custom":
			edit.RequiredText = strings.TrimSpace(edit.RequiredText)
			edit.ForbiddenText = strings.TrimSpace(edit.ForbiddenText)
			edit.RequiredTool = strings.TrimSpace(edit.RequiredTool)
			if !slices.Contains([]string{"", "zh", "en"}, edit.ReplyLanguage) ||
				utf8.RuneCountInString(edit.RequiredText) > 128 || utf8.RuneCountInString(edit.ForbiddenText) > 128 ||
				utf8.RuneCountInString(edit.RequiredTool) > 64 ||
				strings.ContainsRune(edit.RequiredText+edit.ForbiddenText+edit.RequiredTool, 0) ||
				(edit.ForbiddenText != "" && strings.Contains(edit.RequiredText, edit.ForbiddenText)) ||
				(!edit.RequireJSON && edit.RequiredText == "" && edit.ForbiddenText == "" && edit.ReplyLanguage == "" && edit.RequiredTool == "") {
				return errCapabilityInvalid
			}
		default:
			return errCapabilityInvalid
		}
		if p.BehaviorMode == "" {
			p.BehaviorMode = "auto"
		}
		if p.BehaviorMode != edit.BehaviorMode || p.RequireJSON != edit.RequireJSON ||
			p.RequiredText != edit.RequiredText || p.ForbiddenText != edit.ForbiddenText ||
			p.ReplyLanguage != edit.ReplyLanguage || p.RequiredTool != edit.RequiredTool {
			p.BehaviorData, p.RecallData = "", ""
			p.DeclineTokens, p.DeclineUntil, p.DeclineKey, p.DeclineStream = 0, 0, "", false
		}
		p.BehaviorMode, p.RequireJSON = edit.BehaviorMode, edit.RequireJSON
		p.RequiredText, p.ForbiddenText = edit.RequiredText, edit.ForbiddenText
		p.ReplyLanguage, p.RequiredTool = edit.ReplyLanguage, edit.RequiredTool
		p.BehaviorRetest = edit.BehaviorMode != "off" && edit.BehaviorRetest
	}
	p.BehaviorTarget, p.BehaviorPendingAt, p.BehaviorKey = 0, 0, ""
	p.ProtectionAction, p.ProtectionReason, p.ProtectionAt = "", "", 0
	p.RecallData = ""
	p.Strategy, p.ContextLimit, p.ReserveTokens = edit.Strategy, edit.ContextLimit, edit.ReserveTokens
	p.ReinforceAt, p.Reminder = edit.ReinforceAt, strings.TrimSpace(edit.Reminder)
	if edit.InitialProbeMode != "" {
		p.InitialProbeMode = edit.InitialProbeMode
	}
	p.ProbeTarget, p.AutoProbe, p.Locked = edit.ProbeTarget, edit.AutoProbe, edit.Locked
	p.ConfigVersion++
	return nil
}

func bindCapabilityProfile(p *model.ChannelCapability, ch *model.Channel) error {
	if !slices.Contains(ch.GetModels(), p.Model) || p.Model == "" || len(p.Model) > 255 ||
		!slices.Contains([]string{"chat", "claude", "gemini", "responses"}, p.Protocol) {
		return errCapabilityInvalid
	}
	if p.KeyFingerprint != "" && !capabilityKeyPresent(ch, p.KeyFingerprint) {
		return model.ErrCapabilityChanged
	}
	// Use the relay's chain/cycle semantics for mapped model aliases.
	ctx := &gin.Context{}
	ctx.Set("model_mapping", ch.GetModelMapping())
	info := &relaycommon.RelayInfo{OriginModelName: p.Model, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: p.Model}}
	if err := helper.ModelMappedHelper(ctx, info, nil); err != nil || len(info.UpstreamModelName) > 255 {
		return errCapabilityInvalid
	}
	p.ChannelName = ch.Name
	p.GeminiChannel = ch.Type == constant.ChannelTypeGemini
	p.RouteHash = service.CapabilityRouteHash(ch, p.Model)
	if p.RouteHash == "" {
		return errCapabilityInvalid
	}
	p.UpstreamModel = info.UpstreamModelName
	return nil
}

func capabilityIdentity(p *model.ChannelCapability) string {
	data, _ := common.Marshal([]any{p.ChannelID, p.Model, p.Protocol, p.KeyFingerprint})
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func capabilityKeyPresent(ch *model.Channel, fingerprint string) bool {
	if ch.ChannelInfo.IsMultiKey {
		for _, k := range ch.GetKeys() {
			if service.CapabilityKeyFingerprint(k) == fingerprint {
				return true
			}
		}
	}
	return false
}

func CreateChannelCapability(c *gin.Context) {
	var edit capabilityEdit
	if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 16384), &edit); err != nil || edit.ChannelID <= 0 {
		capabilityError(c, errCapabilityInvalid)
		return
	}
	p := model.ChannelCapability{ChannelID: edit.ChannelID, Model: strings.TrimSpace(edit.Model), Protocol: edit.Protocol, State: "unknown"}
	if err := edit.apply(&p); err != nil {
		capabilityError(c, err)
		return
	}
	ch, err := model.GetChannelById(p.ChannelID, true)
	if err != nil {
		capabilityError(c, err)
		return
	}
	if edit.KeyIndex != nil {
		keys := ch.GetKeys()
		if !ch.ChannelInfo.IsMultiKey || *edit.KeyIndex < 0 || *edit.KeyIndex >= len(keys) {
			capabilityError(c, errCapabilityInvalid)
			return
		}
		p.KeyFingerprint = service.CapabilityKeyFingerprint(keys[*edit.KeyIndex])
	}
	if err := bindCapabilityProfile(&p, ch); err != nil {
		capabilityError(c, err)
		return
	}
	p.Identity = capabilityIdentity(&p)
	if err := model.CreateCapability(&p); err != nil {
		capabilityError(c, err)
		return
	}
	refreshCapabilityPolicies()
	common.ApiSuccess(c, channelCapabilityView(p))
}

func UpdateChannelCapability(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	var edit capabilityEdit
	if err != nil || id <= 0 || common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 16384), &edit) != nil {
		capabilityError(c, errCapabilityInvalid)
		return
	}
	old, err := model.GetCapability(id)
	if err != nil {
		capabilityError(c, err)
		return
	}
	ch, err := model.GetChannelById(old.ChannelID, true)
	if err != nil {
		capabilityError(c, err)
		return
	}
	if err := bindCapabilityProfile(&old, ch); err != nil {
		capabilityError(c, err)
		return
	}
	err = model.UpdateCapability(id, func(p *model.ChannelCapability) error {
		if p.ConfigVersion != old.ConfigVersion || (edit.ConfigVersion > 0 && edit.ConfigVersion != p.ConfigVersion) {
			return model.ErrCapabilityChanged
		}
		if err := edit.apply(p); err != nil {
			return err
		}
		p.GeminiDefault = false
		if old.RouteHash != p.RouteHash || old.UpstreamModel != p.UpstreamModel {
			p.ResetRoute(old.RouteHash, old.UpstreamModel)
		}
		old = *p
		return nil
	})
	if err != nil {
		capabilityError(c, err)
		return
	}
	refreshCapabilityPolicies()
	old.ChannelName = ch.Name
	old.GeminiChannel = ch.Type == constant.ChannelTypeGemini
	common.ApiSuccess(c, channelCapabilityView(old))
}

func DeleteChannelCapability(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		capabilityError(c, errCapabilityInvalid)
		return
	}
	if err := model.DeleteCapability(id); err != nil {
		capabilityError(c, err)
		return
	}
	refreshCapabilityPolicies()
	common.ApiSuccess(c, nil)
}

func ProbeChannelCapability(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		capabilityError(c, errCapabilityInvalid)
		return
	}
	var options struct {
		ConfigVersion *int64 `json:"config_version"`
	}
	if c.Request.Body != nil && c.Request.Body != http.NoBody {
		err = common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &options)
		if err != nil && !errors.Is(err, io.EOF) {
			capabilityError(c, errCapabilityInvalid)
			return
		}
	}
	job := capabilityProbeJob{id: id, reason: "manual"}
	if options.ConfigVersion != nil {
		if *options.ConfigVersion <= 0 {
			capabilityError(c, errCapabilityInvalid)
			return
		}
		job.version = *options.ConfigVersion
	}
	probe, err := capabilityRuntime.probes.Load().schedule(job)
	if err != nil {
		capabilityError(c, err)
		return
	}
	common.ApiSuccess(c, probe)
}

// Reset only evidence. Retain leases, spending and cooldown to prevent
// administrator retries from creating an unbudgeted second job.
func ResetChannelCapability(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	var request struct {
		Version int64 `json:"config_version"`
	}
	if err != nil || id <= 0 || common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &request) != nil || request.Version <= 0 {
		capabilityError(c, errCapabilityInvalid)
		return
	}
	err = model.ResetCapabilityLearning(c.Request.Context(), id, request.Version)
	if err != nil {
		capabilityError(c, err)
		return
	}
	refreshCapabilityPolicies()
	common.ApiSuccess(c, nil)
}

func ListChannelToolStrategies(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("channel_id"))
	if err != nil || id <= 0 {
		capabilityError(c, errCapabilityInvalid)
		return
	}
	ch, err := model.GetChannelById(id, false)
	if err != nil {
		capabilityError(c, err)
		return
	}
	settings := ch.GetSetting()
	rows, err := model.ListChannelToolStrategies(c.Request.Context(), id)
	if err != nil {
		capabilityError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"enabled": settings.ToolCallCompatibilityEnabled, "passthrough": settings.PassThroughBodyEnabled || model_setting.GetGlobalSettings().PassThroughRequestEnabled, "strategies": rows})
}

func SetChannelToolStrategy(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("channel_id"))
	var request model.ToolStrategyEdit
	if err != nil || id <= 0 || common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &request) != nil ||
		(request.ExpectedLocked == nil) != (request.ExpectedStrategy == nil) ||
		!slices.Contains([]string{"reset", "auto", "native", "repair", "prompt"}, request.Strategy) || len(request.CacheKey) != 64 {
		capabilityError(c, errCapabilityInvalid)
		return
	}
	if _, err := hex.DecodeString(request.CacheKey); err != nil || request.CacheKey != strings.ToLower(request.CacheKey) {
		capabilityError(c, errCapabilityInvalid)
		return
	}
	if err := model.SetChannelToolStrategy(c.Request.Context(), id, request); err != nil {
		capabilityError(c, err)
		return
	}
	service.ForgetToolStrategy(request.CacheKey)
	common.ApiSuccess(c, nil)
}
