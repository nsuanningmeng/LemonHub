package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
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
type capabilityView struct {
	model.ChannelCapability
	Behavior service.BehaviorSummary `json:"behavior"`
}

func channelCapabilityView(p model.ChannelCapability) capabilityView {
	if p.InitialProbeMode == "" {
		p.InitialProbeMode = "on_demand"
	}
	if p.BehaviorMode == "" {
		p.BehaviorMode = "auto"
	}
	summary := service.CapabilityBehaviorSummary(&p)
	p.BehaviorData = ""
	return capabilityView{p, summary}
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
			views = append(views, channelCapabilityView(p))
		}
	}
	common.ApiSuccess(c, gin.H{"profiles": views, "settings": settings, "history": history, "used_today": total, "channel_usage": byChannel})
}

func SaveCapabilitySettings(c *gin.Context) {
	var opt model.CapabilitySettings
	if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 16384), &opt); err != nil ||
		opt.DailyTokens < 0 || opt.DailyTokens > 100000000 || opt.ChannelDailyTokens < 0 || opt.ChannelDailyTokens > 100000000 ||
		opt.CooldownHours < 1 || opt.CooldownHours > 720 || opt.AnomalyThreshold < 2 || opt.AnomalyThreshold > 100 {
		capabilityError(c, errCapabilityInvalid)
		return
	}
	if err := model.SaveCapabilitySettings(opt); err != nil {
		capabilityError(c, err)
		return
	}
	refreshCapabilityPolicies()
	common.ApiSuccess(c, opt)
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
		!slices.Contains([]string{"monitor", "reject", "reroute", "trim"}, edit.Strategy) ||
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
			p.BehaviorData = ""
		}
		p.BehaviorMode, p.RequireJSON = edit.BehaviorMode, edit.RequireJSON
		p.RequiredText, p.ForbiddenText = edit.RequiredText, edit.ForbiddenText
		p.ReplyLanguage, p.RequiredTool = edit.ReplyLanguage, edit.RequiredTool
		p.BehaviorRetest = edit.BehaviorMode != "off" && edit.BehaviorRetest
	}
	p.BehaviorTarget, p.BehaviorPendingAt, p.BehaviorKey = 0, 0, ""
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
	p.RouteHash = service.CapabilityRouteHash(ch, p.Model)
	if p.RouteHash == "" {
		return errCapabilityInvalid
	}
	p.UpstreamModel = info.UpstreamModelName
	return nil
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
	data, _ := common.Marshal([]any{p.ChannelID, p.Model, p.Protocol, p.KeyFingerprint})
	digest := sha256.Sum256(data)
	p.Identity = hex.EncodeToString(digest[:])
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
		if old.RouteHash != p.RouteHash || old.UpstreamModel != p.UpstreamModel {
			// A rebind keeps spending, cooldown and manual controls, not old evidence.
			p.RouteHash, p.UpstreamModel = old.RouteHash, old.UpstreamModel
			p.State, p.LastResult, p.LastActor = "unknown", "", ""
			p.BehaviorData = ""
			p.VerifiedTokens, p.InstructionTokens, p.FailedTokens, p.ObservedTokens, p.SuspectTokens = 0, 0, 0, 0, 0
			p.Samples, p.UnknownSamples, p.Anomalies, p.Consecutive, p.LastAnomalyAt, p.LastObservedAt = 0, 0, 0, 0, 0, 0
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
	probe, err := capabilityRuntime.probes.Load().schedule(capabilityProbeJob{id: id, reason: "manual"})
	if err != nil {
		capabilityError(c, err)
		return
	}
	common.ApiSuccess(c, probe)
}
