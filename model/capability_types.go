package model

import "gorm.io/gorm"

// CapabilitySettings governs only registered profiles. Zero budgets prohibit probes.
type CapabilitySettings struct {
	ID                 int   `json:"-" gorm:"primaryKey;autoIncrement:false"`
	Enabled            bool  `json:"enabled"`
	ProbesEnabled      bool  `json:"probes_enabled"`
	GeminiOnly         bool  `json:"gemini_only"`
	GeminiDefaults     *bool `json:"gemini_defaults"`
	DailyTokens        int64 `json:"daily_tokens"`
	ChannelDailyTokens int64 `json:"channel_daily_tokens"`
	CooldownHours      int   `json:"cooldown_hours"`
	AnomalyThreshold   int   `json:"anomaly_threshold"`
}

// ResponseQuality tracks unsuccessful delivery separately from token discrepancies.
type ResponseQuality struct {
	Empty         int64 `json:"empty"`
	ReasoningOnly int64 `json:"reasoning_only"`
	Interrupted   int64 `json:"interrupted"`
	StreamError   int64 `json:"stream_error"`
	InvalidTool   int64 `json:"invalid_tool"`
	OutputOverrun int64 `json:"output_overrun"`
}

type ChannelCapability struct {
	ID               int            `json:"id" gorm:"primaryKey"`
	DeletedAt        gorm.DeletedAt `json:"-" gorm:"index"`
	Identity         string         `json:"-" gorm:"column:identity_hash;size:64;uniqueIndex"`
	ChannelID        int            `json:"channel_id" gorm:"index"`
	ChannelName      string         `json:"channel_name" gorm:"-"`
	GeminiDefault    bool           `json:"gemini_default" gorm:"index"`
	GeminiChannel    bool           `json:"gemini_channel" gorm:"-"`
	Model            string         `json:"model" gorm:"size:255"`
	UpstreamModel    string         `json:"upstream_model" gorm:"size:255"`
	Protocol         string         `json:"protocol" gorm:"size:16"`
	ProtocolData     string         `json:"-" gorm:"type:text"`
	KeyFingerprint   string         `json:"key_fingerprint" gorm:"size:32"`
	RouteHash        string         `json:"-" gorm:"size:64"`
	ConfigVersion    int64          `json:"config_version"`
	Strategy         string         `json:"strategy" gorm:"size:16"`
	ContextLimit     int            `json:"context_limit"`
	ReserveTokens    int            `json:"reserve_tokens"`
	ReinforceAt      int            `json:"reinforce_at"`
	Reminder         string         `json:"reminder" gorm:"type:text"`
	ProbeTarget      int            `json:"probe_target"`
	AutoProbe        bool           `json:"auto_probe"`
	InitialProbeMode string         `json:"initial_probe_mode" gorm:"size:16"`
	Locked           bool           `json:"locked"`

	// Empty mode on migrated profiles is equivalent to automatic local checks.
	BehaviorMode      string `json:"behavior_mode" gorm:"size:12"`
	RequireJSON       bool   `json:"require_json"`
	RequiredText      string `json:"required_text" gorm:"size:128"`
	ForbiddenText     string `json:"forbidden_text" gorm:"size:128"`
	ReplyLanguage     string `json:"reply_language" gorm:"size:8"`
	RequiredTool      string `json:"required_tool" gorm:"size:64"`
	BehaviorRetest    bool   `json:"behavior_retest"`
	RecallData        string `json:"-" gorm:"type:text"`
	BehaviorData      string `json:"-" gorm:"type:text"`
	BehaviorTarget    int    `json:"-"`
	BehaviorKey       string `json:"-" gorm:"size:24"`
	BehaviorPendingAt int64  `json:"-"`

	Quality          ResponseQuality `json:"quality" gorm:"embedded;embeddedPrefix:quality_"`
	ProtectionAction string          `json:"protection_action" gorm:"size:16"`
	ProtectionReason string          `json:"protection_reason" gorm:"size:32"`
	ProtectionAt     int64           `json:"protection_at"`
	DeclineTokens    int             `json:"-"`
	DeclineStream    bool            `json:"-"`
	DeclineKey       string          `json:"-" gorm:"size:24"`
	DeclineUntil     int64           `json:"-"`
	ProbeFailures    int             `json:"probe_failures"`
	ProbeRetryAt     int64           `json:"probe_retry_at"`
	ProbeBoundary    int             `json:"probe_boundary"`
	DemandTokens     int             `json:"-"`
	ProbeStep        int             `json:"probe_step"`
	ProbeMisses      int             `json:"probe_misses"`
	ProbeRecoveries  int             `json:"probe_recoveries"`
	ReliableTokens   int             `json:"reliable_tokens"`
	ProbeKey         string          `json:"-" gorm:"size:24"`
	ProbeProtocol    string          `json:"probe_protocol" gorm:"size:16"`

	State             string `json:"state" gorm:"size:32"`
	VerifiedTokens    int    `json:"verified_tokens"`
	FailedTokens      int    `json:"failed_tokens"`
	InstructionTokens int    `json:"instruction_tokens"`
	ObservedTokens    int    `json:"observed_tokens"`
	Samples           int64  `json:"samples"`
	Anomalies         int64  `json:"anomalies"`
	UnknownSamples    int64  `json:"unknown_samples"`
	Consecutive       int    `json:"consecutive"`
	LastObservedAt    int64  `json:"last_observed_at"`
	LastProbeAt       int64  `json:"last_probe_at"`
	RunningUntil      int64  `json:"running_until"`
	RunningProbeID    int    `json:"-"`
	ProbeRouteChanged bool   `json:"-"`
	ProbeCount        int64  `json:"probe_count"`
	ProbeTokens       int64  `json:"probe_tokens"`
	LastResult        string `json:"last_result" gorm:"size:32"`
	LastActor         string `json:"-" gorm:"size:32"`
	LastAnomalyAt     int64  `json:"-"`
	SuspectTokens     int    `json:"-"`
}

// CapabilityProbe stores only test metadata. It never contains user input or credentials.
type CapabilityProbe struct {
	ID               int    `json:"id" gorm:"primaryKey"`
	ProfileID        int    `json:"profile_id" gorm:"index"`
	Identity         string `json:"-" gorm:"column:identity_hash;size:64;index"`
	UpstreamHash     string `json:"-" gorm:"size:64;index"`
	ChannelID        int    `json:"channel_id"`
	ConfigVersion    int64  `json:"-"`
	Reason           string `json:"reason" gorm:"size:24"`
	UpstreamProtocol string `json:"upstream_protocol" gorm:"size:16"`
	ProbeIngress     string `json:"probe_ingress" gorm:"size:16"`
	ProtocolSource   string `json:"protocol_source" gorm:"size:16"`
	DiagnosticOnly   bool   `json:"diagnostic_only"`
	Result           string `json:"result" gorm:"size:32"`
	Target           int    `json:"target"`
	TimeoutSeconds   int    `json:"timeout_seconds"`
	ReservedTokens   int    `json:"reserved_tokens"`
	Tokens           int    `json:"tokens"`
	StartedAt        int64  `json:"started_at" gorm:"index"`
	FinishedAt       int64  `json:"finished_at"`
	Instruction      bool   `json:"instruction"`
	Head             bool   `json:"head"`
	Middle           bool   `json:"middle"`
	Tail             bool   `json:"tail"`
}
